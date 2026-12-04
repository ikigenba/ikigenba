package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/boxmcp"
	"github.com/ikigenba/ikigenba/accounts/internal/cloud"
	"github.com/ikigenba/ikigenba/accounts/internal/daemon"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// R-IIE7-9Y41
func TestPressureConstants(t *testing.T) {
	const tick = daemon.PressureTick
	const diagnostic string = daemon.DiagPressure
	if tick != 5*time.Second {
		t.Errorf("PressureTick = %v", tick)
	}
	for _, other := range []string{"", daemon.DiagArguments, daemon.DiagURL, daemon.DiagSetup,
		daemon.DiagFetch, daemon.DiagUpdate, daemon.DiagApply, daemon.DiagReport, daemon.DiagSocket,
		daemon.DiagForward, daemon.DiagBackup} {
		if diagnostic == other {
			t.Errorf("DiagPressure duplicates %q", other)
		}
	}
}

func drivePressure(s *boxScenario) *passDriver {
	pressure := newPassDriver(daemon.PressureTick)
	after := s.cfg.After
	s.cfg.After = func(d time.Duration) <-chan time.Time {
		if d == daemon.PressureTick {
			return pressure.timer()
		}
		return after(d)
	}
	return pressure
}

// R-IJM3-NPUQ R-IKU0-1HLF
func TestPressureStartsAfterFetchAndWaitsForReturnAndTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newBoxScenario(t)
		pressure, apply := drivePressure(s), newPassDriver(0)
		s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, apply: apply.fake(t), relieve: pressure.fake(t)}
		s.start(t)
		waitBox(t, s.polls)
		sendBox(t, s.states, reply{http.StatusBadGateway, ""})
		waitBox(t, s.polls)
		synctest.Wait()
		pressure.expectCount(t, 0)
		if len(pressure.timers) != 0 {
			t.Fatal("pressure timer before a successful fetch")
		}

		first := activeBoxState(1, "")
		s.state(t, first)
		initialApply := waitBox(t, apply.calls)
		initial, tick := pressure.expect(t, first)
		initial.release <- nil
		synctest.Wait()
		pressure.expectCount(t, 1)
		tick <- time.Time{}

		second, tick := pressure.expect(t, first)
		tick <- time.Time{}
		tick <- time.Time{}
		synctest.Wait()
		pressure.expectCount(t, 2)
		second.release <- nil
		third, tick := pressure.expect(t, first)
		synctest.Wait()
		pressure.expectCount(t, 3)

		initialApply.release <- nil
		waitBox(t, s.polls)
		next := activeBoxState(2, "")
		next.Backup = &protocol.Backup{Bucket: "latest-bucket"}
		s.state(t, next)
		if got := waitBox(t, apply.calls).state.Version; got != next.Version {
			t.Fatalf("Apply got version %d, want %d", got, next.Version)
		}
		third.release <- nil
		tick <- time.Time{}
		pressure.expect(t, next)
		s.cancel()
		waitBox(t, s.done)
		pressure.expectCount(t, 4)
		if len(pressure.timers) != 0 {
			t.Fatal("pressure timer without a pass")
		}
	})
}

// R-IJM3-NPUQ R-IKU0-1HLF
func TestPressureStartsDuringAnUpdateOnTheFirstFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newBoxScenario(t)
		pressure, install := drivePressure(s), newPassDriver(0)
		s.cfg.Machine = machineProbe{
			Machine: s.cfg.Machine,
			relieve: pressure.fake(t),
			install: func(ctx context.Context, _ io.Reader, _ string) error {
				return install.fake(t)(ctx, protocol.DesiredState{})
			},
		}
		s.onBinary = func() *http.Response { return boxHTTPReply(http.StatusOK, "new daemon") }
		s.start(t)
		waitBox(t, s.polls)
		first := activeBoxState(1, "new-daemon")
		s.state(t, first)
		installed := waitBox(t, install.calls)
		pressure.expect(t, first)
		installed.release <- nil
		waitBox(t, s.done)
		if s.result != nil {
			t.Errorf("Run = %v", s.result)
		}
	})
}

// R-IM1W-F9C4 R-IN9S-T12T
func TestPressureRunsIndependentlyOfRequestsAndOtherMachineCalls(t *testing.T) {
	synctest.Test(t, testPressureRunsIndependently)
}

func testPressureRunsIndependently(t *testing.T) {
	s := newBoxScenario(t)
	pressure := drivePressure(s)
	apply, inspect := newPassDriver(0), newPassDriver(0)
	stream, backup := newPassDriver(daemon.StreamTick), newPassDriver(daemon.BackupTick)
	after := s.cfg.After
	s.cfg.After = func(d time.Duration) <-chan time.Time {
		switch d {
		case daemon.StreamTick:
			return stream.timer()
		case daemon.BackupTick:
			return backup.timer()
		default:
			return after(d)
		}
	}
	install := newPassDriver(0)
	s.cfg.Machine = machineProbe{
		apply: apply.fake(t),
		inspect: func(ctx context.Context, state protocol.DesiredState) (protocol.Report, error) {
			return protocol.Report{OS: "test facts"}, inspect.fake(t)(ctx, state)
		},
		stream: stream.fake(t), backup: backup.fake(t), relieve: pressure.fake(t),
		install: func(ctx context.Context, _ io.Reader, _ string) error {
			return install.fake(t)(ctx, protocol.DesiredState{})
		},
	}
	var requests, metadata, sleeps atomic.Int64
	sleep := s.cfg.Sleep
	s.cfg.Sleep = func(ctx context.Context, d time.Duration) {
		sleeps.Add(1)
		sleep(ctx, d)
	}
	s.cfg.Metadata = metadataFunc(func(context.Context) (cloud.InstanceFacts, error) {
		metadata.Add(1)
		return cloud.InstanceFacts{InstanceID: "test-instance"}, nil
	})
	const boxMessage = `{"result":{}}`
	s.onBox = func(*http.Request) (*http.Response, error) { return boxHTTPReply(http.StatusOK, boxMessage), nil }
	s.onBinary = func() *http.Response { return boxHTTPReply(http.StatusOK, "new daemon") }
	transport := s.cfg.HTTP.Transport
	binary := make(chan struct{}, 1)
	reports, releaseReport := make(chan protocol.Report, 1), make(chan struct{})
	s.cfg.HTTP.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch req.URL.Path {
		case protocol.BinaryPath:
			binary <- struct{}{}
		case protocol.ReportPath:
			defer func() { _ = req.Body.Close() }()
			report, err := protocol.DecodeReport(req.Body)
			if err != nil {
				return nil, err
			}
			reports <- report
			select {
			case <-releaseReport:
				return boxHTTPReply(http.StatusNoContent, ""), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return transport.RoundTrip(req)
	})
	s.start(t)
	first, second := activeBoxState(1, ""), activeBoxState(2, "")
	waitBox(t, s.polls)
	s.state(t, first)
	call, tick := pressure.expect(t, first)
	waitBox(t, apply.calls).release <- nil
	inspection := waitBox(t, inspect.calls)
	stream.expect(t, first)
	backup.expect(t, first)

	// Progress while Inspect, Stream and Backup are all in progress.
	call.release <- nil
	tick <- time.Time{}
	call, tick = pressure.expect(t, first)
	inspection.release <- nil
	report := waitBox(t, reports)
	if report.Error != "" || report.Applied != 1 || report.Attempted != 1 ||
		report.InstanceID != "test-instance" || report.OS != "test facts" {
		t.Errorf("first report = %+v", report)
	}

	// The report holds the reconcile loop. Pressure by itself needs no
	// network request, signature, metadata lookup or sleep.
	counts := func() [4]int64 {
		return [4]int64{requests.Load(), metadata.Load(), s.signs.Load(), sleeps.Load()}
	}
	want := counts()
	call.release <- errors.New("pressure test failure")
	tick <- time.Time{}
	call, tick = pressure.expect(t, first)
	synctest.Wait()
	if got := counts(); got != want {
		t.Errorf("after a failed pass, requests, metadata calls, signatures and sleeps = %v, want %v", got, want)
	}
	call.release <- nil
	tick <- time.Time{}
	call, tick = pressure.expect(t, first)
	synctest.Wait()
	if got := counts(); got != want {
		t.Errorf("requests, metadata calls, signatures and sleeps = %v, want %v", got, want)
	}
	close(releaseReport)
	waitBox(t, s.polls)
	client, _ := s.dial(t, nil)
	socketLine(t, client, boxRequest(protocol.MethodToolsCall, "1")+"\n")
	expectBoxAnswer(t, client, boxmcp.Answer{Message: json.RawMessage(boxMessage)})

	// A held fetch, then Apply, can both overlap pressure work.
	call.release <- nil
	tick <- time.Time{}
	call, tick = pressure.expect(t, first)
	s.state(t, second)
	secondApply := waitBox(t, apply.calls)
	call.release <- nil
	tick <- time.Time{}
	call, tick = pressure.expect(t, second)
	secondApply.release <- nil
	waitBox(t, inspect.calls).release <- nil
	if report := waitBox(t, reports); report.Error != "" || report.Applied != 2 || report.Attempted != 2 {
		t.Errorf("second report = %+v", report)
	}
	waitBox(t, s.polls)

	third := activeBoxState(3, "new-daemon")
	s.state(t, third)
	waitBox(t, binary)
	installation := waitBox(t, install.calls)
	call.release <- nil
	tick <- time.Time{}
	pressure.expect(t, third)
	installation.release <- nil
	waitBox(t, s.done)
	if s.result != nil {
		t.Errorf("Run = %v", s.result)
	}
	if want := daemon.UserAgent + ": " + daemon.DiagPressure + ": pressure test failure\n"; s.diagnostics.String() != want {
		t.Errorf("diagnostic = %q, want %q", &s.diagnostics, want)
	}
}

// R-IN9S-T12T
func TestRunCancelsAndDrainsPressurePass(t *testing.T) {
	for _, update := range []bool{false, true} {
		name := "parent cancellation"
		if update {
			name = "self-update"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { testRunCancelsAndDrainsPressurePass(t, update) })
		})
	}
}

func testRunCancelsAndDrainsPressurePass(t *testing.T, update bool) {
	s := newBoxScenario(t)
	s.cfg.Box = nil
	pressure := drivePressure(s)
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	var passes atomic.Int32
	s.cfg.Machine = machineProbe{
		Machine: s.cfg.Machine,
		install: func(context.Context, io.Reader, string) error { return nil },
		relieve: func(ctx context.Context, _ protocol.DesiredState) error {
			if passes.Add(1) != 1 {
				t.Error("pressure pass started after cancellation")
				return nil
			}
			close(started)
			<-ctx.Done()
			close(canceled)
			<-release
			return errors.New("error returned after cancellation")
		},
	}
	s.onBinary = func() *http.Response { return boxHTTPReply(http.StatusOK, "new daemon") }
	s.start(t)
	s.prime(t)
	waitBox(t, started)
	tick := waitBox(t, pressure.timers)
	var wantErr error
	if update {
		s.state(t, activeBoxState(2, "new-daemon"))
	} else {
		s.cancel()
		wantErr = context.Canceled
	}
	waitBox(t, canceled)
	tick <- time.Time{}
	synctest.Wait()
	select {
	case <-s.done:
		t.Fatal("Run returned while pressure pass was still in progress")
	default:
	}
	sendBox(t, release, struct{}{})
	waitBox(t, s.done)
	if !errors.Is(s.result, wantErr) || passes.Load() != 1 || len(pressure.timers) != 0 ||
		s.diagnostics.Len() != 0 {
		t.Errorf("Run = %v, %d passes, %d extra timers, diagnostics %q",
			s.result, passes.Load(), len(pressure.timers), &s.diagnostics)
	}
}
