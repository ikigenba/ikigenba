package links_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

var _ func(events.Sink, *store.Store) events.Sink = links.Sink

// answeringSink is a bus that answers with err until the test clears it.
type answeringSink struct {
	mu    sync.Mutex
	err   error
	tries int
	took  []events.Event
}

func (s *answeringSink) Deliver(_ context.Context, e events.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tries++
	if s.err == nil {
		s.took = append(s.took, e)
	}
	return s.err
}

func (s *answeringSink) answer(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *answeringSink) taken() []events.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]events.Event(nil), s.took...)
}

// emitThrough gives the fixture an emitter over links.Sink, whose pauses pass
// on a clock of its own.
func emitThrough(t *testing.T, f *fixture, inner events.Sink) {
	t.Helper()
	f.emitter.Shutdown(context.Background())
	var mu sync.Mutex
	clock := f.now
	f.emitter = events.New(events.Config{
		Service: "campaigns", Sink: links.Sink(inner, f.st), Emits: trail.Emits(), Rand: strings.NewReader(string(randomFixture(64))),
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		},
		Sleep: func(_ context.Context, d time.Duration) {
			mu.Lock()
			defer mu.Unlock()
			clock = clock.Add(d)
		},
	})
	t.Cleanup(func() { f.emitter.Shutdown(context.Background()) })
	f.h = links.Handler(f.config())
}

// R-Y19U-FBF8
func TestLostOpenedEventsAreToldAgainUntilTaken(t *testing.T) {
	for name, lose := range map[string]error{
		"refused":  fmt.Errorf("bus says no: %w", events.ErrRejected),
		"given up": errors.New("bus is down"),
		"dropped":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			bus := &answeringSink{err: lose}
			emitThrough(t, f, bus)
			if lose == nil {
				f.emitter.Shutdown(context.Background())
			}
			id := tracking(t, f, store.TrackingInput{Candidate: "cand_3333333333333333"})
			at := f.now.UTC().Format(time.RFC3339)
			answer(t, serve(f.h, "/t/"+f.piece.Token, identity.Caller{}), campaignPage)
			answer(t, serve(f.h, "/t/"+id.Code, identity.Caller{}), homepage)
			flushBoth(t, f)
			if len(bus.taken()) != 0 || (lose != nil && bus.tries < 2) {
				t.Fatalf("bus took %+v in %d tries", bus.taken(), bus.tries)
			}
			bus.answer(nil)
			if lose == nil {
				emitThrough(t, f, bus)
			}
			sweep := func() {
				t.Helper()
				await(t, links.StartSweep(context.Background(), f.config(), nil))
				flushBoth(t, f)
			}
			f.now = f.now.Add(store.RetellAfter - time.Second)
			sweep()
			if len(bus.taken()) != 0 {
				t.Fatalf("told again too early: %+v", bus.taken())
			}
			f.now = f.now.Add(time.Second)
			sweep()
			took := bus.taken()
			if len(took) != 2 || took[0].Name != trail.EventMemberOpened || took[1].Name != trail.EventTrackingOpened ||
				!reflect.DeepEqual(took[0].Attrs, events.Attrs{"campaign": f.campaign.ID, "candidate": f.piece.Candidate, "at": at}) ||
				!reflect.DeepEqual(took[1].Attrs, events.Attrs{"tracking_id": id.ID, "candidate": id.Candidate, "at": at}) {
				t.Fatalf("told again: %+v", took)
			}
			f.now = f.now.Add(24 * time.Hour)
			sweep()
			if len(bus.taken()) != 2 {
				t.Fatalf("told after the bus took it: %+v", bus.taken())
			}
		})
	}
}

// R-Y19U-FBF8
func TestSinkMarksOnlyWhatInnerTook(t *testing.T) {
	refusal := errors.New("refusal of its own")
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for _, c := range []struct {
		name  string
		ctx   context.Context
		inner error
		other bool
		told  bool
	}{
		{name: "taken", ctx: context.Background(), told: true},
		{name: "taken as the context ended", ctx: ended, told: true},
		{name: "refused", ctx: context.Background(), inner: refusal},
		{name: "another event", ctx: context.Background(), other: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			id := tracking(t, f, store.TrackingInput{Candidate: "cand_3333333333333333"})
			for _, code := range []string{f.piece.Token, id.Code} {
				if _, err := f.st.Visit(context.Background(), code, store.VisitInput{}); err != nil {
					t.Fatal(err)
				}
			}
			member, tracked := trail.EventMemberOpened, trail.EventTrackingOpened
			if c.other {
				member, tracked = trail.EventMemberAdded, trail.EventTrackingVisited
			}
			inner := &answeringSink{err: c.inner}
			sink := links.Sink(inner, f.st)
			sent := []events.Event{
				{Name: member, Attrs: events.Attrs{"campaign": f.campaign.ID, "candidate": f.piece.Candidate, "at": "x"}},
				{Name: tracked, Attrs: events.Attrs{"tracking_id": id.ID, "candidate": id.Candidate, "at": "x"}},
			}
			for _, e := range sent {
				if err := sink.Deliver(c.ctx, e); !errors.Is(err, c.inner) {
					t.Fatalf("Deliver = %v want %v", err, c.inner)
				}
			}
			if c.inner == nil && !reflect.DeepEqual(inner.taken(), sent) {
				t.Fatalf("inner took %+v", inner.taken())
			}
			f.now = f.now.Add(store.RetellAfter)
			_, members, err := f.st.MarkOpened(context.Background(), store.MemberKey{}, 10)
			if err != nil {
				t.Fatal(err)
			}
			_, ids, err := f.st.MarkTrackingOpened(context.Background(), "", 10)
			if err != nil {
				t.Fatal(err)
			}
			if (len(members) == 0) != c.told || (len(ids) == 0) != c.told {
				t.Fatalf("still untold: %+v %+v", members, ids)
			}
		})
	}
	f := setup(t)
	f.d.SetFailing(true)
	for _, name := range []string{trail.EventMemberOpened, trail.EventTrackingOpened} {
		if err := links.Sink(&answeringSink{}, f.st).Deliver(context.Background(), events.Event{Name: name}); err != nil {
			t.Fatalf("a mark that failed failed the delivery: %v", err)
		}
	}
}
