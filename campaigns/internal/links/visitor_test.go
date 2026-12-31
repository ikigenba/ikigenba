package links_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

var _ func(links.Config) http.Handler = links.Visitor

func visitorRequest(f *fixture, method, path string, body io.Reader, headers http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	for key, values := range headers {
		r.Header[key] = values
	}
	r.RemoteAddr = "192.0.2.1:5000"
	w := httptest.NewRecorder()
	links.Visitor(f.config()).ServeHTTP(w, r)
	return w
}

func tell(f *fixture, body string, headers http.Header) *httptest.ResponseRecorder {
	return visitorRequest(f, http.MethodPost, "/visitor/visit", strings.NewReader(body), headers)
}

func callBody(t *testing.T, code, referrer string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"code": code, "referrer": referrer})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func visitorAnswer(t *testing.T, w *httptest.ResponseRecorder, known bool, destination string) {
	t.Helper()
	if want := (http.Header{"Cache-Control": {"no-store"}, "Content-Type": {"application/json"}}); w.Code != http.StatusOK || !reflect.DeepEqual(w.Header(), want) {
		t.Fatalf("answer %d %v", w.Code, w.Header())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if want := (map[string]any{"known": known, "destination": destination}); !reflect.DeepEqual(got, want) {
		t.Fatalf("answer %v want %v", got, want)
	}
}

// refused requires the status with an empty body and no header of its own.
func refused(t *testing.T, w *httptest.ResponseRecorder, status int, allow string) {
	t.Helper()
	want := http.Header{"Cache-Control": {"no-store"}}
	if allow != "" {
		want.Set("Allow", allow)
	}
	if w.Code != status || !reflect.DeepEqual(w.Header(), want) || w.Body.Len() != 0 {
		t.Fatalf("answer %d %v %q, want %d", w.Code, w.Header(), w.Body.String(), status)
	}
}

// endless is a body that never ends and counts what is read of it.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	e.read += len(p)
	return len(p), nil
}

func unsubscribe(f *fixture, body string, headers http.Header) *httptest.ResponseRecorder {
	return visitorRequest(f, http.MethodPost, "/visitor/unsubscribe", strings.NewReader(body), headers)
}

func addressBody(t *testing.T, address string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"address": address})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// listed returns the do-not-mail list, latest added first.
func listed(t *testing.T, f *fixture) []string {
	t.Helper()
	rows, err := f.st.ListUnsubscribed(context.Background(), "", "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, row := range rows {
		out = append(out, row.Address)
	}
	return out
}

// R-J51G-P88K R-JUNC-QET5
func TestVisitorRefusesWhatIsNoCall(t *testing.T) {
	f := setup(t)
	good := callBody(t, f.piece.Token, "")
	unknown := callBody(t, "unknown", "")
	address := addressBody(t, "mgreenly+one@gmail.com")
	for _, path := range []string{"/visitor/", "/visitor/visit/", "/visitor/visits", "/visit", "/visitor/unsubscribe/", "/visitor/Unsubscribe", "/unsubscribe"} {
		for _, body := range []string{good, address} {
			refused(t, visitorRequest(f, http.MethodPost, path, strings.NewReader(body), nil), http.StatusNotFound, "")
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		refused(t, visitorRequest(f, method, "/visitor/visit", strings.NewReader(good), nil), http.StatusMethodNotAllowed, http.MethodPost)
		refused(t, visitorRequest(f, method, "/visitor/unsubscribe", strings.NewReader(address), nil), http.StatusMethodNotAllowed, http.MethodPost)
	}
	for _, origin := range []string{"https://other.example", "http://site.example", "https://www.site.example", "https://site.example:8443", "https://site.example.other.example", "null"} {
		for _, body := range []string{good, unknown} {
			for _, origins := range [][]string{{origin}, {"https://site.example", origin}, {origin, "https://site.example"}} {
				refused(t, tell(f, body, http.Header{"Origin": origins}), http.StatusForbidden, "")
				refused(t, unsubscribe(f, address, http.Header{"Origin": origins}), http.StatusForbidden, "")
			}
		}
	}
	for _, body := range []string{
		"", "not json", "null", "[]", "\"text\"", "7", "[" + good + "]", good + good, good + "x", good[:len(good)-1],
		"{}", "{\"code\":\"\"}", "{\"code\":null}", "{\"code\":7}", "{\"code\":[\"unknown\"]}", "{\"Code\":\"unknown\"}", "{\"referrer\":\"unknown\"}",
		good + strings.Repeat(" ", links.MaxBody+1-len(good)),
	} {
		refused(t, tell(f, body, nil), http.StatusBadRequest, "")
	}
	for _, body := range []string{
		"", "not json", "null", "[]", "\"mgreenly+one@gmail.com\"", "[" + address + "]", address + address, address + "x", address[:len(address)-1],
		"{}", "{\"address\":null}", "{\"address\":7}", "{\"address\":[\"mgreenly+one@gmail.com\"]}", "{\"Address\":\"mgreenly+one@gmail.com\"}", good,
		address + strings.Repeat(" ", links.MaxBody+1-len(address)),
	} {
		refused(t, unsubscribe(f, body, nil), http.StatusBadRequest, "")
	}
	for _, path := range []string{"/visitor/visit", "/visitor/unsubscribe"} {
		body := &endless{}
		refused(t, visitorRequest(f, http.MethodPost, path, body, nil), http.StatusBadRequest, "")
		if body.read > links.MaxBody+1 {
			t.Fatalf("%s read %d bytes", path, body.read)
		}
	}
	flushBoth(t, f)
	if len(listed(t, f)) != 0 || len(visits(t, f)) != 0 || len(unknownCodes(t, f)) != 0 || len(f.capture.Events()) != 0 || len(f.bus.Events()) != 0 {
		t.Fatal("a refused request was recorded")
	}
}

// R-J51G-P88K R-JUNC-QET5
func TestVisitorRecordsAnAddress(t *testing.T) {
	f := setup(t)
	good := addressBody(t, "mgreenly+one@gmail.com")
	// Each is answered alike, the first and those already on the list.
	for _, item := range []struct {
		body    string
		headers http.Header
	}{
		{good, nil},
		{good, nil},
		{good + strings.Repeat(" ", links.MaxBody-len(good)), nil},
		{addressBody(t, " MGreenly+One@Gmail.com "), nil},
		{good, http.Header{"Origin": {"https://site.example"}}},
		{good, http.Header{"Content-Type": {"text/plain"}}},
		{good, http.Header{"X-User-Id": {"owner"}, "X-User-Email": {"mgreenly+fake00@gmail.com"}, "Authorization": {"Bearer fixture"}, "Cookie": {"fixture=value"}}},
	} {
		refused(t, unsubscribe(f, item.body, item.headers), http.StatusOK, "")
		if got := listed(t, f); !reflect.DeepEqual(got, []string{"mgreenly+one@gmail.com"}) {
			t.Fatalf("listed %v", got)
		}
	}
	for _, address := range []string{"", "mgreenly", "a@b", "<a@example.com>", "a@example.com, b@example.com"} {
		refused(t, unsubscribe(f, addressBody(t, address), nil), http.StatusBadRequest, "")
	}
	if got := listed(t, f); len(got) != 1 {
		t.Fatalf("listed %v", got)
	}
	f.d.SetFailing(true)
	refused(t, unsubscribe(f, addressBody(t, "mgreenly+two@gmail.com"), nil), http.StatusServiceUnavailable, "")
	f.d.SetFailing(false)
	if got := listed(t, f); len(got) != 1 {
		t.Fatalf("listed %v", got)
	}
	flushBoth(t, f)
	if len(f.capture.Events()) != 0 || len(f.bus.Events()) != 0 {
		t.Fatal("an address was told")
	}
}

// R-J51G-P88K
func TestVisitorAnswersAVisitCallWhateverItsHeaders(t *testing.T) {
	f := setup(t)
	if limit := 65536; links.MaxBody != limit {
		t.Fatalf("MaxBody = %d", links.MaxBody)
	}
	good := callBody(t, f.piece.Token, "")
	whole := good + strings.Repeat(" ", links.MaxBody-len(good))
	for i, item := range []struct {
		body    string
		headers http.Header
	}{
		{good, nil},
		{whole, nil},
		{good, http.Header{"Origin": {"https://site.example"}}},
		{good, http.Header{"Content-Type": {"text/plain"}}},
		{good, http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}},
		{good, http.Header{"X-User-Id": {"owner"}, "X-User-Email": {"mgreenly+fake00@gmail.com"}, "Authorization": {"Bearer fixture"}, "Cookie": {"fixture=value"}}},
	} {
		visitorAnswer(t, tell(f, item.body, item.headers), true, campaignPage)
		if len(visits(t, f)) != i+1 {
			t.Fatalf("call %d not recorded", i)
		}
	}
}

// R-7P45-H6NT R-7NW9-3EX4 R-U65Q-KQI8 R-7MOC-PN6F
func TestVisitorTellsAVisitAsTheRouteDoes(t *testing.T) {
	for _, piece := range []bool{true, false} {
		t.Run(fmt.Sprint(piece), func(t *testing.T) {
			f := setup(t)
			code, id, pieceID, destination := f.piece.Token, f.piece.TrackingID, f.piece.ID, campaignPage
			at := f.now.UTC().Truncate(time.Second)
			names := []string{trail.EventVisited, trail.EventMemberOpened, trail.EventVisited}
			attrs := telemetry.Attrs{"campaign": f.campaign.ID, "candidate": f.piece.Candidate, "at": at.Format(time.RFC3339)}
			if !piece {
				made := tracking(t, f, store.TrackingInput{Candidate: "cand_3333333333333333", Page: "https://site.example/own/"})
				code, id, pieceID, destination = made.Code, made.ID, "", made.Page
				names = []string{trail.EventTrackingVisited, trail.EventTrackingOpened, trail.EventTrackingVisited}
				attrs = telemetry.Attrs{"tracking_id": id, "candidate": made.Candidate, "at": at.Format(time.RFC3339)}
			}
			headers := http.Header{"User-Agent": {"page agent", "second agent"}, "X-Real-Ip": {"203.0.113.7", "203.0.113.9"}, "Referer": {"https://site.example/c/"}}
			caller := identity.Caller{UserID: "owner", RequestID: "told-by-the-page"}
			for i, body := range []string{callBody(t, strings.ToUpper(code), "https://mail.example/"), "{\"code\":\"" + code + "\",\"referrer\":7}"} {
				r := httptest.NewRequest(http.MethodPost, "/visitor/visit", strings.NewReader(body))
				r.Header = headers
				w := httptest.NewRecorder()
				links.Visitor(f.config()).ServeHTTP(w, r.WithContext(identity.NewContext(r.Context(), caller)))
				visitorAnswer(t, w, true, destination)
				want := store.Visit{Piece: pieceID, TrackingID: id, At: at, UserAgent: "page agent", Address: "203.0.113.7"}
				if i == 0 {
					want.Referrer = "https://mail.example/"
				}
				got := trackingVisits(t, f, id)
				if len(got) != i+1 {
					t.Fatalf("visits %+v", got)
				}
				want.Seq = got[0].Seq
				if !reflect.DeepEqual(got[0], want) {
					t.Fatalf("visit %+v want %+v", got[0], want)
				}
			}
			flushBoth(t, f)
			tr, bus := f.capture.Events(), f.bus.Events()
			if len(tr) != 3 || len(bus) != 1 || bus[0].Name != names[1] || bus[0].RequestID != caller.RequestID || bus[0].User != "" {
				t.Fatalf("trail %+v bus %+v", tr, bus)
			}
			for i, e := range tr {
				if e.Name != names[i] || e.RequestID != caller.RequestID || e.User != "" {
					t.Fatalf("event %d: %+v", i, e)
				}
			}
			if !reflect.DeepEqual(tr[1].Attrs, attrs) || !reflect.DeepEqual(map[string]any(bus[0].Attrs), map[string]any(attrs)) {
				t.Fatalf("opened %+v %+v", tr[1], bus[0])
			}
			if len(unknownCodes(t, f)) != 0 {
				t.Fatal("known code kept as unknown")
			}
			assertNothingLeaked(t, f, code, "page agent", "mail.example", "203.0.113.7")
		})
	}
}

// R-63Y5-PWVB
func TestVisitKeepsThePageItsCallNames(t *testing.T) {
	for _, piece := range []bool{true, false} {
		t.Run(fmt.Sprint(piece), func(t *testing.T) {
			f := setup(t)
			code, id, destination := f.piece.Token, f.piece.TrackingID, campaignPage
			if !piece {
				made := tracking(t, f, store.TrackingInput{Label: "an ad"})
				code, id, destination = made.Code, made.ID, homepage
			}
			recorded := 0
			kept := func(from, want string) {
				t.Helper()
				recorded++
				got := trackingVisits(t, f, id)
				if len(got) != recorded || got[0].Page != want {
					t.Fatalf("%s: visits %+v, want page %q", from, got, want)
				}
			}
			for _, page := range []string{"/schedule/", "/", "/#youtube", " /A?b=<c>&d=\u00e9\n", "https://other.example/", strings.Repeat("p", 5000), ""} {
				body, err := json.Marshal(map[string]string{"code": code, "referrer": "https://mail.example/", "page": page})
				if err != nil {
					t.Fatal(err)
				}
				visitorAnswer(t, tell(f, string(body), nil), true, destination)
				kept(string(body), page)
			}
			for _, member := range []string{"", ",\"page\":7", ",\"page\":null", ",\"page\":true", ",\"page\":[\"/\"]", ",\"page\":{\"page\":\"/\"}", ",\"Page\":\"/\""} {
				body := "{\"code\":\"" + code + "\"" + member + "}"
				visitorAnswer(t, tell(f, body, nil), true, destination)
				kept(body, "")
			}
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				answer(t, request(t, f, method, "/t/"+code+"?page=/schedule/", nil, nil), destination)
				kept(method, "")
			}
		})
	}
}

// R-7P45-H6NT
func TestVisitorKeepsLongUnknownCodes(t *testing.T) {
	for _, letter := range []string{"a", "\u754c", "\"", "\x01"} {
		t.Run(fmt.Sprintf("%q", letter), func(t *testing.T) {
			f := setup(t)
			code, referrer := strings.Repeat(letter, 1000), strings.Repeat(letter, 2000)
			visitorAnswer(t, tell(f, callBody(t, code, referrer), nil), false, homepage)
			got := unknownCodes(t, f)
			if len(got) != 1 {
				t.Fatalf("kept %+v", got)
			}
			c := got[0]
			wantCode := strings.Repeat(letter, store.MaxCodeBytes/len(letter))
			wantReferrer := strings.Repeat(letter, store.MaxFieldBytes/len(letter))
			if c.Code != wantCode || c.Referrer != wantReferrer || !c.Cut || c.Count != 1 || !utf8.ValidString(c.Code) {
				t.Fatalf("kept %+v", c)
			}
		})
	}
	// Characters no JSON string can hold whole are still a visit call's.
	f := setup(t)
	visitorAnswer(t, tell(f, "{\"code\":\"\\ud800 \xff\"}", nil), false, homepage)
	if len(unknownCodes(t, f)) != 1 {
		t.Fatal("broken characters not kept")
	}
}

// R-7P45-H6NT
func TestVisitorAnswers503WhenTheStoreFails(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(fmt.Sprint(closed), func(t *testing.T) {
			f := setup(t)
			f.d.SetFailing(true)
			if closed {
				if err := f.d.Close(); err != nil {
					t.Fatal(err)
				}
			}
			// Past the limit too, where nothing would be written.
			for range links.UnknownPerAddress + 1 {
				for _, code := range []string{f.piece.Token, strings.Repeat("a", 26), "unknown"} {
					refused(t, tell(f, callBody(t, code, ""), nil), http.StatusServiceUnavailable, "")
				}
			}
			flushBoth(t, f)
			if len(f.capture.Events()) != 0 || len(f.bus.Events()) != 0 {
				t.Fatal("a lost visit was told")
			}
		})
	}
	// The lookup works and only the write of the unknown code is refused.
	t.Run("write", func(t *testing.T) {
		f := setup(t)
		if err := f.d.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), "CREATE TRIGGER refuse BEFORE INSERT ON unknown_codes BEGIN SELECT RAISE(ABORT, 'refused'); END")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for _, code := range []string{strings.Repeat("a", 26), "unknown"} {
			if _, err := f.st.Visit(context.Background(), code, store.VisitInput{}); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("lookup: %v", err)
			}
			if err := f.st.RecordUnknown(context.Background(), code, store.VisitInput{}); !errors.Is(err, store.ErrUnreachable) {
				t.Fatalf("write: %v", err)
			}
			refused(t, tell(f, callBody(t, code, ""), nil), http.StatusServiceUnavailable, "")
		}
		visitorAnswer(t, tell(f, callBody(t, f.piece.Token, ""), nil), true, campaignPage)
	})
	// net/http adds no Content-Type of its own on the wire.
	f := setup(t)
	server := httptest.NewServer(links.Visitor(f.config()))
	defer server.Close()
	f.d.SetFailing(true)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL+"/visitor/visit", strings.NewReader(callBody(t, "unknown", "")))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusServiceUnavailable || len(body) != 0 || resp.Header.Get("Content-Type") != "" {
		t.Fatalf("on the wire: %d %v %q %v", resp.StatusCode, resp.Header, body, err)
	}
}
