package links_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

var _ func(links.Config) http.Handler = links.Handler

// R-VSSH-6GHE
func TestConfigContract(t *testing.T) {
	f := setup(t)
	cfg := links.Config(struct {
		Store              *store.Store
		Telemetry          *telemetry.Writer
		Events             *events.Emitter
		DefaultDestination string
		Unknown            *links.Limiter
		Pages              *checks.Checker
	}{f.st, f.writer, f.emitter, homepage, f.unknown, f.pages})
	handler := links.Handler
	answer(t, serve(handler(cfg), "/t/"+f.piece.Token, identity.Caller{}), f.campaign.Destination)
}

func serve(handler http.Handler, path string, caller identity.Caller) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r = r.WithContext(identity.NewContext(r.Context(), caller))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func flushBoth(t *testing.T, f *fixture) {
	t.Helper()
	flush(t, f)
	if err := f.emitter.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func memberPieces(t *testing.T, f *fixture) []store.PieceRow {
	t.Helper()
	m, err := f.st.GetMember(context.Background(), f.campaign.ID, f.piece.Candidate)
	if err != nil {
		t.Fatal(err)
	}
	return m.Pieces
}

// R-U65Q-KQI8 R-7SRU-MHVW
func TestFirstOpenAndOnlyFirstOpen(t *testing.T) {
	f := setup(t)
	caller := identity.Caller{UserID: "owner", RequestID: "first-open-request"}
	answer(t, request(t, f, http.MethodGet, "/t/"+f.piece.Token, nil, &caller), f.campaign.Destination)
	flushBoth(t, f)
	got := f.capture.Events()
	wantAttrs := telemetry.Attrs{"campaign": f.campaign.ID, "candidate": f.piece.Candidate, "at": f.now.UTC().Truncate(time.Second).Format(time.RFC3339)}
	if len(got) != 2 || got[0].Name != trail.EventVisited || got[1].Name != trail.EventMemberOpened || !reflect.DeepEqual(got[1].Attrs, wantAttrs) || got[1].RequestID != caller.RequestID || got[1].User != "" {
		t.Fatalf("first open trail: %+v", got)
	}
	bus := f.bus.Events()
	if len(bus) != 1 || bus[0].Name != trail.EventMemberOpened || !reflect.DeepEqual(bus[0].Attrs, events.Attrs(wantAttrs)) || bus[0].RequestID != caller.RequestID || bus[0].User != "" {
		t.Fatalf("first open bus: %+v", bus)
	}
	for _, p := range memberPieces(t, f) {
		answer(t, request(t, f, http.MethodGet, "/t/"+p.Piece.Token, nil, &caller), f.campaign.Destination)
	}
	for _, item := range []struct{ method, path string }{{http.MethodGet, "/t/" + strings.Repeat("a", 26)}, {http.MethodPost, "/t/" + f.piece.Token}, {http.MethodGet, "/t/"}} {
		answer(t, request(t, f, item.method, item.path, nil, &caller), homepage)
	}
	if err := f.d.Close(); err != nil {
		t.Fatal(err)
	}
	answer(t, request(t, f, http.MethodGet, "/t/"+f.piece.Token, nil, &caller), homepage)
	flushBoth(t, f)
	if len(f.bus.Events()) != 1 {
		t.Fatalf("later bus events: %+v", f.bus.Events())
	}
	for _, e := range f.capture.Events()[2:] {
		if e.Name != trail.EventVisited {
			t.Fatalf("later trail event: %+v", e)
		}
	}
}

// R-U8LJ-C9ZM
func TestConcurrentFirstVisits(t *testing.T) {
	f := setup(t)
	pieces := memberPieces(t, f)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			<-start
			w := serve(f.h, "/t/"+pieces[i%len(pieces)].Piece.Token, identity.Caller{UserID: "owner", RequestID: fmt.Sprintf("parallel-%d", i)})
			answer(t, w, f.campaign.Destination)
		})
	}
	close(start)
	wg.Wait()
	flushBoth(t, f)
	count := 0
	for _, p := range pieces {
		vs, err := f.st.ListVisits(context.Background(), p.Piece.ID, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		count += len(vs)
	}
	if count != 8 {
		t.Fatalf("visits = %d", count)
	}
	var opened []telemetry.Event
	for _, e := range f.capture.Events() {
		if e.Name == trail.EventMemberOpened {
			opened = append(opened, e)
		}
	}
	bus := f.bus.Events()
	if len(opened) != 1 || len(bus) != 1 || opened[0].RequestID != bus[0].RequestID || !strings.HasPrefix(opened[0].RequestID, "parallel-") {
		t.Fatalf("opens: trail %+v bus %+v", opened, bus)
	}
}

type blockedTelemetry struct {
	capture telemetry.Capture
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockedTelemetry) Deliver(ctx context.Context, e telemetry.Event) error {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return s.capture.Deliver(ctx, e)
}

type blockedEvents struct {
	capture events.Capture
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockedEvents) Deliver(ctx context.Context, e events.Event) error {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return s.capture.Deliver(ctx, e)
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal("operation did not finish")
	}
}

func blockedSinks(t *testing.T, f *fixture, blockTrail, blockBus bool) (*blockedTelemetry, *blockedEvents) {
	t.Helper()
	tr := &blockedTelemetry{entered: make(chan struct{}), release: make(chan struct{})}
	bus := &blockedEvents{entered: make(chan struct{}), release: make(chan struct{})}
	if !blockTrail {
		close(tr.release)
	}
	if !blockBus {
		close(bus.release)
	}
	f.writer.Shutdown(context.Background(), "test")
	f.emitter.Shutdown(context.Background())
	now := f.now
	f.writer = telemetry.New(telemetry.Config{Service: "campaigns", Sink: tr, Now: func() time.Time { return now }, Rand: strings.NewReader(string(randomFixture(61))), Sleep: func(context.Context, time.Duration) {}})
	f.emitter = events.New(events.Config{Service: "campaigns", Sink: bus, Emits: trail.Emits(), Now: func() time.Time { return now }, Rand: strings.NewReader(string(randomFixture(62))), Sleep: func(context.Context, time.Duration) {}})
	f.h = links.Handler(f.config())
	t.Cleanup(func() {
		if blockTrail {
			select {
			case <-tr.release:
			default:
				close(tr.release)
			}
		}
		if blockBus {
			select {
			case <-bus.release:
			default:
				close(bus.release)
			}
		}
	})
	return tr, bus
}

// R-82J1-ONTG
func TestVisitsAnswerWhileSinksBlock(t *testing.T) {
	for _, blocks := range []struct{ trail, bus bool }{{true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprintf("%t-%t", blocks.trail, blocks.bus), func(t *testing.T) {
			f := setup(t)
			tr, bus := blockedSinks(t, f, blocks.trail, blocks.bus)
			server := httptest.NewServer(f.h)
			defer server.Close()
			first := wireAnswer(t, server, http.MethodGet, "/t/"+f.piece.Token)
			await(t, tr.entered)
			await(t, bus.entered)
			second := wireAnswer(t, server, http.MethodGet, "/t/"+f.piece.Token)
			if first != second || !strings.Contains(first, "Location: "+campaignPage+"\r\n") {
				t.Fatalf("answers\n%q\n%q", first, second)
			}
			if len(visits(t, f)) != 2 {
				t.Fatal("visits not recorded")
			}
		})
	}
}

// R-7MOC-PN6F R-7SRU-MHVW
func TestFirstVisitOfAnIDMadeForABusiness(t *testing.T) {
	f := setup(t)
	caller := identity.Caller{UserID: "owner", RequestID: "first-of-an-id"}
	made := tracking(t, f, store.TrackingInput{Candidate: "cand_3333333333333333"})
	labelled := tracking(t, f, store.TrackingInput{Label: "an ad"})
	first := f.now.UTC().Truncate(time.Second).Format(time.RFC3339)
	for _, code := range []string{made.Code, made.Code, labelled.Code} {
		answer(t, serve(f.h, "/t/"+code, caller), homepage)
		f.now = f.now.Add(time.Hour)
	}
	flushBoth(t, f)
	attrs := map[string]any{"tracking_id": made.ID, "candidate": made.Candidate, "at": first}
	tr, bus := f.capture.Events(), f.bus.Events()
	var names []string
	for _, e := range tr {
		names = append(names, e.Name)
	}
	if !reflect.DeepEqual(names, []string{trail.EventTrackingVisited, trail.EventTrackingOpened, trail.EventTrackingVisited, trail.EventTrackingVisited}) {
		t.Fatalf("trail %v", names)
	}
	if !reflect.DeepEqual(tr[1].Attrs, telemetry.Attrs(attrs)) || tr[1].RequestID != caller.RequestID || tr[1].User != "" {
		t.Fatalf("opened in the trail: %+v", tr[1])
	}
	if len(bus) != 1 || bus[0].Name != trail.EventTrackingOpened || !reflect.DeepEqual(bus[0].Attrs, events.Attrs(attrs)) || bus[0].RequestID != caller.RequestID || bus[0].User != "" {
		t.Fatalf("bus: %+v", bus)
	}
}

// R-7MOC-PN6F
func TestConcurrentFirstVisitsOfAnID(t *testing.T) {
	f := setup(t)
	made := tracking(t, f, store.TrackingInput{Candidate: "cand_3333333333333333"})
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			answer(t, serve(f.h, "/t/"+made.Code, identity.Caller{}), homepage)
		})
	}
	close(start)
	wg.Wait()
	flushBoth(t, f)
	if bus := f.bus.Events(); len(bus) != 1 || len(f.capture.Events()) != 9 || len(trackingVisits(t, f, made.ID)) != 8 {
		t.Fatalf("bus %+v trail %+v", bus, f.capture.Events())
	}
}

// R-U65Q-KQI8
func TestLiveOpenUsesEarliestVisitLeftByEarlierRelease(t *testing.T) {
	f := setup(t)
	first, err := f.st.Visit(context.Background(), f.piece.Token, store.VisitInput{})
	if err != nil {
		t.Fatal(err)
	}
	clearMarkers(t, f)
	f.now = f.now.Add(time.Hour)
	answer(t, serve(f.h, "/t/"+f.piece.Token, identity.Caller{UserID: "owner", RequestID: "legacy-first"}), f.campaign.Destination)
	flushBoth(t, f)
	tr, bus := f.capture.Events(), f.bus.Events()
	want := first.First.UTC().Format(time.RFC3339)
	if len(tr) != 2 || len(bus) != 1 || tr[1].Name != trail.EventMemberOpened || tr[1].Attrs["at"] != want || bus[0].Attrs["at"] != want {
		t.Fatalf("earliest open: trail %+v bus %+v want %s", tr, bus, want)
	}
}
