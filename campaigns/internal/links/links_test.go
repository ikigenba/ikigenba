package links_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

// The homepage every link stays on, and a page of its site.
const (
	homepage     = "https://site.example/"
	campaignPage = "https://site.example/campaign/"
)

type fixture struct {
	d        *db.DB
	st       *store.Store
	h        http.Handler
	capture  *telemetry.Capture
	writer   *telemetry.Writer
	emitter  *events.Emitter
	bus      *events.Capture
	campaign store.Campaign
	piece    store.Piece
	now      time.Time
	unknown  *links.Limiter
	pages    *checks.Checker
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{now: time.Date(2026, 10, 5, 9, 0, 7, 555, time.FixedZone("offset", 3600))}
	var err error
	f.d, err = db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "campaigns.db"), Migrations: campaigns.Migrations(), Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.d.Close() })
	f.st = store.New(f.d, store.Config{Now: func() time.Time { return f.now }, Rand: bytes.NewReader(randomFixture(7))})
	f.campaign, err = f.st.CreateCampaign(context.Background(), store.Campaign{Name: "a campaign", CreatedUserID: "creator", Channels: []string{store.ChannelMail, store.ChannelEmail}, Destination: campaignPage})
	if err != nil {
		t.Fatal(err)
	}
	member, _, err := f.st.AddMember(context.Background(), store.MemberInput{UserID: "actor", Campaign: f.campaign.ID, Candidate: "cand_1111111111111111", Channels: []string{store.ChannelMail, store.ChannelEmail}})
	if err != nil {
		t.Fatal(err)
	}
	f.piece = member.Pieces[0].Piece
	f.capture = &telemetry.Capture{}
	sinkNow := f.now
	f.writer = telemetry.New(telemetry.Config{Service: "campaigns", Sink: f.capture, Now: func() time.Time { return sinkNow }, Rand: bytes.NewReader(randomFixture(8)), Sleep: func(context.Context, time.Duration) {}})
	t.Cleanup(func() { f.writer.Shutdown(context.Background(), "test") })
	f.bus = &events.Capture{}
	f.emitter = events.New(events.Config{Service: "campaigns", Sink: f.bus, Emits: trail.Emits(), Now: func() time.Time { return sinkNow }, Rand: bytes.NewReader(randomFixture(9)), Sleep: func(context.Context, time.Duration) {}})
	t.Cleanup(func() { f.emitter.Shutdown(context.Background()) })
	f.unknown = links.NewLimiter(func() time.Time { return f.now })
	f.pages = checks.New(nil, homepage)
	f.h = links.Handler(f.config())
	return f
}
func request(t *testing.T, f *fixture, method, path string, headers http.Header, caller *identity.Caller) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	r.Header = headers
	r.RemoteAddr = "192.0.2.1:5000"
	if caller != nil {
		r = r.WithContext(identity.NewContext(r.Context(), *caller))
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func answer(t *testing.T, w *httptest.ResponseRecorder, destination string) {
	t.Helper()
	want := http.Header{"Location": {destination}, "Cache-Control": {"no-store"}, "Content-Length": {"0"}}
	if w.Code != 302 || !reflect.DeepEqual(w.Header(), want) || w.Body.Len() != 0 {
		t.Fatalf("answer = %d %v %q", w.Code, w.Header(), w.Body.String())
	}
}
func visits(t *testing.T, f *fixture) []store.Visit {
	t.Helper()
	v, err := f.st.ListVisits(context.Background(), f.piece.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func flush(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.writer.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// R-7XNG-5KUO R-7YVC-JCLD R-ZONG-D44R R-ZKZR-7SWO R-ZM7N-LKND
func TestVisits(t *testing.T) {
	f := setup(t)
	for i, method := range []string{"GET", "GET", "HEAD"} {
		f.now = f.now.Add(time.Minute)
		token := f.piece.Token
		if i == 2 {
			token = strings.ToUpper(token)
		}
		headers := http.Header{"User-Agent": {"first agent", "second agent"}, "X-Real-Ip": {"203.0.113.7", "203.0.113.9"}, "Referer": {"https://header.example/", "https://ignored.example/"}}
		query := "?r=https%3A%2F%2Fquery.example%2F&r=ignored"
		if i == 1 {
			query = "?r="
		}
		if i == 2 {
			headers = nil
			query = ""
		}
		answer(t, request(t, f, method, "/t/"+token+query, headers, nil), f.campaign.Destination)
		got := visits(t, f)
		if len(got) != i+1 {
			t.Fatalf("visits %d", len(got))
		}
		want := store.Visit{Seq: got[0].Seq, Piece: f.piece.ID, TrackingID: f.piece.TrackingID, At: f.now.UTC().Truncate(time.Second)}
		if i < 2 {
			want.UserAgent = "first agent"
			want.Address = "203.0.113.7"
			want.Referrer = "https://query.example/"
			if i == 1 {
				want.Referrer = "https://header.example/"
			}
		}
		if !reflect.DeepEqual(got[0], want) {
			t.Fatalf("visit %+v want %+v", got[0], want)
		}
	}
	destination := "https://site.example/changed/"
	if _, _, err := f.st.EditCampaign(context.Background(), store.CampaignEdit{ID: f.campaign.ID, Destination: &destination}); err != nil {
		t.Fatal(err)
	}
	answer(t, request(t, f, "GET", "/t/"+f.piece.Token, nil, nil), destination)
	if len(visits(t, f)) != 4 {
		t.Fatal("changed destination lost visit")
	}
}

// R-7XNG-5KUO R-7YVC-JCLD R-ZONG-D44R
func TestVisitsOfAnIDWithoutAPiece(t *testing.T) {
	f := setup(t)
	id := tracking(t, f, store.TrackingInput{Label: "an ad", Page: "https://site.example/ad/"})
	for i, item := range []struct{ method, code string }{{http.MethodGet, id.Code}, {http.MethodGet, id.Code}, {http.MethodHead, strings.ToUpper(id.Code)}} {
		f.now = f.now.Add(time.Minute)
		answer(t, request(t, f, item.method, "/t/"+item.code, nil, nil), id.Page)
		got := trackingVisits(t, f, id.ID)
		if len(got) != i+1 || !reflect.DeepEqual(got[0], store.Visit{Seq: got[0].Seq, TrackingID: id.ID, At: f.now.UTC().Truncate(time.Second)}) {
			t.Fatalf("visits after %d: %+v", i+1, got)
		}
	}
	page := "https://site.example/ad/moved/"
	if _, _, err := f.st.EditTrackingID(context.Background(), store.TrackingEdit{ID: id.ID, Page: &page}); err != nil {
		t.Fatal(err)
	}
	answer(t, request(t, f, http.MethodGet, "/t/"+id.Code, nil, nil), page)
	if len(visits(t, f)) != 0 {
		t.Fatal("visit counted for a piece")
	}
}

// R-81B5-AW2R
func TestPieceStatesRejectionAndDeletionRemainVisitable(t *testing.T) {
	for _, state := range []string{store.StatePlanned, store.StateDelivered, store.StateDropped} {
		for _, rejected := range []bool{false, true} {
			for _, deleted := range []bool{false, true} {
				if state == store.StateDelivered && deleted {
					continue // A campaign holding a delivered piece cannot be deleted.
				}
				t.Run(fmt.Sprintf("%s-%t-%t", state, rejected, deleted), func(t *testing.T) {
					f := setup(t)
					var err error
					switch state {
					case store.StateDelivered:
						_, _, err = f.st.DeliverPiece(context.Background(), store.PieceAction{UserID: "actor", Piece: f.piece.ID})
					case store.StateDropped:
						_, _, err = f.st.DropPiece(context.Background(), store.PieceAction{UserID: "actor", Piece: f.piece.ID})
					}
					if err != nil {
						t.Fatal(err)
					}
					if rejected {
						if _, _, err = f.st.RejectMember(context.Background(), store.Rejection{UserID: "actor", Campaign: f.campaign.ID, Candidate: f.piece.Candidate, Why: "test rejection"}); err != nil {
							t.Fatal(err)
						}
					}
					want := campaignPage
					if deleted {
						if _, _, err = f.st.DeleteCampaign(context.Background(), f.campaign.ID); err != nil {
							t.Fatal(err)
						}
						want = homepage
					}
					answer(t, request(t, f, http.MethodGet, "/t/"+f.piece.Token, nil, nil), want)
					if got := trackingVisits(t, f, f.piece.TrackingID); len(got) != 1 || got[0].Piece != f.piece.ID {
						t.Fatalf("visits: %+v", got)
					}
				})
			}
		}
	}
}

// R-VYVZ-3B6V R-ZR39-4NM5 R-ZSB5-IFCU
func TestNonVisitsAndDatabaseFailure(t *testing.T) {
	f := setup(t)
	paths := []string{"/t/", "/t/" + f.piece.Token + "/", "/t/" + f.piece.Token + "/x", "/t/" + f.piece.Token[:25], "/t/" + f.piece.Token + "a", "/t/a%2F" + strings.Repeat("a", 24), "/x/" + f.piece.Token, "/t/" + strings.Repeat("a", 26), "/t/" + strings.Repeat("Z", 26)}
	for _, bad := range []string{"0", "1", "8", "9", "-", "."} {
		paths = append(paths, "/t/"+bad+strings.Repeat("a", 25))
	}
	for _, path := range paths {
		for _, method := range []string{"GET", "HEAD"} {
			answer(t, request(t, f, method, path, nil, nil), homepage)
		}
	}
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS", "TRACE"} {
		answer(t, request(t, f, method, "/t/"+f.piece.Token, nil, nil), homepage)
		answer(t, request(t, f, method, "/elsewhere", nil, nil), homepage)
	}
	if len(visits(t, f)) != 0 {
		t.Fatal("non-visit recorded")
	}
	if err := f.d.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range append(paths, "/t/"+f.piece.Token) {
		for _, method := range []string{"GET", "HEAD"} {
			answer(t, request(t, f, method, path, nil, nil), homepage)
		}
	}
	flushBoth(t, f)
	if len(f.capture.Events()) != 0 || len(f.bus.Events()) != 0 {
		t.Fatal("non-visit emitted")
	}
}

// R-7NW9-3EX4 R-2AW5-UQPF
func TestIdentityIgnoredAndVisitTrail(t *testing.T) {
	caller := identity.Caller{UserID: "owner", Email: "mgreenly+fake00@gmail.com", RequestID: "request-chosen"}
	for _, piece := range []bool{true, false} {
		t.Run(fmt.Sprint(piece), func(t *testing.T) {
			f := setup(t)
			code, id, destination := f.piece.Token, f.piece.TrackingID, campaignPage
			name, attrs := trail.EventVisited, telemetry.Attrs{"campaign": f.campaign.ID, "piece": f.piece.ID}
			opened := trail.EventMemberOpened
			if !piece {
				row := tracking(t, f, store.TrackingInput{Candidate: "cand_3333333333333333"})
				code, id, destination = row.Code, row.ID, homepage
				name, attrs = trail.EventTrackingVisited, telemetry.Attrs{"tracking_id": id}
				opened = trail.EventTrackingOpened
			}
			for i := range 3 {
				headers := http.Header{"User-Agent": {"same agent"}, "Referer": {"same referrer"}, "X-Real-Ip": {"same address"}}
				var c *identity.Caller
				if i == 0 {
					headers.Set("X-User-Id", caller.UserID)
					headers.Set("X-User-Email", caller.Email)
					headers.Set("Authorization", "Bearer fixture")
					headers.Set("Cookie", "fixture=value")
				}
				if i == 1 {
					c = &caller
				}
				answer(t, request(t, f, http.MethodGet, "/t/"+code, headers, c), destination)
			}
			answer(t, request(t, f, http.MethodGet, "/t/"+strings.Repeat("a", 26), nil, &caller), homepage)
			got := trackingVisits(t, f, id)
			if len(got) != 3 {
				t.Fatal(got)
			}
			for _, v := range got {
				if v.UserAgent != "same agent" || v.Referrer != "same referrer" || v.Address != "same address" {
					t.Fatal(v)
				}
			}
			flushBoth(t, f)
			all := f.capture.Events()
			if len(all) != 4 || all[1].Name != opened {
				t.Fatalf("trail: %+v", all)
			}
			for i, e := range append(all[:1:1], all[2:]...) {
				q := ""
				if i == 1 {
					q = caller.RequestID
				}
				if e.Name != name || e.User != "" || e.RequestID != q || !reflect.DeepEqual(e.Attrs, attrs) {
					t.Fatalf("event %+v", e)
				}
			}
			assertNothingLeaked(t, f, code, "same agent", "same referrer", "same address")
		})
	}
}

// R-28GD-3781
func TestWireAnswersHaveOneShape(t *testing.T) {
	f := setup(t)
	f.h = links.Handler(links.Config{Store: f.st, Telemetry: f.writer, Events: f.emitter, DefaultDestination: f.campaign.Destination, Unknown: f.unknown, Pages: f.pages})
	server := httptest.NewServer(f.h)
	defer server.Close()
	var baseline string
	for _, item := range []struct{ method, path string }{{"GET", "/t/" + f.piece.Token}, {"HEAD", "/t/" + strings.Repeat("a", 26)}, {"POST", "/t/" + strings.Repeat("a", 26)}, {"GET", "/different"}} {
		got := wireAnswer(t, server, item.method, item.path)
		if baseline == "" {
			baseline = got
		} else if baseline != got {
			t.Fatalf("wire\n%q\nwant\n%q", got, baseline)
		}
	}
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Get(server.URL + "/t/" + f.piece.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 302 || len(body) != 0 || len(resp.Header) != 4 || resp.Header.Get("Location") != f.campaign.Destination || resp.Header.Get("Content-Length") != "0" || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Date") == "" {
		t.Fatalf("wire response %d %v %q", resp.StatusCode, resp.Header, body)
	}
}

// wireAnswer is the answer's bytes on the wire without its Date.
func wireAnswer(t *testing.T, server *httptest.Server, method, path string) string {
	t.Helper()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err = conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: example.test\r\n\r\n", method, path); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	var wire strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(line, "Date:") {
			wire.WriteString(line)
		}
		if line == "\r\n" {
			return wire.String()
		}
	}
}

func tracking(t *testing.T, f *fixture, in store.TrackingInput) store.TrackingID {
	t.Helper()
	rows, err := f.st.CreateTrackingIDs(context.Background(), []store.TrackingInput{in}, "actor", "")
	if err != nil {
		t.Fatal(err)
	}
	return rows[0].TrackingID
}

func trackingVisits(t *testing.T, f *fixture, id string) []store.Visit {
	t.Helper()
	v, err := f.st.ListTrackingVisits(context.Background(), id, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func unknownCodes(t *testing.T, f *fixture) []store.UnknownCode {
	t.Helper()
	codes, err := f.st.ListUnknownCodes(context.Background(), "", "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	return codes
}

// assertNothingLeaked checks that no event of the trail or the bus holds any
// of the texts.
func assertNothingLeaked(t *testing.T, f *fixture, texts ...string) {
	t.Helper()
	flushBoth(t, f)
	all := fmt.Sprintf("%+v %+v", f.capture.Events(), f.bus.Events())
	for _, text := range texts {
		if strings.Contains(strings.ToLower(all), strings.ToLower(text)) {
			t.Fatalf("%q in an event: %s", text, all)
		}
	}
}

func randomFixture(seed int) []byte {
	out := make([]byte, 0, 131072)
	for i := range 4096 {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d", seed, i)))
		out = append(out, sum[:]...)
	}
	return out
}

func (f *fixture) config() links.Config {
	return links.Config{Store: f.st, Telemetry: f.writer, Events: f.emitter, DefaultDestination: homepage, Unknown: f.unknown, Pages: f.pages}
}
