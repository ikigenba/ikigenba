package passes_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/prompts"
	"github.com/ikigenba/ikigenba/appkit/scrapes"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	candidates "github.com/ikigenba/ikigenba/candidates"
	"github.com/ikigenba/ikigenba/candidates/internal/fmcsa"
	"github.com/ikigenba/ikigenba/candidates/internal/passes"
	"github.com/ikigenba/ikigenba/candidates/internal/places"
	"github.com/ikigenba/ikigenba/candidates/internal/ppp"
	"github.com/ikigenba/ikigenba/candidates/internal/routes"
	"github.com/ikigenba/ikigenba/candidates/internal/sources"
	"github.com/ikigenba/ikigenba/candidates/internal/store"
	"github.com/ikigenba/ikigenba/candidates/internal/trail"
	"github.com/ikigenba/ikigenba/candidates/internal/website"
)

type random struct{ n uint64 }

func (r *random) Read(b []byte) (int, error) {
	r.n++
	var block [8]byte
	binary.LittleEndian.PutUint64(block[:], r.n)
	for i := range b {
		b[i] = block[i%8]
	}
	return len(b), nil
}

type request struct{ path, user, email, id string }

// lifecycleSink wakes observers after the capture contains a lifecycle event.
// Waiting tests do not compete with the worker for SQLite read connections.
type lifecycleSink struct {
	capture *events.Capture
	changed chan struct{}
}

func (s lifecycleSink) Deliver(ctx context.Context, event events.Event) error {
	if err := s.capture.Deliver(ctx, event); err != nil {
		return err
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
	return nil
}

type fixture struct {
	path    string
	sc      *scrapes.Client
	t       *testing.T
	d       *db.DB
	st      *store.Store
	eng     *passes.Engine
	w       *telemetry.Writer
	em      *events.Emitter
	tc      *telemetry.Capture
	ec      *events.Capture
	mu      sync.Mutex
	reqs    []request
	changed chan struct{}
}

// Tests copy this closed, empty database into their own temporary directories.
var fixtureDatabase []byte

func TestMain(m *testing.M) {
	var err error
	fixtureDatabase, err = prepareFixtureDatabase()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func prepareFixtureDatabase() (data []byte, err error) {
	dir, err := os.MkdirTemp("", "scratch.")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	path := filepath.Join(dir, "candidates.db")
	d, err := db.Open(context.Background(), db.Config{Path: path, Migrations: candidates.Migrations(), Now: func() time.Time { return time.Unix(100000, 0) }, Service: "candidates"})
	if err != nil {
		return nil, err
	}
	if err = d.Close(); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_, err = os.Stat(path + suffix)
		if err == nil {
			return nil, fmt.Errorf("closed fixture sidecar %s still exists", suffix)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	data, err = root.ReadFile("candidates.db")
	return data, errors.Join(err, root.Close())
}

// R-2VXC-XDOW: the positional Config uses the whole declared client seam.
func newFixture(t *testing.T, h http.HandlerFunc, available bool) *fixture {
	t.Helper()
	f := &fixture{t: t, tc: &telemetry.Capture{}, ec: &events.Capture{}, changed: make(chan struct{}, 1)}
	now := func() time.Time { return time.Unix(100000, 0) }
	pause := func(context.Context, time.Duration) {}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := root.WriteFile("candidates.db", fixtureDatabase, 0600)
	if err = errors.Join(writeErr, root.Close()); err != nil {
		t.Fatal(err)
	}
	f.path = filepath.Join(dir, "candidates.db")
	f.d, err = db.Open(context.Background(), db.Config{Path: f.path, Migrations: candidates.Migrations(), Now: now, Service: "candidates"})
	if err != nil {
		t.Fatal(err)
	}
	f.st = store.New(f.d, store.Config{Now: now, Rand: &random{}})
	f.w = telemetry.New(telemetry.Config{Service: "candidates", Sink: f.tc, Now: now, Sleep: pause, Rand: &random{}})
	f.em = events.New(events.Config{Service: "candidates", Sink: lifecycleSink{f.ec, f.changed}, Now: now, Sleep: pause, Rand: &random{}, Emits: trail.Emits()})
	var sc *scrapes.Client
	if available {
		dir, err := os.MkdirTemp("", "pass-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		sock := filepath.Join(dir, "s")
		if h != nil {
			ln, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				f.mu.Lock()
				f.reqs = append(f.reqs, request{r.URL.Path, r.Header.Get("X-User-Id"), r.Header.Get("X-User-Email"), r.Header.Get("X-Request-Id")})
				f.mu.Unlock()
				h(w, r)
			})}
			go func() { _ = server.Serve(ln) }()
			t.Cleanup(func() { _ = server.Close() })
		}
		sc = scrapes.NewClient(scrapes.ClientConfig{Service: services.Entry{Name: "scrapes", Socket: sock}, Telemetry: f.w})
	}
	f.sc = sc
	f.eng = passes.New(passes.Config{f.st, sources.New(fmcsa.New()), sc, (*prompts.Client)(nil), f.w, f.em, (*website.Checker)(nil), (*routes.Client)(nil), (*places.Client)(nil), (func(time.Duration) <-chan time.Time)(nil), io.Writer(nil)})
	t.Cleanup(func() {
		f.eng.Drain(context.Background())
		f.em.Shutdown(context.Background())
		f.w.Shutdown(context.Background(), "test")
		_ = f.d.Close()
	})
	return f
}
func (f *fixture) requests() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.reqs...)
}
func (f *fixture) flush() {
	f.t.Helper()
	if err := f.w.Flush(context.Background()); err != nil {
		f.t.Fatal(err)
	}
	if err := f.em.Flush(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) list() []store.Pass {
	f.t.Helper()
	ps, err := f.st.ListPasses(context.Background(), "", "", 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return ps
}
func (f *fixture) ended(id string) store.Pass {
	f.t.Helper()
	return f.endedWithin(id, 30*time.Second)
}
func (f *fixture) endedWithin(id string, budget time.Duration) store.Pass {
	f.t.Helper()
	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	for {
		for _, event := range f.ec.Events() {
			if event.Name != trail.Finished || event.Attrs["pass"] != id {
				continue
			}
			p, err := f.st.GetPass(context.Background(), id)
			if err != nil {
				f.t.Fatal(err)
			}
			if p.Status == store.StatusRunning {
				f.t.Fatal("ending event preceded stored ending")
			}
			// R-85VF-HQ5G: successful non-walk passes spend no walk work.
			if p.Status == store.StatusDone && p.Kind != store.KindWalk && (p.ParksWalked != 0 || p.Circles != 0 || p.Requests != 0 || p.Found != 0 || p.NewCandidates != 0) {
				f.t.Fatal("non-walk pass carried walk counts", p)
			}
			// R-85VF-HQ5G R-035Y-UPID: cases belong only to successful search passes.
			if (p.Status == store.StatusFailed || p.Kind != store.KindEnrichTarget || p.EnrichKind != "website_search" && p.EnrichKind != "") && (p.SearchDifferent != 0 || p.SearchStands != 0 || p.SearchNone != 0) {
				f.t.Fatal("unexpected search counts", p)
			}
			f.flush()
			return p
		}
		select {
		case <-deadline.C:
			f.t.Fatal("pass never ended")
		case <-f.changed:
		}
	}
}

func (f *fixture) delivery(id, run string) events.Outcome {
	return f.eng.Deliver(events.NewContext(identity.NewContext(context.Background(), identity.Caller{RequestID: "delivery_request"}), events.Cause{ID: "evt_0101010101010101", Depth: 2}), events.Delivery{Event: events.Event{ID: id, Name: trail.Accepted, Attrs: events.Attrs{"scraper": "fmcsa", "run": run, "status": "done"}}})
}
func record(w http.ResponseWriter, id string, rows int, status string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "scraper": "fmcsa", "status": status, "started": "2000-01-01T00:00:00Z", "rows": rows, "new": 0, "changed": 0, "unchanged": 0, "gone": 0})
}
func row(w io.Writer, i int) {
	_ = json.NewEncoder(w).Encode(map[string]any{"scraper": "fmcsa", "run": "run_a", "source_id": fmt.Sprint(i), "digest": fmt.Sprint(i), "name": fmt.Sprintf("Business %d", i), "names": []string{}, "scraped": "2000-01-01T00:00:00Z", "people": []any{}, "facts": map[string]any{}, "raw": map[string]any{}})
}
func waitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
		t.Fatal("missing synchronization signal")
	}
}
func assertRefusal(t *testing.T, p store.Pass, err error, word string) {
	t.Helper()
	var rf *passes.Refusal
	if !reflect.DeepEqual(p, store.Pass{}) || !errors.As(err, &rf) || rf.Word != word {
		t.Fatalf("refusal %v %v", p, err)
	}
}

// R-14YU-PLHW R-2QQP-5KPE  R-7MD1-DEAC R-7NKX-R611
func TestRecordContract(t *testing.T) {
	t.Parallel()
	const batch16 uint16 = passes.BatchSize
	const batch64 int64 = passes.BatchSize
	if batch16 != 500 || batch64 != 500 || passes.BatchSize != 500 || passes.Busy == "" || passes.Stopping == "" || passes.Busy == passes.Stopping || strings.Contains(passes.Busy+passes.Stopping, "\n") {
		t.Fatal("constants")
	}
	for _, word := range []string{passes.RefusalNotFound, passes.RefusalInvalid, passes.RefusalBusy, passes.RefusalStopping, passes.RefusalUnavailable, passes.RefusalUnreadable} {
		if (&passes.Refusal{Word: word}).Error() != word {
			t.Fatal(word)
		}
	}
	if !reflect.DeepEqual([]string{passes.RefusalNotFound, passes.RefusalInvalid, passes.RefusalBusy, passes.RefusalStopping, passes.RefusalUnavailable, passes.RefusalUnreadable}, []string{"not_found", "invalid", "busy", "stopping", "unavailable", "unreadable"}) {
		t.Fatal("word")
	}
	start := time.Date(2001, 2, 3, 4, 5, 6, 0, time.FixedZone("east", 3600))
	p := store.Pass{ID: "id", Kind: store.KindIngest, Origin: store.OriginIngest, Trigger: store.TriggerIngest, Status: store.StatusDone, Reason: "reason", Started: start, Finished: start.Add(time.Hour), Rows: 1, New: 2, Changed: 3, Unchanged: 4, Gone: 5, Created: 6, Linked: 7, Judged: 8, Unranged: 9, Derived: 15, Due: 10, Fetched: 11, HTTPS: 12, HTTP: 13, None: 14, SearchDifferent: 33, SearchStands: 34, SearchNone: 35, UserID: "user", UserEmail: "email"}
	r := passes.RecordOf(p)
	want := passes.Record{"id", store.KindIngest, store.OriginIngest, store.TriggerIngest, "", "", "", "", store.StatusDone, "reason", start.UTC().Format(time.RFC3339), p.Finished.UTC().Format(time.RFC3339), 1, 2, 3, 4, 5, 6, 7, 8, 9, 15, 10, 11, 12, 13, 14, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 33, 34, 35, false, "user", "email", nil, "", 0, 0, nil}
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("%#v", r)
	}
	got, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	expected := `{"id":"id","kind":"ingest","origin":"ingest","trigger":"ingest","status":"done","reason":"reason","started":"2001-02-03T03:05:06Z","finished":"2001-02-03T04:05:06Z","rows":1,"new":2,"changed":3,"unchanged":4,"gone":5,"created":6,"linked":7,"judged":8,"unranged":9,"derived":15,"due":10,"fetched":11,"https":12,"http":13,"none":14,"runs":0,"runs_failed":0,"pages":0,"cost":0,"parcels_read":0,"by_label":0,"by_value":0,"by_candidate":0,"parks_created":0,"parks_updated":0,"parks_gone":0,"parks_grown":0,"parks_walked":0,"circles":0,"requests":0,"found":0,"new_candidates":0,"search_different":33,"search_stands":34,"search_none":35,"ceiling_reached":false,"user":"user","email":"email"}`
	if string(got) != expected {
		t.Fatalf("%s", got)
	}
	p.Origin = store.OriginEnrich
	if got := passes.RecordOf(p); got.User != p.UserID || got.Email != p.UserEmail {
		t.Fatal(got)
	}
	p.Trigger = "run"
	p.Origin = store.OriginRun
	p.Finished = time.Time{}
	p.Reason = ""
	r = passes.RecordOf(p)
	if r.Finished != "" || r.User != "" || r.Email != "" {
		t.Fatal(r)
	}
	got, _ = json.Marshal(r)
	if bytes.Contains(got, []byte(`"finished"`)) || bytes.Contains(got, []byte(`"reason"`)) || bytes.Contains(got, []byte(`"user"`)) || bytes.Contains(got, []byte(`"email"`)) {
		t.Fatal(string(got))
	}
}

// R-3NZ7-1SB1 R-SGG7-YQ5M R-3SUS-KV9T R-YOZH-AS4U
func TestRefusals(t *testing.T) {
	for _, mode := range []string{"unavailable", "busy", "stopping", "store"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, nil, mode != "unavailable")
			before := f.list()
			switch mode {
			case "busy":
				_, err := f.st.AddPass(context.Background(), store.Pass{Kind: store.KindIngest, Origin: store.OriginIngest, Trigger: store.TriggerIngest, UserID: "owner"})
				if err != nil {
					t.Fatal(err)
				}
				before = f.list()
			case "stopping":
				f.eng.Drain(context.Background())
			case "store":
				f.d.SetFailing(true)
			}
			p, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "user"}, "")
			if mode == "store" {
				var rf *passes.Refusal
				if !errors.Is(err, store.ErrUnreachable) || errors.As(err, &rf) || p.ID != "" {
					t.Fatal(p, err)
				}
				f.d.SetFailing(false)
			} else {
				assertRefusal(t, p, err, mode)
			}
			if !reflect.DeepEqual(f.list(), before) || len(f.requests()) != 0 {
				t.Fatal("refusal side effects")
			}
			f.flush()
			if len(f.tc.Events()) != 0 || len(f.ec.Events()) != 0 {
				t.Fatal("refusal events")
			}
			if mode == "stopping" {
				if out := f.delivery("event", "run_a"); out != events.Fail(passes.Stopping) {
					t.Fatal(out)
				}
			}
		})
	}
}

// R-3HVJ-T91E R-3SUN-96PN R-2Z7P-JEYA R-DNTW-H48N
func TestSkippedAndHandlers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, false)
	handlers := f.eng.Handlers()
	if len(handlers) != 7 {
		t.Fatal(handlers)
	}
	for _, name := range []string{trail.Accepted, trail.AcceptedJudge, trail.AcceptedAdded, trail.AcceptedRejected, trail.AcceptedDelivered, trail.AcceptedOpened, trail.AcceptedTracking} {
		if handlers[name] == nil {
			t.Fatal(name, handlers)
		}
	}
	variants := []events.Event{{Name: trail.AcceptedJudge}, {Name: "cron.other.fired", ID: "e"}, {ID: "e", Name: "scrape.started"}, {ID: "e", Name: trail.Accepted, Attrs: events.Attrs{"scraper": "fmcsa", "run": "run_a", "status": "failed"}}, {ID: "e", Name: trail.Accepted, Attrs: events.Attrs{"scraper": "other", "run": "run_a", "status": "done"}}, {ID: "e", Name: trail.Accepted, Attrs: events.Attrs{"scraper": "fmcsa", "status": "done"}}, {Name: trail.Accepted, Attrs: events.Attrs{"scraper": "fmcsa", "run": "run_a", "status": "done"}}, {ID: "e", Name: trail.Accepted, Attrs: events.Attrs{"scraper": 17, "run": "run_a", "status": "done"}}}
	for _, event := range variants {
		d := events.Delivery{Event: event}
		if f.eng.Deliver(context.Background(), d) != events.Skip() || handlers[trail.Accepted](context.Background(), d) != events.Skip() {
			t.Fatal(event)
		}
	}
	if len(f.list()) != 0 || len(f.requests()) != 0 {
		t.Fatal("skip side effects")
	}
	f.flush()
	if len(f.tc.Events()) != 0 || len(f.ec.Events()) != 0 {
		t.Fatal("skip events")
	}
	r := httptest.NewRecorder()
	events.DeclarationsHandler(f.em, passes.New(passes.Config{Sources: sources.New(fmcsa.New(), ppp.New())}).Handlers()).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/declarations", nil))
	want := `{"emits":[{"event":"pass.finished","attrs":["pass","kind","origin","trigger","target","enrich_kind","status","reason","parcel_run","rows","new","changed","unchanged","gone","created","linked","judged","unranged","derived","due","fetched","https","http","none","runs","runs_failed","pages","cost","parcels_read","by_label","by_value","by_candidate","parks_created","parks_updated","parks_gone","parks_grown","parks_walked","circles","requests","found","new_candidates","search_different","search_stands","search_none"]},{"event":"pass.started","attrs":["pass","kind","origin","trigger","target","enrich_kind"]}],"accepts":["campaign.member.added","campaign.member.opened","campaign.member.rejected","campaign.piece.delivered","cron.judge_candidates.fired","scrape.finished","tracking_id.opened"]}`
	if r.Code != 200 || r.Body.String() != want {
		t.Fatal(r.Code, r.Body.String())
	}
}

// R-YRFA-2BM8 R-JSZX-9PKC R-TGML-IM9D R-YSN6-G3CX
func TestDeliveryRecordAndRedelivery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"missing", "unfinished", "unavailable", "malformed", "nil", "done"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/rows") {
					return
				}
				switch mode {
				case "missing":
					w.WriteHeader(404)
				case "unfinished":
					record(w, "run_a", 0, "running")
				case "unavailable":
					w.WriteHeader(503)
				case "malformed":
					_, _ = io.WriteString(w, "{}")
				default:
					record(w, "run_a", 0, "done")
				}
			}, mode != "nil")
			got := f.delivery("event", "run_a")
			if mode == "missing" || mode == "unfinished" {
				if got != events.Skip() || len(f.list()) != 0 {
					t.Fatal(got, f.list())
				}
				return
			}
			if got != events.OK() {
				t.Fatal(got)
			}
			var ps []store.Pass
			for _, v := range f.list() {
				if v.Trigger == "run_a" {
					ps = append(ps, v)
				}
			}
			if len(ps) != 1 {
				t.Fatal(ps)
			}
			p := f.ended(ps[0].ID)
			want := store.StatusFailed
			if mode == "done" {
				want = store.StatusDone
			}
			if p.Trigger != "run_a" || p.Delivery != "event" || p.UserID != "" || p.RequestID != "delivery_request" || p.Status != want || p.UserEmail != "" {
				t.Fatal(p)
			}
			if want == store.StatusFailed && (p.Reason != store.ReasonScrapes || p.Rows != 0) {
				t.Fatal(p)
			}
			reqs := f.requests()
			if mode != "nil" {
				if reqs[0] != (request{"/runs/run_a/record", "candidates", "", "delivery_request"}) {
					t.Fatal(reqs)
				}
			}
			if f.delivery("event", "run_other") != events.Skip() || f.delivery("other", "run_a") != events.Skip() {
				t.Fatal("redelivery")
			}
			if !reflect.DeepEqual(reqs, f.requests()) {
				t.Fatal("redelivery read")
			}
			f.flush()
			n := 0
			for _, event := range f.ec.Events() {
				if event.Attrs["pass"] == p.ID {
					n++
				}
			}
			if n != 2 {
				t.Fatal(f.ec.Events())
			}
			f.d.SetFailing(true)
			if f.delivery("fresh", "fresh") != events.Fail(store.Unreachable) {
				t.Fatal("failed lookup")
			}
			f.d.SetFailing(false)
		})
	}
}

// R-3D03-LUMS R-253P-U3XS R-DP1S-UVZC R-2IIM-1L3F
func TestFullIngestBackgroundIdentityAndEvents(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/current") {
			close(entered)
			select {
			case <-release:
				record(w, "run_a", 1, "done")
			case <-r.Context().Done():
			}
			return
		}
		row(w, 1)
	}, true)
	ctx, cancel := context.WithCancel(events.NewContext(context.Background(), events.Cause{ID: "evt_0202020202020202", Depth: 3}))
	caller := identity.Caller{UserID: "owner", Email: "owner@example.test", RequestID: "request"}
	p, err := f.eng.Ingest(ctx, caller, "")
	if err != nil {
		t.Fatal(err)
	}
	waitSignal(t, entered)
	if p.Kind != store.KindIngest || p.Origin != store.OriginIngest || p.Status != store.StatusRunning || p.Trigger != store.TriggerIngest || p.UserID != caller.UserID || p.UserEmail != caller.Email || p.RequestID != caller.RequestID || p.Delivery != "" {
		t.Fatal(p)
	}
	stored, err := f.st.GetPass(context.Background(), p.ID)
	if err != nil || stored.Status != store.StatusRunning {
		t.Fatal(stored, err)
	}
	f.flush()
	if len(f.ec.Events()) != 1 || f.ec.Events()[0].Name != trail.Started {
		t.Fatal(f.ec.Events())
	}
	cancel()
	close(release)
	end := f.ended(p.ID)
	if end.Status != store.StatusDone {
		t.Fatal(end)
	}
	reqs := f.requests()
	if len(reqs) != 2 || reqs[0].path != "/scrapers/fmcsa/current" || reqs[1].path != "/runs/run_a/rows" {
		t.Fatal(reqs)
	}
	for _, r := range reqs {
		if r.user != caller.UserID || r.email != caller.Email || r.id != caller.RequestID {
			t.Fatal(r)
		}
	}
	f.flush()
	ts, es := f.tc.Events(), f.ec.Events()
	if len(es) != 2 {
		t.Fatal(es)
	}
	for i, event := range es {
		if event.RequestID != caller.RequestID || event.User != caller.UserID || event.Cause != "evt_0202020202020202" || event.Depth != 4 || event.Attrs["pass"] != p.ID {
			t.Fatal(event)
		}
		if (i == 0 && event.Name != trail.Started) || (i == 1 && event.Name != trail.Finished) {
			t.Fatal(es)
		}
	}
	var lifecycle []telemetry.Event
	for _, event := range ts {
		if event.Name == trail.Started || event.Name == trail.Finished {
			lifecycle = append(lifecycle, event)
		}
	}
	if len(lifecycle) != 2 {
		t.Fatal(ts)
	}
	for i := range es {
		if es[i].Name != lifecycle[i].Name || !reflect.DeepEqual(es[i].Attrs, events.Attrs(lifecycle[i].Attrs)) {
			t.Fatal("different events")
		}
	}
	attrs := es[1].Attrs
	if attrs["status"] != end.Status || attrs["rows"] != end.Rows || attrs["new"] != end.New || attrs["changed"] != end.Changed || attrs["unchanged"] != end.Unchanged || attrs["gone"] != end.Gone || attrs["created"] != end.Created || attrs["linked"] != end.Linked || attrs["judged"] != end.Judged || attrs["unranged"] != end.Unranged || attrs["reason"] != end.Reason {
		t.Fatal(attrs, end)
	}
}

// R-ZZI9-PEAA R-85VF-HQ5G R-4YYI-MBWJ R-Z3M9-W116 R-WT12-CHE3
func TestIngestAndFullIngest(t *testing.T) {
	t.Parallel()
	var stateMu sync.Mutex
	rows := 3
	runID := "run_a"
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		stateMu.Lock()
		n, id := rows, runID
		stateMu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/record") || strings.HasSuffix(r.URL.Path, "/current") {
			record(w, id, n, "done")
			return
		}
		for i := 1; i <= n; i++ {
			row(w, i)
		}
	}, true)
	if out := f.delivery("e1", "run_a"); out != events.OK() {
		t.Fatal(out)
	}
	var initial store.Pass
	for _, v := range f.list() {
		if v.Trigger == "run_a" {
			initial = v
		}
	}
	first := f.ended(initial.ID)
	settleCostChain(t, f, first.Trigger, time.Now())
	if first.Status != store.StatusDone || first.Rows != 3 || first.New != 3 || first.Changed != 0 || first.Unchanged != 0 || first.Gone != 0 || first.Created+first.Linked != 3 || first.Judged != 0 || first.Unranged != 0 || first.Derived+first.Due+first.Fetched+first.HTTPS+first.HTTP+first.None+first.Runs+first.RunsFailed+first.Pages+first.Cost != 0 {
		t.Fatal(first)
	}
	cs, err := f.st.ListCandidates(context.Background(), store.CandidateFilter{}, "", "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
		links, err := f.st.Links(context.Background(), c.ID)
		if err != nil || len(links) != 1 {
			t.Fatal(links, err)
		}
		l := links[0]
		if l.Run != "run_a" || l.Gone || l.Scraper != "fmcsa" || l.Digest != l.SourceID || l.Reading.Name != fmt.Sprintf("Business %s", l.SourceID) {
			t.Fatal(l)
		}
	}
	ruling, _, err := f.st.Decide(context.Background(), store.Ruling{Kind: store.KindInclude, Candidate: ids[0], Why: "test choice", UserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	stateMu.Lock()
	rows = 2
	runID = "run_b"
	stateMu.Unlock()
	if f.delivery("e2", "run_b") != events.OK() {
		t.Fatal("second delivery")
	}
	var ing store.Pass
	for _, v := range f.list() {
		if v.Trigger == "run_b" {
			ing = v
		}
	}
	second := f.ended(ing.ID)
	settleCostChain(t, f, second.Trigger, time.Now())
	if second.Status != store.StatusDone || second.Gone != 1 || second.Unchanged != 2 {
		t.Fatal(second)
	}
	var gone int
	for _, id := range ids {
		ls, _ := f.st.Links(context.Background(), id)
		if ls[0].Gone {
			gone++
		}
	}
	if gone != 1 {
		t.Fatal("missing gone evidence")
	}
	stateMu.Lock()
	rows = 3
	runID = "run_c"
	stateMu.Unlock()
	p, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner"}, "")
	if err != nil {
		t.Fatal(err)
	}
	end := f.ended(p.ID)
	if end.Status != store.StatusDone || end.Created != 0 || end.Changed != 0 || end.Linked != 0 || end.Unchanged != 3 || end.Rows != 3 {
		t.Fatal(end)
	}
	for _, id := range ids {
		c, err := f.st.GetCandidate(context.Background(), id)
		if err != nil || c.ID != id {
			t.Fatal(c, err)
		}
		ls, _ := f.st.Links(context.Background(), id)
		if ls[0].Gone || ls[0].Run != "run_c" {
			t.Fatal(ls)
		}
		a, err := f.st.GetJudgments(context.Background(), id)
		if err != nil || a.Calculated.Before(p.Started) {
			t.Fatal(a, err)
		}
	}
	rs, err := f.st.Rulings(context.Background(), ids[0])
	if err != nil || len(rs) != 1 || !reflect.DeepEqual(rs[0], ruling) {
		t.Fatal(rs, err)
	}
}

// R-U2KS-EHLV R-3WIH-Q6HW R-384I-2RO0 R-035Y-UPID
func TestBatchStreamingAndFailureKeepsEvidence(t *testing.T) {
	t.Parallel()
	released, firstBatch := make(chan struct{}), make(chan struct{})
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/record") {
			record(w, "run_a", passes.BatchSize+2, "done")
			return
		}
		for i := 0; i < passes.BatchSize; i++ {
			row(w, i)
		}
		w.(http.Flusher).Flush()
		close(firstBatch)
		select {
		case <-released:
			row(w, passes.BatchSize)
			_, _ = io.WriteString(w, "{broken")
		case <-r.Context().Done():
		}
	}, true)
	seed := store.Observation{Scraper: "fmcsa", SourceID: "prior", Digest: "prior", Reading: sources.Reading{Name: "Previous", NameKey: "previous"}}
	_, priorIDs, err := f.st.Attach(context.Background(), "prior_run", false, []store.Observation{seed})
	if err != nil {
		t.Fatal(err)
	}
	if f.delivery("batch_event", "run_a") != events.OK() {
		t.Fatal("delivery")
	}
	p := f.list()[0]
	waitSignal(t, firstBatch)
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for {
		cs, err := f.st.ListCandidates(context.Background(), store.CandidateFilter{}, "", "", 1000)
		if err != nil {
			t.Fatal(err)
		}
		if len(cs) == passes.BatchSize+1 {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("batch not attached before stream resumed")
		default:
			runtime.Gosched()
		}
	}
	still, _ := f.st.GetPass(context.Background(), p.ID)
	if still.Status != store.StatusRunning {
		t.Fatal(still)
	}
	attached := map[string]store.Link{}
	streamed, err := f.st.ListCandidates(context.Background(), store.CandidateFilter{}, "", "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range streamed {
		links, err := f.st.Links(context.Background(), c.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range links {
			if l.SourceID != "prior" {
				if l.Scraper != "fmcsa" || l.Run != "run_a" {
					t.Fatal("link not attached while rows held", l)
				}
				attached[l.SourceID] = l
			}
		}
	}
	for i := 0; i < passes.BatchSize; i++ {
		if _, ok := attached[fmt.Sprint(i)]; !ok {
			t.Fatal("streamed row lacks link before release", i)
		}
	}
	close(released)
	end := f.ended(p.ID)
	if end.Status != store.StatusFailed || end.Reason != store.ReasonScrapes || failedCounts(end) != (store.Counts{}) {
		t.Fatal(end)
	}
	ls, err := f.st.Links(context.Background(), priorIDs[0])
	if err != nil || ls[0].Gone {
		t.Fatal(ls, err)
	}
	cs, _ := f.st.ListCandidates(context.Background(), store.CandidateFilter{}, "", "", 1000)
	seen := 0
	for _, c := range cs {
		ls, _ := f.st.Links(context.Background(), c.ID)
		for _, l := range ls {
			if l.SourceID != "prior" {
				seen++
				if l.Run != "run_a" || l.Gone || l.Digest != l.SourceID {
					t.Fatal(l)
				}
			}
		}
	}
	if seen < passes.BatchSize {
		t.Fatal(seen)
	}
}

// R-384I-2RO0 R-3WIH-Q6HW R-035Y-UPID
func TestFailedReads(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"short", "500", "malformed", "not_done", "missing_current", "dead"} {
		t.Run(mode, func(t *testing.T) {
			var h http.HandlerFunc
			if mode != "dead" {
				h = func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/current") {
						switch mode {
						case "missing_current":
							w.WriteHeader(404)
						case "not_done":
							record(w, "run_a", 3, "running")
						default:
							record(w, "run_a", 3, "done")
						}
						return
					}
					switch mode {
					case "500":
						w.WriteHeader(500)
					case "malformed":
						_, _ = io.WriteString(w, "{}\n")
					default:
						row(w, 1)
						row(w, 2)
					}
				}
			}
			f := newFixture(t, h, true)
			_, ids, err := f.st.Attach(context.Background(), "prior", false, []store.Observation{{Scraper: "fmcsa", SourceID: "third", Digest: "third", Reading: sources.Reading{Name: "prior"}}})
			if err != nil {
				t.Fatal(err)
			}
			p, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner"}, "")
			if err != nil {
				t.Fatal(err)
			}
			end := f.ended(p.ID)
			if mode == "missing_current" {
				if end.Status != store.StatusDone || end.Rows != 0 || end.Judged != 1 {
					t.Fatal(end)
				}
			} else {
				if end.Status != store.StatusFailed || end.Reason != store.ReasonScrapes || failedCounts(end) != (store.Counts{}) {
					t.Fatal(end)
				}
			}
			ls, _ := f.st.Links(context.Background(), ids[0])
			if ls[0].Gone {
				t.Fatal(ls)
			}
		})
	}
}

// R-373Q-6C3X R-1B2C-MG7D R-035Y-UPID R-YOZH-AS4U
func TestDrainCancelsReadsAndPendingDelivery(t *testing.T) {
	t.Parallel()
	for _, which := range []string{"rows", "record"} {
		t.Run(which, func(t *testing.T) {
			entered := make(chan struct{})
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/current") {
					record(w, "run_a", 0, "done")
					return
				}
				if which == "rows" && strings.HasSuffix(r.URL.Path, "/record") {
					record(w, "run_a", 0, "done")
					return
				}
				close(entered)
				<-r.Context().Done()
			}, true)
			delivered := make(chan events.Outcome, 1)
			var p store.Pass
			if which == "rows" {
				var err error
				p, err = f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner"}, "")
				if err != nil {
					t.Fatal(err)
				}
			} else {
				go func() { delivered <- f.delivery("pending", "run_a") }()
			}
			waitSignal(t, entered)
			drained := make(chan struct{})
			go func() { f.eng.Drain(context.Background()); close(drained) }()
			waitSignal(t, drained)
			if which == "rows" {
				p = f.ended(p.ID)
				if p.Status != store.StatusFailed || p.Reason != store.ReasonInterrupted || failedCounts(p) != (store.Counts{}) {
					t.Fatal(p)
				}
				f.flush()
				if len(f.ec.Events()) != 2 || f.ec.Events()[1].Name != trail.Finished {
					t.Fatal(f.ec.Events())
				}
			} else {
				select {
				case out := <-delivered:
					if out != events.Fail(passes.Stopping) {
						t.Fatal(out)
					}
				case <-time.After(30 * time.Second):
					t.Fatal("pending record read not cancelled")
				}
				if len(f.list()) != 0 {
					t.Fatal("recorded after drain")
				}
			}
			rp, err := f.eng.Ingest(context.Background(), identity.Caller{}, "")
			assertRefusal(t, rp, err, passes.RefusalStopping)
			if f.delivery("post", "run_b") != events.Fail(passes.Stopping) {
				t.Fatal("delivery after drain")
			}
		})
	}
}

// R-2PU0-C7JL R-ZC5K-KF81 R-1B2C-MG7D
func TestRecoverAndUnrecordableEnding(t *testing.T) {
	f := newFixture(t, nil, false)
	original, err := f.st.AddPass(context.Background(), store.Pass{Kind: store.KindIngest, Origin: store.OriginRun, Trigger: "old_run", Delivery: "old_event", UserID: "old_user", RequestID: "old_request"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := events.NewContext(context.Background(), events.Cause{ID: "evt_0404040404040404", Depth: 2})
	if err = f.eng.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := f.st.GetPass(context.Background(), original.ID)
	if err != nil || p.Status != store.StatusFailed || p.Reason != store.ReasonInterrupted {
		t.Fatal(p, err)
	}
	f.flush()
	es := f.ec.Events()
	if len(es) != 1 || es[0].Name != trail.Finished || es[0].Cause != "" || es[0].Depth != 0 || es[0].User != original.UserID || es[0].RequestID != original.RequestID || len(f.requests()) != 0 {
		t.Fatal(es)
	}
	f.d.SetFailing(true)
	if err = f.eng.Recover(context.Background()); !errors.Is(err, store.ErrUnreachable) {
		t.Fatal(err)
	}
	f.d.SetFailing(false)
	t.Run("ending", func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/current") {
				close(entered)
				select {
				case <-release:
					record(w, "run_a", 0, "done")
				case <-r.Context().Done():
				}
				return
			}
		}, true)
		p, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner"}, "")
		if err != nil {
			t.Fatal(err)
		}
		waitSignal(t, entered)
		f.d.SetFailing(true)
		close(release)
		done := make(chan struct{})
		go func() { f.eng.Drain(context.Background()); close(done) }()
		waitSignal(t, done)
		f.d.SetFailing(false)
		stored, err := f.st.GetPass(context.Background(), p.ID)
		if err != nil || stored.Status != store.StatusRunning {
			t.Fatal(stored, err)
		}
		f.flush()
		if len(f.ec.Events()) != 1 || f.ec.Events()[0].Name != trail.Started {
			t.Fatal(f.ec.Events())
		}
		if err = f.eng.Recover(context.Background()); err != nil {
			t.Fatal(err)
		}
		if f.ended(p.ID).Reason != store.ReasonInterrupted {
			t.Fatal("not recovered")
		}
	})
}

// R-PVFQ-YZV0 R-3NZ7-1SB1 R-SGG7-YQ5M R-TGML-IM9D
func TestConcurrentStarts(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{}, 32)
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/record") {
			record(w, "other", 0, "done")
			return
		}
		entered <- struct{}{}
		<-r.Context().Done()
	}, true)
	var wg sync.WaitGroup
	results := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Go(func() {
			_, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner"}, "")
			results <- err
		})
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else {
			var rf *passes.Refusal
			if !errors.As(err, &rf) || rf.Word != passes.RefusalBusy {
				t.Fatal(err)
			}
		}
	}
	if successes != 1 || len(f.list()) != 1 {
		t.Fatal(successes, f.list())
	}
	waitSignal(t, entered)
	if f.delivery("race_event", "other") != events.OK() {
		t.Fatal("independent ingest refused")
	}
	wg.Go(func() { f.eng.Drain(context.Background()) })
	wg.Go(func() { _ = f.eng.Recover(context.Background()) })
	wg.Go(func() { _, _ = f.eng.Ingest(context.Background(), identity.Caller{}, "") })
	wg.Go(func() { _ = f.delivery("after", "another") })
	wg.Wait()
	if ps := f.list(); len(ps) != 2 || ps[0].Status != store.StatusFailed || ps[0].Reason != store.ReasonInterrupted || ps[1].Status != store.StatusFailed || ps[1].Reason != store.ReasonInterrupted {
		t.Fatal(ps)
	}
}

type failCandidateRandom struct{ first bool }

func (r *failCandidateRandom) Read(b []byte) (int, error) {
	if r.first {
		return 0, io.ErrUnexpectedEOF
	}
	r.first = true
	for i := range b {
		b[i] = 0x5a
	}
	return len(b), nil
}

// R-035Y-UPID
func TestStoreFailureReason(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/current") {
			record(w, "run_a", 1, "done")
			return
		}
		row(w, 1)
	}, true)
	f.eng.Drain(context.Background())
	f.st = store.New(f.d, store.Config{Now: func() time.Time { return time.Unix(100000, 0) }, Rand: &failCandidateRandom{}})
	f.eng = passes.New(passes.Config{f.st, sources.New(fmcsa.New()), f.sc, nil, f.w, f.em, nil, nil, nil, nil, nil})
	p, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner"}, "")
	if err != nil {
		t.Fatal(err)
	}
	p = f.ended(p.ID)
	if p.Status != store.StatusFailed || p.Reason != store.ReasonStore || failedCounts(p) != (store.Counts{}) {
		t.Fatal(p)
	}
}

// R-SGG7-YQ5M
func TestRefusalPrecedence(t *testing.T) {
	f := newFixture(t, nil, false)
	_, err := f.st.AddPass(context.Background(), store.Pass{Kind: store.KindIngest, Origin: store.OriginRun, Trigger: "existing", Delivery: "existing_event"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.eng.Ingest(context.Background(), identity.Caller{}, "")
	assertRefusal(t, p, err, passes.RefusalUnavailable)
	f.eng.Drain(context.Background())
	p, err = f.eng.Ingest(context.Background(), identity.Caller{}, "")
	assertRefusal(t, p, err, passes.RefusalStopping)
	if len(f.list()) != 1 || len(f.requests()) != 0 {
		t.Fatal("refusal effects")
	}
	f.flush()
	if len(f.ec.Events()) != 0 || len(f.tc.Events()) != 0 {
		t.Fatal("refusal events")
	}
}

// R-253P-U3XS R-DP1S-UVZC R-TGML-IM9D
func TestDeliveryOutlivesStartingContext(t *testing.T) {
	t.Parallel()
	for _, alreadyCancelled := range []bool{false, true} {
		t.Run(fmt.Sprint(alreadyCancelled), func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/record") {
					record(w, "run_a", 1, "done")
					return
				}
				close(entered)
				select {
				case <-release:
					row(w, 1)
				case <-r.Context().Done():
				}
			}, true)
			ctx, cancel := context.WithCancel(identity.NewContext(context.Background(), identity.Caller{RequestID: "delivery_request"}))
			defer cancel()
			if alreadyCancelled {
				cancel()
			}
			out := f.eng.Deliver(ctx, events.Delivery{Event: events.Event{ID: "evt_0505050505050505", Name: trail.Accepted, Attrs: events.Attrs{"scraper": "fmcsa", "run": "run_a", "status": "done"}}})
			if out != events.OK() {
				t.Fatal(out)
			}
			waitSignal(t, entered)
			p := f.list()[0]
			if p.Status != store.StatusRunning {
				t.Fatal(p)
			}
			cancel()
			close(release)
			if end := f.ended(p.ID); end.Status != store.StatusDone {
				t.Fatal(end)
			}
			reqs := f.requests()
			if len(reqs) != 2 || reqs[0].path != "/runs/run_a/record" || reqs[1].path != "/runs/run_a/rows" {
				t.Fatal(reqs)
			}
			for _, r := range reqs {
				if r.user != "candidates" || r.email != "" || r.id != "delivery_request" {
					t.Fatal(r)
				}
			}
		})
	}
}

// R-1B2C-MG7D
func TestDrainDeadlineWhileEndingHeld(t *testing.T) {
	entered := make(chan struct{})
	f := newFixture(t, func(_ http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }, true)
	f.eng.Drain(context.Background())
	ending, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	var calls atomic.Int64
	f.st = store.New(f.d, store.Config{Now: func() time.Time {
		if calls.Add(1) == 2 {
			close(ending)
			<-release
		}
		return time.Unix(100000, 0)
	}, Rand: &random{}})
	f.eng = passes.New(passes.Config{f.st, sources.New(fmcsa.New()), f.sc, nil, f.w, f.em, nil, nil, nil, nil, nil})
	p, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner"}, "")
	if err != nil {
		t.Fatal(err)
	}
	waitSignal(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drained := make(chan struct{})
	go func() { f.eng.Drain(ctx); close(drained) }()
	waitSignal(t, ending)
	select {
	case <-drained:
		t.Fatal("drain returned before ending or deadline")
	default:
	}
	cancel()
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("drain exceeded cancelled deadline")
	}
	releaseOnce.Do(func() { close(release) })
	if end := f.ended(p.ID); end.Reason != store.ReasonInterrupted {
		t.Fatal(end)
	}
}

// R-2PU0-C7JL R-PVFQ-YZV0
func TestRecoverSettlesActivePass(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	f := newFixture(t, func(_ http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }, true)
	p, err := f.eng.Ingest(context.Background(), identity.Caller{UserID: "owner", RequestID: "request"}, "")
	if err != nil {
		t.Fatal(err)
	}
	waitSignal(t, entered)
	before := f.requests()
	if err = f.eng.Recover(events.NewContext(context.Background(), events.Cause{ID: "evt_0606060606060606", Depth: 2})); err != nil {
		t.Fatal(err)
	}
	stored, err := f.st.GetPass(context.Background(), p.ID)
	if err != nil || stored.Status != store.StatusFailed || stored.Reason != store.ReasonInterrupted {
		t.Fatal(stored, err)
	}
	if !reflect.DeepEqual(before, f.requests()) {
		t.Fatal("recover read scrapes")
	}
	f.eng.Drain(context.Background())
	f.flush()
	es := f.ec.Events()
	if len(es) != 2 || es[1].Name != trail.Finished || es[1].Cause != "" || es[1].Depth != 0 {
		t.Fatal(es)
	}
}

func failedCounts(p store.Pass) store.Counts {
	return store.Counts{Rows: p.Rows, New: p.New, Changed: p.Changed, Unchanged: p.Unchanged, Gone: p.Gone, Created: p.Created, Linked: p.Linked, Judged: p.Judged, Unranged: p.Unranged, Derived: p.Derived, Due: p.Due, Fetched: p.Fetched, HTTPS: p.HTTPS, HTTP: p.HTTP, None: p.None, Runs: p.Runs, RunsFailed: p.RunsFailed, Pages: p.Pages, Cost: p.Cost, ParcelsRead: p.ParcelsRead, ByLabel: p.ByLabel, ByValue: p.ByValue, ByCandidate: p.ByCandidate, ParksCreated: p.ParksCreated, ParksUpdated: p.ParksUpdated, ParksGone: p.ParksGone, ParksGrown: p.ParksGrown, ParksWalked: p.ParksWalked, Circles: p.Circles, Requests: p.Requests, Found: p.Found, NewCandidates: p.NewCandidates}
}

// R-3HVJ-T91E
func TestPassHandlersForwardValidDeliveries(t *testing.T) {
	for _, name := range []string{trail.Accepted, trail.AcceptedJudge} {
		t.Run(name, func(t *testing.T) {
			var want store.Pass
			for _, throughHandler := range []bool{false, true} {
				f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/record") {
						record(w, "run_a", 0, store.StatusDone)
					}
				}, true)
				d := events.Delivery{Event: events.Event{ID: "forwarded-event", Name: name, Attrs: events.Attrs{"scraper": "fmcsa", "run": "run_a", "status": store.StatusDone}}}
				deliver := f.eng.Deliver
				if throughHandler {
					deliver = f.eng.Handlers()[name]
				}
				if out := deliver(t.Context(), d); out != events.OK() {
					t.Fatal(out)
				}
				ps := f.list()
				if len(ps) != 1 {
					t.Fatal(ps)
				}
				got := f.ended(ps[0].ID)
				if throughHandler {
					if !reflect.DeepEqual(got, want) {
						t.Fatal(got, want)
					}
				} else {
					want = got
				}
			}
		})
	}
}
