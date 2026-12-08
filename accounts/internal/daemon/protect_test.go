package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/boxmcp"
	"github.com/ikigenba/ikigenba/accounts/internal/cloud"
	"github.com/ikigenba/ikigenba/accounts/internal/daemon"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	protectName = "ledger"
	metaKey     = `"` + protocol.ProtectKey + `"`
	response    = `{"jsonrpc":"2.0","id":7,"result":%s}`
	content0    = `[{"type":"text","text":"before"}]`
	content1    = `[{"type":"text","text":"<&>"}]`
	content2    = `[{"type":"text","text":"after"}]`
	noContent   = `[]`
)

func protectState(version int64) protocol.DesiredState {
	state := activeBoxState(version, "")
	state.Accounts[0].GID = 20000
	state.Accounts[0].ProtectedUID = 20001
	return state
}

func instruction() protocol.Protect {
	account := protectState(1).Accounts[0]
	return protocol.Protect{
		Account: account.Slug, GID: account.GID, UID: account.ProtectedUID, Name: protectName,
		Answers: protocol.ProtectAnswers{
			Done:       json.RawMessage(`{"content":` + content1 + `}`),
			NoFile:     json.RawMessage(`{"content":` + content2 + `,"isError":true}`),
			NotRegular: json.RawMessage(`{"content":` + content0 + `,"isError":true}`),
			HardLinked: json.RawMessage(`{"content":` + content1 + `,"isError":true}`),
			Failed:     json.RawMessage(`{"content":` + noContent + `,"isError":true}`),
		},
	}
}

func jsonProtect(t *testing.T, p protocol.Protect) string {
	t.Helper()
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(p); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func protectBody(raw string) string {
	return fmt.Sprintf(response, `{"content":`+content0+`,"isError":true,"_meta":{`+metaKey+`:`+raw+`}}`)
}

func protectReply(t *testing.T, s *boxScenario, body string, status int) {
	t.Helper()
	s.onBox = func(*http.Request) (*http.Response, error) { return boxHTTPReply(status, body), nil }
}

func primeProtect(t *testing.T, s *boxScenario) {
	t.Helper()
	s.start(t)
	waitBox(t, s.polls)
	s.state(t, protectState(1))
	waitBox(t, s.polls)
}

func sendProtect(t *testing.T, s *boxScenario) (net.Conn, chan time.Time) {
	t.Helper()
	client, timer := s.dial(t, nil)
	socketLine(t, client, boxRequest(protocol.MethodToolsCall, "7")+"\n")
	return client, timer
}

// R-G74W-LP2P
func TestProtectRelaysMalformedInstructionsUnchanged(t *testing.T) {
	p := instruction()
	raw := jsonProtect(t, p)
	body := protectBody(raw)
	cases := []struct {
		name, body string
	}{
		{"null instruction", protectBody("null")},
		{"string instruction", protectBody(`"instruction"`)},
		{"duplicate outer member", strings.Replace(body, `"id":7`, `"id":7,"\u0069d":7`, 1)},
		{"duplicate result member", strings.Replace(body, `"isError":true`, `"isError":true,"isError":true`, 1)},
		{"duplicate metadata member", strings.Replace(body, metaKey+":", metaKey+":null,"+metaKey+":", 1)},
		{"duplicate metadata key with escape", strings.Replace(body, metaKey+":", `"ikigenba.accounts/prot\u0065ct":null,`+metaKey+":", 1)},
		{"instruction outside metadata", fmt.Sprintf(response, `{"content":[], "isError":true,"_meta":{},`+metaKey+`:`+raw+`}`)},
		{"missing content", strings.Replace(body, `"content":`+content0+",", "", 1)},
		{"missing isError", strings.Replace(body, `"isError":true,`, "", 1)},
		{"wrong case", strings.Replace(body, `"_meta"`, `"_META"`, 1)},
		{"escaped required name", strings.Replace(body, `"_meta"`, `"_met\u0061"`, 1)},
		{"rpc error", `{"jsonrpc":"2.0","id":7,"error":{"code":-32000,"message":"bad request","data":` + body + `}}`},
	}
	for _, name := range []string{"..", "a/b", strings.Repeat("x", 256)} {
		bad := p
		bad.Name = name
		cases = append(cases, struct{ name, body string }{"invalid name", protectBody(jsonProtect(t, bad))})
	}
	for _, bad := range []protocol.Protect{
		{Account: p.Account, GID: 0, UID: p.UID, Name: p.Name, Answers: p.Answers},
		{Account: p.Account, GID: p.GID, UID: 0, Name: p.Name, Answers: p.Answers},
	} {
		cases = append(cases, struct{ name, body string }{"nonpositive id", protectBody(jsonProtect(t, bad))})
	}
	for _, answer := range []string{`null`, `"absent"`, `{"isError":true}`, `{"Content":[]}`} {
		bad := p
		bad.Answers.Failed = json.RawMessage(answer)
		cases = append(cases, struct{ name, body string }{"invalid answer", protectBody(jsonProtect(t, bad))})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBoxScenario(t)
			s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, protect: func(context.Context, protocol.Account, string) string {
				t.Error("Protect ran for a malformed instruction")
				return protocol.ProtectDone
			}}
			protectReply(t, s, tc.body, http.StatusOK)
			primeProtect(t, s)
			client, _ := sendProtect(t, s)
			expectBoxAnswer(t, client, boxmcp.Answer{Message: json.RawMessage(tc.body)})
		})
	}
	for status, refusal := range map[int]string{http.StatusForbidden: daemon.NotActiveUser, http.StatusServiceUnavailable: daemon.CannotReach} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			s := newBoxScenario(t)
			s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, protect: func(context.Context, protocol.Account, string) string {
				t.Error("Protect ran for an error status")
				return protocol.ProtectDone
			}}
			protectReply(t, s, body, status)
			primeProtect(t, s)
			client, _ := sendProtect(t, s)
			expectBoxAnswer(t, client, boxmcp.Answer{Refusal: refusal})
		})
	}
}

// R-G9KP-D8K3 R-G8CS-ZGTE R-G4P3-U5LB R-G5X0-7XC0
func TestProtectSwapsEveryOutcomeAndPreservesMembers(t *testing.T) {
	p := instruction()
	raw := jsonProtect(t, p)
	withMeta := fmt.Sprintf(response, `{ "x": [0, {"n": 2}], "content" : `+content0+
		`, "isError": true, "_meta" : { "z.example/b": [2, 1], `+metaKey+":"+raw+
		`, "a.example/c": "\u003c&>" },"w":1}`)
	for _, tc := range []struct {
		code, body, content, errMember, meta string
	}{
		{protocol.ProtectDone, withMeta, content1, "", `,"_meta":{"z.example/b":[2, 1],"a.example/c":"\u003c&>"}`},
		{protocol.ProtectNoFile, withMeta, content2, `,"isError":true`, `,"_meta":{"z.example/b":[2, 1],"a.example/c":"\u003c&>"}`},
		{protocol.ProtectNotRegular, withMeta, content0, `,"isError":true`, `,"_meta":{"z.example/b":[2, 1],"a.example/c":"\u003c&>"}`},
		{protocol.ProtectHardLinked, withMeta, content1, `,"isError":true`, `,"_meta":{"z.example/b":[2, 1],"a.example/c":"\u003c&>"}`},
		{protocol.ProtectFailed, withMeta, noContent, `,"isError":true`, `,"_meta":{"z.example/b":[2, 1],"a.example/c":"\u003c&>"}`},
		{"unknown", protectBody(raw), noContent, `,"isError":true`, ""},
	} {
		t.Run(tc.code, func(t *testing.T) {
			s := newBoxScenario(t)
			var calls atomic.Int64
			s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, protect: func(_ context.Context, a protocol.Account, name string) string {
				calls.Add(1)
				if want := protectState(1).Accounts[0]; a != want || name != protectName {
					t.Errorf("Protect(%+v, %q), want (%+v, %q)", a, name, want, protectName)
				}
				return tc.code
			}}
			protectReply(t, s, tc.body+"\n", http.StatusOK)
			primeProtect(t, s)
			client, _ := sendProtect(t, s)
			result := `{"content":` + tc.content + tc.errMember + "}"
			if tc.body == withMeta {
				result = `{"x":[0, {"n": 2}],"content":` + tc.content + tc.errMember + tc.meta + `,"w":1}`
			}
			expectBoxAnswer(t, client, boxmcp.Answer{Message: json.RawMessage(fmt.Sprintf(response, result))})
			if got := calls.Load(); got != 1 {
				t.Errorf("Protect called %d times", got)
			}
			s.cancel()
			waitBox(t, s.done)
			if s.diagnostics.Len() != 0 {
				t.Errorf("Protect wrote a diagnostic: %q", &s.diagnostics)
			}
		})
	}
}

// R-G8CS-ZGTE
func TestProtectChecksLatestFetchedAccountAndUser(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*protocol.Protect, *protocol.DesiredState)
	}{
		{"account mismatch", func(p *protocol.Protect, _ *protocol.DesiredState) { p.Account = "another" }},
		{"gid mismatch", func(p *protocol.Protect, _ *protocol.DesiredState) { p.GID++ }},
		{"protected uid mismatch", func(p *protocol.Protect, _ *protocol.DesiredState) { p.UID++ }},
		{"new gid", func(_ *protocol.Protect, st *protocol.DesiredState) { st.Accounts[0].GID++ }},
		{"removed account", func(_ *protocol.Protect, st *protocol.DesiredState) { st.Accounts[0].State = protocol.AccountRemoved }},
		{"locked user", func(_ *protocol.Protect, st *protocol.DesiredState) { st.Users[0].State = protocol.UserLocked }},
		{"user moved", func(_ *protocol.Protect, st *protocol.DesiredState) {
			st.Accounts = append(st.Accounts, protocol.Account{Slug: "other", GID: 21000, State: protocol.AccountActive})
			st.Users[0].Account = "other"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBoxScenario(t)
			s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, protect: func(context.Context, protocol.Account, string) string {
				t.Error("Protect ran after the instruction failed its state check")
				return protocol.ProtectDone
			}}
			p, st := instruction(), protectState(2)
			tc.edit(&p, &st)
			body := protectBody(jsonProtect(t, p))
			forwarded := make(chan struct{})
			release := make(chan struct{})
			s.onBox = func(req *http.Request) (*http.Response, error) {
				close(forwarded)
				select {
				case <-release:
					return boxHTTPReply(http.StatusOK, body), nil
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
			}
			primeProtect(t, s)
			client, _ := sendProtect(t, s)
			waitBox(t, forwarded)
			s.state(t, st)
			waitBox(t, s.polls)
			close(release)
			expectBoxAnswer(t, client, boxmcp.Answer{Message: json.RawMessage(fmt.Sprintf(response, string(p.Answers.Failed)))})
		})
	}
}

// R-G8CS-ZGTE R-G4P3-U5LB
func TestProtectUsesConnectionContext(t *testing.T) {
	for _, end := range []string{"timeout", "cancel"} {
		t.Run(end, func(t *testing.T) {
			s := newBoxScenario(t)
			started := make(chan context.Context, 1)
			finished := make(chan error, 1)
			s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, protect: func(ctx context.Context, _ protocol.Account, _ string) string {
				started <- ctx
				<-ctx.Done()
				finished <- ctx.Err()
				return protocol.ProtectDone
			}}
			protectReply(t, s, protectBody(jsonProtect(t, instruction())), http.StatusOK)
			primeProtect(t, s)
			client, timer := sendProtect(t, s)
			ctx := waitBox(t, started)
			if ctx.Err() != nil {
				t.Fatalf("Protect started after its context ended: %v", ctx.Err())
			}
			if end == "timeout" {
				timer <- s.cfg.Now()
			} else {
				s.cancel()
			}
			if err := waitBox(t, finished); err == nil {
				t.Error("Protect's context did not end")
			}
			expectBoxAnswer(t, client, boxmcp.Answer{Refusal: daemon.CannotReach})
			s.cancel()
			waitBox(t, s.done)
			if got := s.diagnostics.String(); !strings.HasPrefix(got, "accountsd: "+daemon.DiagForward+": ") || strings.Count(got, "\n") != 1 {
				t.Errorf("timed-out protect diagnostic = %q", got)
			}
		})
	}
}

// R-G4P3-U5LB R-G8CS-ZGTE R-3TS1-K9GI
func TestProtectTimeoutAnswersBeforeMachineReturns(t *testing.T) {
	s := newBoxScenario(t)
	started := make(chan context.Context, 1)
	finished := make(chan struct{}, 1)
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, protect: func(ctx context.Context, _ protocol.Account, _ string) string {
		started <- ctx
		<-release // A filesystem call may still be waiting after cancellation.
		finished <- struct{}{}
		return protocol.ProtectDone
	}}
	protectReply(t, s, protectBody(jsonProtect(t, instruction())), http.StatusOK)
	primeProtect(t, s)
	client, timer := sendProtect(t, s)
	ctx := waitBox(t, started)
	timer <- s.cfg.Now()
	expectBoxAnswer(t, client, boxmcp.Answer{Refusal: daemon.CannotReach})
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Errorf("timed-out Protect context error = %v", ctx.Err())
	}

	finish()
	waitBox(t, finished)
	s.cancel()
	waitBox(t, s.done)
	if got := strings.Count(s.diagnostics.String(), "accountsd: "+daemon.DiagForward+": "); got != 1 {
		t.Errorf("timed-out Protect call wrote %d diagnostics, want one", got)
	}
}

// R-PBMD-CSZO
func TestBoxKeepsSlotsUntilTimedOutProtectCallsReturn(t *testing.T) {
	synctest.Test(t, testBoxKeepsSlotsUntilTimedOutProtectCallsReturn)
}

func testBoxKeepsSlotsUntilTimedOutProtectCallsReturn(t *testing.T) {
	s := newBoxScenario(t)
	started := make(chan chan struct{}, daemon.MaxBoxConns)
	abort := make(chan struct{})
	defer close(abort)
	s.cfg.Machine = machineProbe{Machine: s.cfg.Machine, protect: func(context.Context, protocol.Account, string) string {
		release := make(chan struct{})
		started <- release
		select {
		case <-release:
		case <-abort:
		}
		return protocol.ProtectDone
	}}
	body := protectBody(jsonProtect(t, instruction()))
	const ordinary = `{"jsonrpc":"2.0","id":7,"result":{"content":[]}}`
	var requests atomic.Int64
	s.onBox = func(*http.Request) (*http.Response, error) {
		if requests.Add(1) <= daemon.MaxBoxConns {
			return boxHTTPReply(http.StatusOK, body), nil
		}
		return boxHTTPReply(http.StatusOK, ordinary), nil
	}
	primeProtect(t, s)

	releases := make([]chan struct{}, daemon.MaxBoxConns)
	for i := range releases {
		client, timer := sendProtect(t, s)
		releases[i] = waitBox(t, started)
		timer <- s.cfg.Now()
		expectBoxAnswer(t, client, boxmcp.Answer{Refusal: daemon.CannotReach})
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
	}
	synctest.Wait()
	extra, _ := s.dial(t, nil)
	expectBoxAnswer(t, extra, boxmcp.Answer{Refusal: daemon.CannotReach})
	if requests.Load() != daemon.MaxBoxConns || s.peers.Load() != daemon.MaxBoxConns {
		t.Fatalf("at capacity: requests = %d, uid lookups = %d, want each %d", requests.Load(), s.peers.Load(), daemon.MaxBoxConns)
	}

	close(releases[0])
	synctest.Wait() // Let the completed call's connection release its slot.
	next, _ := sendProtect(t, s)
	expectBoxAnswer(t, next, boxmcp.Answer{Message: json.RawMessage(ordinary)})
	if requests.Load() != daemon.MaxBoxConns+1 || s.peers.Load() != daemon.MaxBoxConns+1 {
		t.Fatalf("after one call returned: requests = %d, uid lookups = %d, want each %d", requests.Load(), s.peers.Load(), daemon.MaxBoxConns+1)
	}
}

// R-GASL-R0AS
func TestProtectAndOtherDaemonWorkDoNotBlockEachOther(t *testing.T) {
	s := newBoxScenario(t)
	// Advance the signing clock on each read so none of the requests need
	// to sleep at the shared signing gate.
	s.cfg.Now = func() time.Time { return time.Unix(0, s.now.Add(int64(time.Second))) }
	s.cfg.Sleep = func(_ context.Context, d time.Duration) { t.Errorf("unexpected daemon Sleep(%v)", d) }

	stream, backup, pressure := newPassDriver(daemon.StreamTick), newPassDriver(daemon.BackupTick), newPassDriver(daemon.PressureTick)
	boxAfter := s.cfg.After
	s.cfg.After = func(interval time.Duration) <-chan time.Time {
		switch interval {
		case daemon.StreamTick:
			return stream.timer()
		case daemon.BackupTick:
			return backup.timer()
		case daemon.PressureTick:
			return pressure.timer()
		default:
			return boxAfter(interval)
		}
	}

	phases, advance := make(chan string), make(chan struct{})
	hold := func(ctx context.Context, phase string) error {
		select {
		case phases <- phase:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-advance:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	protectStarted, releaseProtect := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	memory := s.cfg.Machine
	s.cfg.Machine = machineProbe{
		Machine: memory,
		apply: func(ctx context.Context, state protocol.DesiredState) error {
			if state.Version == 2 {
				if err := hold(ctx, "apply"); err != nil {
					return err
				}
			}
			return memory.Apply(ctx, state)
		},
		inspect: func(ctx context.Context, state protocol.DesiredState) (protocol.Report, error) {
			if state.Version == 2 {
				if err := hold(ctx, "inspect"); err != nil {
					return protocol.Report{}, err
				}
			}
			return memory.Inspect(ctx, state)
		},
		stream:  stream.fake(t),
		backup:  backup.fake(t),
		relieve: pressure.fake(t),
		install: func(ctx context.Context, body io.Reader, digest string) error {
			data, err := io.ReadAll(body)
			if err != nil || string(data) != "new fixture binary" || digest != "new-digest" {
				t.Errorf("InstallDaemon received %q and %q, error %v", data, digest, err)
			}
			return hold(ctx, "install")
		},
		protect: func(ctx context.Context, _ protocol.Account, _ string) string {
			if calls.Add(1) == 1 {
				close(protectStarted)
				select {
				case <-releaseProtect:
				case <-ctx.Done():
				}
			}
			return protocol.ProtectDone
		},
	}

	var metadata, reports atomic.Int64
	s.cfg.Metadata = metadataFunc(func(ctx context.Context) (cloud.InstanceFacts, error) {
		if metadata.Add(1) == 2 {
			return cloud.InstanceFacts{}, hold(ctx, "metadata")
		}
		return cloud.InstanceFacts{}, nil
	})
	transport := s.cfg.HTTP.Transport
	s.cfg.HTTP.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == protocol.ReportPath && reports.Add(1) == 2 {
			if err := hold(req.Context(), "report"); err != nil {
				return nil, err
			}
		}
		return transport.RoundTrip(req)
	})
	downloaded := make(chan struct{})
	s.onBinary = func() *http.Response {
		close(downloaded)
		return boxHTTPReply(http.StatusOK, "new fixture binary")
	}
	p := instruction()
	body := protectBody(jsonProtect(t, p))
	const ordinary = `{"jsonrpc":"2.0","id":8,"result":{}}`
	var requests atomic.Int64
	s.onBox = func(*http.Request) (*http.Response, error) {
		if requests.Add(1) == 2 {
			return boxHTTPReply(http.StatusOK, ordinary), nil
		}
		return boxHTTPReply(http.StatusOK, body), nil
	}

	primeProtect(t, s)
	passDrivers := []*passDriver{stream, backup, pressure}
	firstPasses := make([]passCall, len(passDrivers))
	timers := make([]chan time.Time, len(passDrivers))
	for i, driver := range passDrivers {
		firstPasses[i], timers[i] = driver.expect(t, protectState(1))
	}
	client, _ := sendProtect(t, s)
	waitBox(t, protectStarted)
	other, _ := s.dial(t, nil)
	socketLine(t, other, boxRequest(protocol.MethodToolsList, "8")+"\n")
	expectBoxAnswer(t, other, boxmcp.Answer{Message: json.RawMessage(ordinary)})

	want := boxmcp.Answer{Message: json.RawMessage(fmt.Sprintf(response, string(p.Answers.Done)))}
	expectPhase := func(phase string) {
		t.Helper()
		if got := waitBox(t, phases); got != phase {
			t.Fatalf("reached %q, want %q", got, phase)
		}
		another, _ := sendProtect(t, s)
		expectBoxAnswer(t, another, want)
		sendBox(t, advance, struct{}{})
	}
	s.state(t, protectState(2))
	for _, phase := range []string{"apply", "inspect", "metadata", "report"} {
		expectPhase(phase)
	}
	waitBox(t, s.polls)
	for i, driver := range passDrivers {
		firstPasses[i].release <- nil
		timers[i] <- s.cfg.Now()
		driver.expect(t, protectState(2))
	}
	// The second set of passes is still in progress. The next fetch, download
	// and install can arrive, and another Protect can finish during the install.
	updated := protectState(3)
	updated.Daemon = "new-digest"
	s.state(t, updated)
	waitBox(t, downloaded)
	expectPhase("install")
	close(releaseProtect)
	expectBoxAnswer(t, client, want)
	waitBox(t, s.done)
	if s.result != nil {
		t.Errorf("Run after successful install = %v", s.result)
	}
}
