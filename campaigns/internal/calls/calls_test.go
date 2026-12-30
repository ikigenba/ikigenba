package calls_test

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/calls"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

const unknownCode = "aaaaaaaaaaaaaaaaaaaaaaaaaa"

type fixture struct {
	t   *testing.T
	d   *db.DB
	st  *store.Store
	h   http.Handler
	ids []store.TrackingID
}

func setup(t *testing.T) *fixture {
	t.Helper()
	now := func() time.Time { return time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC) }
	d, err := db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "campaigns.db"), Migrations: campaigns.Migrations(), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	f := &fixture{t: t, d: d, st: store.New(d, store.Config{Now: now, Rand: rand.NewChaCha8([32]byte{2})})}
	rows, err := f.st.CreateTrackingIDs(context.Background(), []store.TrackingInput{{Candidate: "cand_1111111111111111"}, {Label: "Spring ad & <more>"}, {Candidate: "cand_2222222222222222", Label: "letter"}}, "user-a", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		f.ids = append(f.ids, row.TrackingID)
	}
	f.h = calls.Handler(f.st)
	return f
}

func (f *fixture) do(method, path string, body io.Reader, headers http.Header) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, path, body)
	for name, values := range headers {
		r.Header[name] = values
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

// told posts body and requires the whole answer.
func (f *fixture) told(path, body, want string) {
	f.t.Helper()
	w := f.do(http.MethodPost, path, strings.NewReader(body), nil)
	if w.Code != 200 || w.Body.String() != want {
		f.t.Fatalf("%s: %d %q, want %q", body, w.Code, w.Body, want)
	}
	f.product(w)
}

func (f *fixture) product(w *httptest.ResponseRecorder) {
	f.t.Helper()
	if !reflect.DeepEqual(w.Header().Values("Content-Type"), []string{"application/json"}) || !reflect.DeepEqual(w.Header().Values("Cache-Control"), []string{"no-store"}) {
		f.t.Fatalf("headers %v", w.Header())
	}
}

func (f *fixture) held(i int) []store.Call {
	f.t.Helper()
	list, err := f.st.ListCalls(context.Background(), f.ids[i].ID, "", "", 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *fixture) nothingUnknown() {
	f.t.Helper()
	list, err := f.st.ListUnknownCodes(context.Background(), "", "", 100)
	if err != nil || len(list) != 0 {
		f.t.Fatalf("unknown codes %v %v", list, err)
	}
}

func call(id, code, rest string) string {
	return fmt.Sprintf(`{"call":%q,"code":%q,"start":"2026-10-08T15:00:00Z","confirmed":"2026-10-05T08:00:00Z"%s}`, id, code, rest)
}

// R-063I-IV4Z
func TestDeclarations(t *testing.T) {
	const limit = calls.MaxBody
	build := []func(*store.Store) http.Handler{calls.Handler}
	if limit != 65536 || build[0](nil) == nil {
		t.Fatal(limit)
	}
}

// R-07BE-WMVO
func TestCallsAreKept(t *testing.T) {
	f := setup(t)
	code := f.ids[0].Code
	want := store.Call{Call: "booking-1", TrackingID: f.ids[0].ID, Start: time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC), Confirmed: time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)}
	holds := func(want ...store.Call) {
		t.Helper()
		if got := f.held(0); !reflect.DeepEqual(got, want) {
			t.Fatalf("held %+v, want %+v", got, want)
		}
	}
	for _, rest := range []string{"", "", `,"cancelled":null`, `,"cancelled":""`} {
		f.told("/calls", call("booking-1", code, rest), `{"known":true}`)
		holds(want)
	}
	f.told("/calls", call("booking-1", strings.ToUpper(code), ""), `{"known":true}`)
	f.told("/calls", call("booking-1", strings.ToUpper(code[:13])+code[13:], ""), `{"known":true}`)
	holds(want)

	// Moved, and told in another zone.
	want.Start = time.Date(2026, 10, 9, 16, 30, 0, 0, time.UTC)
	moved := fmt.Sprintf(`{"call":"booking-1","code":%q,"start":"2026-10-09T12:30:00.75-04:00","confirmed":"2026-10-05T08:00:00Z","cancelled":%%s}`, code)
	f.told("/calls", fmt.Sprintf(moved, "null"), `{"known":true}`)
	holds(want)
	want.Cancelled = time.Date(2026, 10, 6, 7, 0, 0, 0, time.UTC)
	for _, cancelled := range []string{`"2026-10-06T07:00:00Z"`, "null", `"2026-10-07T07:00:00Z"`} {
		f.told("/calls", fmt.Sprintf(moved, cancelled), `{"known":true}`)
		holds(want)
	}

	f.told("/calls", call("booking-2", unknownCode, ""), `{"known":false}`)
	f.told("/calls", call("booking-2", "", ""), `{"known":false}`)
	holds(want)
	f.nothingUnknown()

	long := strings.Repeat("b", 200)
	f.told("/calls", call(long, f.ids[1].Code, ""), `{"known":true}`)
	if got := f.held(1); len(got) != 1 || got[0].Call != long {
		t.Fatalf("%+v", got)
	}
}

func tracked(code string, id store.TrackingID, label string) string {
	return fmt.Sprintf(`{"code":%q,"id":%q,"candidate":%q,"label":%s}`, code, id.ID, id.Candidate, label)
}

// R-08JB-AEMD
func TestTrackingSaysWhatCodesStandFor(t *testing.T) {
	f := setup(t)
	a, b, c := f.ids[0], f.ids[1], f.ids[2]
	upper := strings.ToUpper(a.Code)
	list := func(codes ...string) string { return `{"codes":["` + strings.Join(codes, `","`) + `"]}` }
	f.told("/tracking", list(c.Code, upper, unknownCode, "", a.Code, c.Code, upper, a.ID),
		`{"tracking":[`+tracked(c.Code, c, `"letter"`)+","+tracked(upper, a, `""`)+","+tracked(a.Code, a, `""`)+`]}`)
	f.told("/tracking", list(b.Code), `{"tracking":[`+tracked(b.Code, b, "\"Spring ad \\u0026 \\u003cmore\\u003e\"")+`]}`)
	f.told("/tracking", list(unknownCode), `{"tracking":[]}`)
	most := make([]string, store.MaxLookup)
	for i := range most {
		most[i] = fmt.Sprint(i)
	}
	most[store.MaxLookup-1] = a.Code
	f.told("/tracking", list(most...), `{"tracking":[`+tracked(a.Code, a, `""`)+`]}`)
	f.nothingUnknown()
}

// counted counts what is read of a body that never ends.
type counted struct{ read int }

func (c *counted) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	c.read += len(p)
	return len(p), nil
}

// R-09R7-O6D2
func TestOtherRequestsChangeNothing(t *testing.T) {
	f := setup(t)
	code := f.ids[0].Code
	good := call("booking-1", code, "")
	lookup := fmt.Sprintf(`{"codes":[%q]}`, code)
	refused := func(method, path, body string, status int) {
		t.Helper()
		w := f.do(method, path, strings.NewReader(body), nil)
		if w.Code != status || w.Body.Len() != 0 {
			t.Errorf("%s %s %.200s: %d %q", method, path, body, w.Code, w.Body)
		}
		if allow := w.Header().Values("Allow"); (status == 405) != reflect.DeepEqual(allow, []string{"POST"}) {
			t.Errorf("%s %s: Allow %v", method, path, allow)
		}
	}
	for _, path := range []string{"/", "/calls/", "/calls/x", "/tracking/", "/Calls", "/visitor/visit"} {
		refused(http.MethodPost, path, good, 404)
		refused(http.MethodGet, path, "", 404)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		refused(method, "/calls", good, 405)
		refused(method, "/tracking", lookup, 405)
	}
	for _, body := range []string{"", "null", "[]", `"x"`, "{", good + "x", good + good, "{}"} {
		refused(http.MethodPost, "/calls", body, 400)
		refused(http.MethodPost, "/tracking", body, 400)
	}
	const when = `"2026-10-08T15:00:00Z"`
	fields := func(call, code, start, confirmed string) string {
		return `{"call":` + call + `,"code":` + code + `,"start":` + start + `,"confirmed":` + confirmed + `}`
	}
	id, known := `"booking-1"`, `"`+code+`"`
	for _, body := range []string{
		strings.Replace(good, `"call"`, `"Call"`, 1), strings.Replace(good, `"code"`, `"other"`, 1), strings.Replace(good, `"start"`, `"other"`, 1), strings.Replace(good, `"confirmed"`, `"other"`, 1),
		fields(`""`, known, when, when), fields("7", known, when, when), fields("null", known, when, when), fields(`"`+strings.Repeat("b", 201)+`"`, known, when, when),
		fields(id, "null", when, when), fields(id, "7", when, when),
		fields(id, known, "null", when), fields(id, known, `""`, when), fields(id, known, "1791471600", when), fields(id, known, `"2026-10-08"`, when), fields(id, known, `"2026-10-08T15:00:00"`, when), fields(id, known, `"2026-10-08T5:00:00Z"`, when), fields(id, known, `"2026-13-08T15:00:00Z"`, when), fields(id, known, `"2026-10-08T15:00:00,5Z"`, when), fields(id, known, `"2026-10-08T15:00:00+24:00"`, when),
		fields(id, known, when, "null"), fields(id, known, when, `""`), fields(id, known, when, `"tomorrow"`),
		call("booking-1", code, `,"cancelled":false`), call("booking-1", code, `,"cancelled":0`), call("booking-1", code, `,"cancelled":"no"`), call("booking-1", code, `,"cancelled":{}`),
	} {
		refused(http.MethodPost, "/calls", body, 400)
	}
	many := `{"codes":[` + strings.Repeat(`"x",`, store.MaxLookup) + known + `]}`
	for _, body := range []string{`{"codes":[]}`, `{"codes":null}`, `{"codes":"x"}`, `{"codes":[7]}`, `{"codes":[null]}`, `{"codes":[` + known + `,{}]}`, `{"Codes":[` + known + `]}`, many} {
		refused(http.MethodPost, "/tracking", body, 400)
	}
	for path, body := range map[string]string{"/calls": good, "/tracking": lookup} {
		refused(http.MethodPost, path, body+strings.Repeat(" ", calls.MaxBody-len(body)+1), 400)
		endless := &counted{}
		w := f.do(http.MethodPost, path, io.MultiReader(strings.NewReader(body), endless), nil)
		if w.Code != 400 || w.Body.Len() != 0 || len(body)+endless.read > calls.MaxBody+1 {
			t.Errorf("%s: %d %q after reading %d", path, w.Code, w.Body, len(body)+endless.read)
		}
	}
	f.d.SetFailing(true)
	refused(http.MethodPost, "/calls", good, 503)
	refused(http.MethodPost, "/tracking", lookup, 503)
	f.d.SetFailing(false)
	if got := f.held(0); len(got) != 0 {
		t.Fatalf("a refused request left %+v", got)
	}
	f.nothingUnknown()
	f.told("/calls", good+strings.Repeat(" ", calls.MaxBody-len(good)), `{"known":true}`)
}

// R-09R7-O6D2
func TestHeadersAndOtherMembersMakeNoDifference(t *testing.T) {
	f := setup(t)
	id := f.ids[0]
	const extra = `,"email":"mgreenly+fake01@gmail.com","name":"a visitor","CALL":"other","known":false,"trackingID":"other","message":{"a":[1]}`
	headers := []http.Header{nil, {"X-User-Id": {"user-a"}, "X-User-Email": {"mgreenly+fake02@gmail.com"}, "X-Request-Id": {"request-a"}, "Content-Type": {"text/plain"}, "Accept": {"text/html"}}}
	want := []store.Call{{Call: "booking-1", TrackingID: id.ID, Start: time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC), Confirmed: time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)}}
	for _, h := range headers {
		w := f.do(http.MethodPost, "/calls", strings.NewReader(call("booking-1", id.Code, extra)), h)
		if w.Code != 200 || w.Body.String() != `{"known":true}` {
			t.Fatalf("%d %q", w.Code, w.Body)
		}
		f.product(w)
		if got := f.held(0); !reflect.DeepEqual(got, want) {
			t.Fatalf("held %+v", got)
		}
		w = f.do(http.MethodPost, "/tracking", strings.NewReader(fmt.Sprintf(`{"codes":[%q]%s}`, id.Code, extra)), h)
		if w.Code != 200 || w.Body.String() != `{"tracking":[`+tracked(id.Code, id, `""`)+`]}` {
			t.Fatalf("%d %q", w.Code, w.Body)
		}
		f.product(w)
		for _, c := range []struct {
			method, path string
			status       int
		}{{http.MethodPost, "/other", 404}, {http.MethodGet, "/calls", 405}, {http.MethodPost, "/calls", 400}} {
			if w := f.do(c.method, c.path, strings.NewReader("{}"), h); w.Code != c.status || w.Body.Len() != 0 {
				t.Fatalf("%s %s: %d %q", c.method, c.path, w.Code, w.Body)
			}
		}
	}
	row, err := f.st.GetTrackingID(context.Background(), id.ID)
	if err != nil || !reflect.DeepEqual(row.TrackingID, id) {
		t.Fatalf("%+v %v", row, err)
	}
}
