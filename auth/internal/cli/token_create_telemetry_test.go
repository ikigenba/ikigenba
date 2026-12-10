package cli

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/auth/internal/store"
)

// R-86A9-0P1X: this initializer requires a constant expression.
const tokenCreateDeliveryWait time.Duration = DeliveryWait

func TestTokenCreateDeliveryBudget(t *testing.T) {
	if _, ok := any(DeliveryWait).(time.Duration); !ok {
		t.Fatalf("DeliveryWait has type %T, want time.Duration", DeliveryWait)
	}
	if tokenCreateDeliveryWait != 10*time.Second {
		t.Fatalf("DeliveryWait = %v, want 10s", tokenCreateDeliveryWait)
	}
	// R-87I5-EGSM
	var backoff time.Duration
	for n := 1; n < telemetry.Attempts; n++ {
		backoff += telemetry.RetryBackoff << (n - 1)
	}
	if budget := 2 * (telemetry.Attempts*telemetry.AttemptTimeout + backoff); DeliveryWait <= budget {
		t.Fatalf("DeliveryWait = %v, must outlast %v for two events", DeliveryWait, budget)
	}
}

func tokenTrailProcess(t *testing.T, existingUser bool) Process {
	t.Helper()
	p := tokenCreateTestProcess(t)
	p.Now = func() time.Time {
		return time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("offset", 3600))
	}
	if existingUser {
		d := openTokenCreateTestDB(t, p, nil)
		_, created, err := store.New(d, zeroRand{}).UpsertUserOnLogin(tokenCreateTestIssuer, tokenCreateTestSubject, tokenCreateTestEmail, p.Now())
		if closeErr := d.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || !created {
			t.Fatalf("seeding user: created=%t, err=%v", created, err)
		}
	}
	return p
}

func wantTokenTrail(t *testing.T, p Process, existingUser bool) []telemetry.Event {
	t.Helper()
	id := tokenCreateTestIdentity(t, p, tokenCreateTestSecret(t, p))
	base := telemetry.Event{Service: "auth", User: id.UserID, Time: p.Now().UTC().Truncate(time.Microsecond)}
	mint := base
	mint.Name, mint.Attrs = "token.minted", telemetry.Attrs{"token": id.TokenID}
	if existingUser {
		return []telemetry.Event{mint}
	}
	base.Name = "user.created"
	return []telemetry.Event{base, mint}
}

func assertTokenTrail(t *testing.T, got, want []telemetry.Event) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	for i, event := range got {
		expected := want[i]
		if event.Service != expected.Service || event.Name != expected.Name || event.RequestID != expected.RequestID ||
			event.User != expected.User || event.Time != expected.Time || len(event.Attrs) != len(expected.Attrs) ||
			event.Attrs["token"] != expected.Attrs["token"] {
			t.Fatalf("event %d = %+v, want %+v", i, event, expected)
		}
	}
}

func TestTokenCreateCapturedTrail(t *testing.T) {
	for _, tc := range []struct {
		name         string
		existingUser bool
	}{
		{name: "new user"},                          // R-8M4X-ZPOY
		{name: "existing user", existingUser: true}, // R-8NCU-DHFN
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tokenTrailProcess(t, tc.existingUser)
			capture := &telemetry.Capture{}
			stderr := &tokenTrailStderr{}
			p.Sink, p.Stderr = capture, stderr
			ctx := identity.NewContext(t.Context(), identity.Caller{
				RequestID: "0123456789abcdef0123456789abcdef",
				UserID:    "caller",
			})

			// R-WGT2-02BD: successful delivery ends the wait promptly.
			run := awaitTokenTrail(t, startTokenTrailRun(ctx, p), DeliveryWait/2, "Run")
			if elapsed := run.finished.Sub(run.started); elapsed > DeliveryWait/2 {
				t.Fatalf("capture Run took %v, limit %v", elapsed, DeliveryWait/2)
			}
			if run.code != 0 {
				t.Fatalf("Run = %d, stderr writes = %q", run.code, stderr.writes())
			}
			// R-WFL5-MAKO: the capture has exactly the specified domain events.
			assertTokenTrail(t, capture.Events(), wantTokenTrail(t, p, tc.existingUser))
			// R-8KX1-LXY9: there is no schema warning or undelivered event here.
			if got := stderr.writes(); len(got) != 0 {
				t.Fatalf("stderr writes = %q", got)
			}
		})
	}
}

func TestTokenCreateRejectedTrail(t *testing.T) {
	// R-8OKQ-R96C R-8KX1-LXY9 R-WFL5-MAKO
	for _, tc := range []struct {
		name                string
		existingUser, ahead bool
	}{
		{name: "new user"},
		{name: "existing user", existingUser: true},
		{name: "new user on newer schema", ahead: true},
		{name: "existing user on newer schema", existingUser: true, ahead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tokenTrailProcess(t, tc.existingUser)
			var wantWrites []string
			if tc.ahead {
				changeDatabase(t, p, fmt.Sprintf("INSERT INTO schema_migrations(version,applied_at) VALUES (%d, '2026-01-02T03:04:05.000000Z')", unknownMigrationVersion(t)))
				var warning bytes.Buffer
				d := openTokenCreateTestDB(t, p, &warning)
				if err := d.Close(); err != nil {
					t.Fatal(err)
				}
				wantWrites = append(wantWrites, warning.String())
			}
			sink := &observedSink{reject: true}
			stderr := &tokenTrailStderr{}
			p.Sink, p.Stderr = sink, stderr
			ctx := t.Context()
			done := make(chan int, 1)
			go func() { done <- Run(ctx, p) }()
			code := awaitTokenTrail(t, done, DeliveryWait/2, "Run with rejected delivery")
			writes, events := stderr.writes(), sink.capture.Events()
			if code != 0 {
				t.Fatalf("Run = %d, stderr writes = %q", code, writes)
			}
			wantEvents := wantTokenTrail(t, p, tc.existingUser)
			assertTokenTrail(t, events, wantEvents)
			for _, event := range wantEvents {
				body, err := event.MarshalJSON()
				if err != nil {
					t.Fatal(err)
				}
				wantWrites = append(wantWrites, "auth: undelivered event: "+string(body)+"\n")
			}
			if !slices.Equal(writes, wantWrites) {
				t.Fatalf("stderr writes = %q, want %q", writes, wantWrites)
			}
		})
	}
}

type tokenTrailStderr struct {
	active  atomic.Int32
	overlap atomic.Bool
	mu      sync.Mutex
	calls   []string
}

func (w *tokenTrailStderr) Write(b []byte) (int, error) {
	if w.active.Add(1) != 1 {
		w.overlap.Store(true)
	}
	defer w.active.Add(-1)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, string(b))
	return len(b), nil
}

func (w *tokenTrailStderr) writes() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.calls)
}

type tokenTrailRun struct {
	code              int
	started, finished time.Time
}

func startTokenTrailRun(ctx context.Context, p Process) <-chan tokenTrailRun {
	done := make(chan tokenTrailRun, 1)
	go func() {
		started := time.Now()
		code := Run(ctx, p)
		done <- tokenTrailRun{code: code, started: started, finished: time.Now()}
	}()
	return done
}

func awaitTokenTrail[T any](t *testing.T, signal <-chan T, limit time.Duration, description string) T {
	t.Helper()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case value := <-signal:
		return value
	case <-timer.C:
		t.Fatalf("%s did not finish within %v", description, limit)
		var zero T
		return zero
	}
}

type heldTokenTrailSink struct {
	firstCall chan time.Time
	minted    chan struct{}
	release   chan struct{}
	first     sync.Once
	mint      sync.Once
}

func newHeldTokenTrailSink(t *testing.T) (*heldTokenTrailSink, func()) {
	t.Helper()
	sink := &heldTokenTrailSink{firstCall: make(chan time.Time, 1), minted: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(sink.release) })
	t.Cleanup(release)
	return sink, release
}

func (s *heldTokenTrailSink) Deliver(ctx context.Context, event telemetry.Event) error {
	s.first.Do(func() { s.firstCall <- time.Now() })
	<-s.release
	if event.Name == "user.created" {
		return rejectingSink{}.Deliver(ctx, event)
	}
	if event.Name == "token.minted" {
		defer s.mint.Do(func() { close(s.minted) })
	}
	return nil
}

func TestTokenCreateDeliveryWait(t *testing.T) {
	// R-WAPK-37LW: the held sink cannot shorten or extend the delivery wait.
	p := tokenTrailProcess(t, false)
	sink, release := newHeldTokenTrailSink(t)
	p.Sink, p.Stderr = sink, &tokenTrailStderr{}
	done := startTokenTrailRun(t.Context(), p)
	first := awaitTokenTrail(t, sink.firstCall, DeliveryWait/2, "first Deliver call")
	run := awaitTokenTrail(t, done, DeliveryWait+time.Second, "Run with held delivery")
	release()
	if run.code != 0 {
		t.Fatalf("Run = %d", run.code)
	}
	if elapsed := run.finished.Sub(run.started); elapsed < DeliveryWait {
		t.Fatalf("Run returned after %v, before DeliveryWait %v", elapsed, DeliveryWait)
	}
	if elapsed := run.finished.Sub(first); elapsed > DeliveryWait+time.Second {
		t.Fatalf("Run returned %v after Deliver began, limit %v", elapsed, DeliveryWait+time.Second)
	}
	tokenCreateTestIdentity(t, p, tokenCreateTestSecret(t, p))
}

func TestTokenCreateCanceledDeliveryWait(t *testing.T) {
	p := tokenTrailProcess(t, false)
	sink, release := newHeldTokenTrailSink(t)
	stderr := &tokenTrailStderr{}
	p.Sink, p.Stderr = sink, stderr
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startTokenTrailRun(ctx, p)
	awaitTokenTrail(t, sink.firstCall, DeliveryWait/2, "first Deliver call")

	// R-WBXG-GZCL: cancellation ends the wait while Deliver is held.
	canceled := time.Now()
	cancel()
	run := awaitTokenTrail(t, done, DeliveryWait/2, "Run after cancel")
	if elapsed := run.finished.Sub(canceled); elapsed < 0 || elapsed > DeliveryWait/2 {
		t.Fatalf("Run returned %v from cancellation, limit %v", elapsed, DeliveryWait/2)
	}
	if run.code != 0 {
		t.Fatalf("Run = %d, stderr writes = %q", run.code, stderr.writes())
	}

	// R-WED9-8ITZ: the rejection after Run returns cannot add a write.
	before := stderr.writes()
	release()
	awaitTokenTrail(t, sink.minted, DeliveryWait/2, "token.minted delivery")
	if after := stderr.writes(); !slices.Equal(after, before) {
		t.Fatalf("stderr writes changed after Run returned: %q -> %q", before, after)
	}
	if stderr.overlap.Load() {
		t.Fatal("overlapping calls to Stderr.Write")
	}
	tokenCreateTestIdentity(t, p, tokenCreateTestSecret(t, p))
}
