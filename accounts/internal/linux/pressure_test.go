package linux_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

func TestPressureConstants(t *testing.T) {
	// R-I9UW-LJX6
	const (
		pressure32 float32 = linux.StuckPressure
		pressure64 float64 = linux.StuckPressure
		tasks16    uint16  = linux.PersonTasksMax
		tasks      int     = linux.PersonTasksMax
	)
	first, firstDuration := any(linux.StuckAfter).(time.Duration)
	next, nextDuration := any(linux.KillHoldOff).(time.Duration)
	_, pressureFloat := any(linux.StuckPressure).(float64)
	_, tasksInt := any(linux.PersonTasksMax).(int)
	if pressure32 != 50 || pressure64 != 50 || tasks16 != 256 || tasks != 256 ||
		!pressureFloat || !tasksInt || !firstDuration || !nextDuration ||
		first != 30*time.Second || next != 30*time.Second {
		t.Fatalf("pressure limits = %v, %v, %v, %v", pressure64, tasks, first, next)
	}
	const killed, failed string = linux.DiagKill, linux.DiagKillFailed
	for _, diagnostic := range []string{killed, failed} {
		if diagnostic == "" || strings.ContainsAny(diagnostic, "\r\n") ||
			slices.Contains([]string{linux.DiagZram, linux.DiagClaudeCode, linux.DiagNode, linux.DiagBrowser}, diagnostic) {
			t.Fatalf("invalid pressure diagnostic %q", diagnostic)
		}
	}
	if killed == failed {
		t.Fatalf("identical kill diagnostics %q", killed)
	}
}

type pressureFixture struct {
	*hardeningFixture
	state      protocol.DesiredState
	user       protocol.User
	now        time.Time
	clockReads int
	diagnostic bytes.Buffer
	executed   []string
	answer     func(linux.Command) (linux.Result, error)
}

func newPressureFixture(t *testing.T) *pressureFixture {
	t.Helper()
	user := protocol.User{Name: "alice-a", Account: "co-op", State: protocol.UserActive, UID: 21001}
	f := &pressureFixture{
		hardeningFixture: &hardeningFixture{t: t, root: t.TempDir()},
		now:              time.Date(2026, 12, 1, 12, 0, 0, 750_000_000, time.FixedZone("fixture", -18000)),
		user:             user,
		state: protocol.DesiredState{
			Accounts: []protocol.Account{{Slug: user.Account, State: protocol.AccountActive, GID: 21000}},
			Users:    []protocol.User{user},
		},
	}
	f.env = linux.Env{Root: f.root, Stderr: &f.diagnostic, Now: func() time.Time {
		f.clockReads++
		return f.now
	}, Execute: func(_ context.Context, c linux.Command) (linux.Result, error) {
		f.executed = append(f.executed, strings.Join(append([]string{c.Name}, c.Args...), " "))
		if f.answer != nil {
			return f.answer(c)
		}
		return linux.Result{}, nil
	}}
	f.host = linux.New(f.env)
	return f
}

func personCgroup(u protocol.User) string {
	return "/sys/fs/cgroup/" + linux.PoolSlice + "/" + linux.AccountSlice(u.Account) + "/" + linux.PersonSlice(u.Account, u.Name)
}

func (f *pressureFixture) psi(value string) {
	f.t.Helper()
	f.put(personCgroup(f.user)+"/memory.pressure", value, 0o600)
}

const highPSI = "some avg10=100 avg60=100\nfull avg10=50 avg60=6.5 total=1000\n"

func (f *pressureFixture) relieve() {
	f.t.Helper()
	f.executed = nil
	if err := f.host.Relieve(f.t.Context(), f.state); err != nil {
		f.t.Fatal(err)
	}
}

func (f *pressureFixture) expectCommands(want ...string) {
	f.t.Helper()
	if !slices.Equal(f.executed, want) {
		f.t.Fatalf("Relieve executed %v, want %v", f.executed, want)
	}
}

func (f *pressureFixture) inspect() protocol.Report {
	f.t.Helper()
	report, err := f.host.Inspect(f.t.Context(), f.state)
	if err != nil {
		f.t.Fatal(err)
	}
	return report
}

func (f *pressureFixture) reportUser() protocol.SliceUser {
	f.t.Helper()
	report := f.inspect()
	if len(report.Slices) != 1 || len(report.Slices[0].Users) != 1 {
		f.t.Fatalf("expected one user, report slices = %+v", report.Slices)
	}
	return report.Slices[0].Users[0]
}

func TestPressureReadings(t *testing.T) {
	// R-IB2S-ZBNV
	for _, reset := range []string{"low", "malformed", "missing", "past capture"} {
		t.Run(reset, func(t *testing.T) {
			f := newPressureFixture(t)
			f.state.Users[0].State = protocol.UserLocked
			f.state.Users = append(f.state.Users,
				protocol.User{Name: "deleted", Account: f.user.Account, State: protocol.UserDeleted},
				protocol.User{Name: "unready", Account: f.user.Account},
			)
			base := f.now
			for seconds := -5; seconds <= 45; seconds += 5 {
				f.now = base.Add(time.Duration(seconds) * time.Second)
				f.psi(highPSI)
				if seconds == -5 || seconds == 10 {
					switch reset {
					case "low":
						f.psi("some avg10=99\nfull avg10=40\n")
					case "malformed":
						f.psi("full avg10=NaN\n")
					case "missing":
						if err := os.Remove(f.path(personCgroup(f.user) + "/memory.pressure")); err != nil {
							t.Fatal(err)
						}
					case "past capture":
						f.psi(strings.Repeat("\n", linux.MaxCapture) + highPSI)
					}
				}
				f.clockReads = 0
				f.relieve()
				f.expectCommands()
				if f.clockReads != 1 {
					t.Fatalf("Relieve took %d readings at %ds, want 1", f.clockReads, seconds)
				}
				if got := f.reportUser().Stuck; got != (seconds == 45) {
					t.Errorf("Stuck at %ds = %v, want %v", seconds, got, seconds == 45)
				}
			}
		})
	}
	t.Run("boundary", func(t *testing.T) {
		f := newPressureFixture(t)
		f.psi("full avg10=0\n")
		f.relieve()
		f.psi(highPSI)
		for seconds := 0; seconds <= 30; seconds += 5 {
			f.now = f.now.Add(5 * time.Second)
			f.relieve()
			if got := f.reportUser().Stuck; got != (seconds == 30) {
				t.Errorf("Stuck at %ds since first high = %v", seconds, got)
			}
		}
	})
}

func TestPressureForgetsUnnamedAndDeletedUsers(t *testing.T) {
	// R-IB2S-ZBNV
	for _, deleted := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleted=%v", deleted), func(t *testing.T) {
			f := newPressureFixture(t)
			f.psi(highPSI)
			f.put(personCgroup(f.user)+"/cgroup.procs", "11\n", 0o600)
			f.put("/proc/11/status", "VmRSS: 80 kB\n", 0o600)
			f.relieve()
			f.now = f.now.Add(linux.StuckAfter)
			f.relieve()
			f.expectCommands("kill -s KILL 11")
			if deleted {
				f.state.Users[0].State = protocol.UserDeleted
			} else {
				f.state.Users = nil
			}
			f.relieve()
			f.expectCommands()
			f.state.Users = []protocol.User{f.user}
			f.now = f.now.Add(time.Second)
			f.relieve()
			f.expectCommands()
			if user := f.reportUser(); user.Stuck || user.Kill != (protocol.Kill{}) {
				t.Fatalf("returning user kept pressure history: %+v", user)
			}
		})
	}
}

func TestPressureReadingsHaveBoundedHeap(t *testing.T) {
	// R-IB2S-ZBNV
	f := newPressureFixture(t)
	f.psi(highPSI)
	f.put(personCgroup(f.user)+"/cgroup.procs", "", 0o600)
	f.env.Stderr = io.Discard
	f.env.Execute = func(context.Context, linux.Command) (linux.Result, error) {
		t.Error("Relieve executed a command with an empty cgroup.procs")
		return linux.Result{}, nil
	}
	f.host = linux.New(f.env)
	f.relieve()
	f.now = f.now.Add(linux.StuckAfter)
	var before, after runtime.MemStats
	for i := 1; i <= 100_000; i++ {
		f.relieve()
		if i == 100 {
			runtime.GC()
			runtime.ReadMemStats(&before)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	if after.HeapInuse >= before.HeapInuse+(1<<20) {
		t.Fatalf("Relieve retained %d more heap bytes after 100,000 readings", after.HeapInuse-before.HeapInuse)
	}
	runtime.KeepAlive(f)
}

func TestPressureKillAndHoldOff(t *testing.T) {
	// R-ICAP-D3EK
	f := newPressureFixture(t)
	f.psi(highPSI)
	path := personCgroup(f.user)
	f.put(path+"/cgroup.procs", "10\n14\n", 0o600)
	f.put(path+"/session.scope/work/deeper/cgroup.procs", "12\n11\n13\n", 0o600)
	f.put("/proc/10/status", "Name:\tfallback\nVmRSS:\t100 kB\n", 0o600)
	f.put("/proc/11/status", "Name:\t leader\rchild \t\nVmSwap: 80 kB\nVmRSS: 50 kB\n", 0o600)
	f.put("/proc/12/status", "Name:\t tied\nVmSwap: 130 kB\n", 0o600)
	f.put("/proc/13/status", "Name:\t no resident or swap\n", 0o600)
	f.relieve()
	f.expectCommands()
	f.now = f.now.Add(linux.StuckAfter)
	f.relieve()
	f.expectCommands("kill -s KILL 11")
	first := f.now
	want := protocol.Kill{At: first.UTC().Truncate(time.Second), Command: "leader\rchild", Bytes: 130 * 1024}
	if got := f.reportUser().Kill; got != want {
		t.Fatalf("first reported kill = %+v, want %+v", got, want)
	}
	line := fmt.Sprintf("accountsd: %s: %s 11 %d leader child\n", linux.DiagKill, f.user.Name, want.Bytes)
	if f.diagnostic.String() != line {
		t.Fatalf("diagnostic = %q, want %q", f.diagnostic.String(), line)
	}
	f.diagnostic.Reset()
	f.put(path+"/session.scope/work/deeper/cgroup.procs", "13\n", 0o600)
	for _, elapsed := range []time.Duration{5 * time.Second, linux.KillHoldOff - time.Nanosecond} {
		f.now = first.Add(elapsed)
		f.relieve()
		f.expectCommands()
		if f.diagnostic.Len() != 0 {
			t.Fatalf("diagnostic during hold-off: %q", f.diagnostic.String())
		}
	}
	f.now = first.Add(linux.KillHoldOff)
	f.relieve()
	f.expectCommands("kill -s KILL 10")
	want = protocol.Kill{At: f.now.UTC().Truncate(time.Second), Command: "fallback", Bytes: 100 * 1024}
	if got := f.reportUser().Kill; got != want {
		t.Fatalf("second reported kill = %+v, want %+v", got, want)
	}
}

func TestPressureFailedKillDoesNotStartHoldOff(t *testing.T) {
	// R-ICAP-D3EK R-IEQI-4MVY
	f := newPressureFixture(t)
	f.psi(highPSI)
	f.put(personCgroup(f.user)+"/cgroup.procs", "11\n", 0o600)
	f.put("/proc/11/status", "Name:job\nVmSwap: 5 kB\n", 0o600)
	f.relieve()
	for i, failure := range []linux.CommandError{
		{Label: "kill", Err: errors.New("cannot\r\nexecute")},
		{Label: "kill", Result: linux.Result{ExitCode: 12}},
	} {
		if i == 0 {
			f.now = f.now.Add(linux.StuckAfter)
		} else {
			f.now = f.now.Add(5 * time.Second)
		}
		f.answer = func(linux.Command) (linux.Result, error) { return failure.Result, failure.Err }
		f.diagnostic.Reset()
		f.relieve()
		f.expectCommands("kill -s KILL 11")
		want := "accountsd: " + linux.DiagKillFailed + ": " + strings.NewReplacer("\r", " ", "\n", " ").Replace(failure.Error()) + "\n"
		if f.diagnostic.String() != want {
			t.Fatalf("failed-kill diagnostic = %q, want %q", f.diagnostic.String(), want)
		}
		if got := f.reportUser().Kill; got != (protocol.Kill{}) {
			t.Fatalf("recorded unsuccessful kill: %+v", got)
		}
	}
	f.answer = nil
	f.now = f.now.Add(5 * time.Second)
	f.relieve()
	f.expectCommands("kill -s KILL 11")
	if got := f.reportUser().Kill; got.Bytes != 5*1024 {
		t.Fatalf("successful retry recorded %+v", got)
	}
}

func TestPressureTraversalAndPIDBounds(t *testing.T) {
	// R-IDIL-QV59
	for _, limit := range []string{"pids", "directories"} {
		t.Run(limit, func(t *testing.T) {
			f := newPressureFixture(t)
			path := personCgroup(f.user)
			f.psi(highPSI)
			switch limit {
			case "pids":
				var listed strings.Builder
				for pid := 1; pid <= 300; pid++ {
					_, _ = fmt.Fprintln(&listed, pid)
				}
				f.put(path+"/cgroup.procs", listed.String(), 0o600)
			case "directories":
				deep := path + strings.Repeat("/d", linux.PersonTasksMax-1)
				f.put(deep+"/cgroup.procs", "256\n", 0o600)
				f.put(deep+"/d/cgroup.procs", "300\n", 0o600)
			}
			f.put("/proc/256/status", "VmRSS: 10 kB\n", 0o600)
			f.put("/proc/300/status", "VmRSS: 20 kB\n", 0o600)
			f.put("/proc/999/status", "VmRSS: 90 kB\n", 0o600)
			other := personCgroup(protocol.User{Name: "other", Account: f.user.Account})
			f.put(other+"/cgroup.procs", "999\n", 0o600)
			if err := os.Symlink(f.path(other), f.path(path+"/link")); err != nil {
				t.Fatal(err)
			}
			before := pressureFiles(t, f.root)
			f.relieve()
			f.expectCommands()
			f.now = f.now.Add(linux.StuckAfter)
			f.relieve()
			f.expectCommands("kill -s KILL 256")
			if !maps.Equal(pressureFiles(t, f.root), before) {
				t.Fatal("Relieve changed files under the fixture root")
			}
		})
	}
}

func pressureFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	tree := os.DirFS(root)
	if err := fs.WalkDir(tree, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		files[path] = entry.Type().String()
		if entry.Type().IsRegular() {
			data, err := fs.ReadFile(tree, path)
			if err != nil {
				return err
			}
			files[path] += string(data)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func TestPressureRejectsOutOfCaptureAndPartialPIDs(t *testing.T) {
	// R-ICAP-D3EK R-IDIL-QV59
	f := newPressureFixture(t)
	f.psi(highPSI)
	path := personCgroup(f.user)
	f.put(path+"/cgroup.procs", "98\n"+strings.Repeat("\n", linux.MaxCapture-5)+"1234\n5678\n", 0o600)
	f.put("/proc/98/status", "VmRSS: 1 kB\n", 0o600)
	for _, pid := range []int{12, 1234, 5678} {
		f.put("/proc/"+strconv.Itoa(pid)+"/status", "VmRSS: 20 kB\n", 0o600)
	}
	f.relieve()
	f.now = f.now.Add(linux.StuckAfter)
	f.relieve()
	f.expectCommands("kill -s KILL 98")
	f.put("/proc/98/status", strings.Repeat("\n", linux.MaxCapture)+"VmRSS: 20 kB\n", 0o600)
	f.now = f.now.Add(linux.KillHoldOff)
	f.relieve()
	f.expectCommands()
}

func TestPressureProcessFilesStayInsideUserSlice(t *testing.T) {
	// R-IDIL-QV59
	for _, link := range []string{"cgroup.procs", "person slice"} {
		t.Run(link, func(t *testing.T) {
			f := newPressureFixture(t)
			alice := personCgroup(f.user)
			bob := personCgroup(protocol.User{Name: "bob", Account: f.user.Account})
			f.put(bob+"/memory.pressure", highPSI, 0o600)
			f.put(bob+"/cgroup.procs", "999\n", 0o600)
			f.put("/proc/999/status", "Name: bob-only\nVmRSS: 900 kB\n", 0o600)
			if link == "cgroup.procs" {
				f.psi(highPSI)
				alice += "/cgroup.procs"
				bob += "/cgroup.procs"
			}
			if err := os.Symlink(f.path(bob), f.path(alice)); err != nil {
				t.Fatal(err)
			}
			f.relieve()
			f.now = f.now.Add(linux.StuckAfter)
			f.relieve()
			f.expectCommands()
		})
	}
}

func TestPressureUsesCompleteValuesAtCaptureBoundary(t *testing.T) {
	// R-IB2S-ZBNV R-ICAP-D3EK R-IFYE-IEMN
	f := newPressureFixture(t)
	const psi = "full avg10=60"
	f.psi(strings.Repeat("\n", linux.MaxCapture-len(psi)) + psi + ".25\n")
	f.relieve()
	f.now = f.now.Add(linux.StuckAfter)
	f.relieve()
	if user := f.reportUser(); user.FullAvg10 != 0 || user.Stuck {
		t.Fatalf("reported pressure from an incomplete number: %+v", user)
	}
	f.psi(strings.Repeat("\n", linux.MaxCapture-len(psi)) + psi)
	const pids = "7"
	f.put(personCgroup(f.user)+"/cgroup.procs", strings.Repeat("\n", linux.MaxCapture-len(pids))+pids, 0o600)
	const status = "VmRSS: 24 kB"
	f.put("/proc/7/status", strings.Repeat("\n", linux.MaxCapture-len(status))+status, 0o600)
	f.relieve()
	f.now = f.now.Add(linux.StuckAfter)
	f.relieve()
	f.expectCommands("kill -s KILL 7")
	if user := f.reportUser(); user.FullAvg10 != 60 || !user.Stuck || user.Kill.Bytes != 24*1024 {
		t.Fatalf("discarded a complete value at end of file: %+v", user)
	}
}

func TestInspectReportsPressureForActiveAndLockedUsers(t *testing.T) {
	// R-IFYE-IEMN
	f := newPressureFixture(t)
	locked := protocol.User{Name: "zulu", Account: f.user.Account, State: protocol.UserLocked}
	other := protocol.User{Name: "outside", Account: "retired", State: protocol.UserActive}
	f.state.Accounts = append(f.state.Accounts, protocol.Account{Slug: other.Account, State: protocol.AccountRemoved})
	f.state.Users = []protocol.User{locked, other, f.user, {Name: "deleted", Account: f.user.Account, State: protocol.UserDeleted}}
	path := personCgroup(f.user)
	f.put(path+"/memory.current", "48852\n", 0o600)
	f.put(path+"/memory.swap.current", "114\n", 0o600)
	f.put(path+"/memory.high", "81234\n", 0o600)
	f.put(path+"/memory.max", "max\n", 0o600)
	f.put(personCgroup(locked)+"/memory.pressure", "some avg10=10 avg60=20\nfull avg10=invalid avg60=2.5\n", 0o600)
	f.put(personCgroup(locked)+"/memory.high", strings.Repeat(" ", linux.MaxCapture)+"555\n", 0o600)
	f.put(personCgroup(locked)+"/memory.max", "123456\n", 0o600)
	f.psi(highPSI)
	f.put(path+"/cgroup.procs", "10\n", 0o600)
	f.put("/proc/10/status", "Name: job\nVmRSS: 80 kB\n", 0o600)
	want := []protocol.SliceUser{
		{Name: f.user.Name, MemoryBytes: 48852, SwapBytes: 114, MemoryHigh: 81234, FullAvg10: 50, FullAvg60: 6.5},
		{Name: locked.Name, MemoryMax: 123456, FullAvg60: 2.5},
	}
	expect := func() {
		t.Helper()
		got := f.inspect().Slices
		if len(got) != 1 || !slices.Equal(got[0].Users, want) {
			t.Fatalf("reported slices = %+v, want users %+v", got, want)
		}
	}
	expect()
	f.relieve()
	f.now = f.now.Add(linux.StuckAfter)
	f.relieve()
	f.expectCommands("kill -s KILL 10")
	f.psi("some avg10=90 avg60=90\nfull avg10=30 avg60=4.25\n")
	want[0].FullAvg10, want[0].FullAvg60 = 30, 4.25
	want[0].Stuck = true
	want[0].Kill = protocol.Kill{At: f.now.UTC().Truncate(time.Second), Command: "job", Bytes: 80 * 1024}
	expect()
	f.relieve()
	want[0].Stuck = false
	expect()
}

func TestPressureUsesMaximumLengthAccountSlug(t *testing.T) {
	// R-IB2S-ZBNV R-ICAP-D3EK R-IFYE-IEMN
	f := newPressureFixture(t)
	f.user.Account = strings.Repeat("a", valid.MaxNewSlug+1)
	f.state.Accounts[0].Slug = f.user.Account
	f.state.Users[0] = f.user
	f.psi(highPSI)
	f.put(personCgroup(f.user)+"/cgroup.procs", "10\n", 0o600)
	f.put("/proc/10/status", "Name: job\nVmRSS: 80 kB\n", 0o600)

	f.relieve()
	f.expectCommands()
	f.now = f.now.Add(linux.StuckAfter)
	f.relieve()
	f.expectCommands("kill -s KILL 10")
	want := protocol.Kill{At: f.now.UTC().Truncate(time.Second), Command: "job", Bytes: 80 * 1024}
	if got := f.reportUser(); got.FullAvg10 != 50 || got.FullAvg60 != 6.5 || !got.Stuck || got.Kill != want {
		t.Fatalf("maximum-length account slug user pressure = %+v, want sustained pressure and kill %+v", got, want)
	}
}

func TestPressureReturnsContextError(t *testing.T) {
	// R-IEQI-4MVY
	f := newPressureFixture(t)
	f.psi(highPSI)
	f.put(personCgroup(f.user)+"/cgroup.procs", "45\n", 0o600)
	f.put("/proc/45/status", "VmRSS: 10 kB\n", 0o600)
	f.relieve()
	f.now = f.now.Add(linux.StuckAfter)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.host.Relieve(cancelled, f.state); !errors.Is(err, context.Canceled) {
		t.Fatalf("Relieve with cancelled context = %v", err)
	}
	f.expectCommands()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.answer = func(linux.Command) (linux.Result, error) {
		cancel()
		return linux.Result{}, context.Canceled
	}
	if err := f.host.Relieve(ctx, f.state); !errors.Is(err, context.Canceled) {
		t.Fatalf("Relieve cancelled by Execute = %v", err)
	}
	f.expectCommands("kill -s KILL 45")
}

func TestPressureRunsIndependentlyOfOtherHostWork(t *testing.T) {
	// R-IEQI-4MVY
	for _, method := range []string{"Apply", "Inspect", "Stream", "Backup"} {
		t.Run(method, func(t *testing.T) {
			f := newPressureFixture(t)
			f.psi(highPSI)
			f.put(personCgroup(f.user)+"/cgroup.procs", "20\n", 0o600)
			f.put("/proc/20/status", "VmRSS: 50 kB\n", 0o600)
			if method == "Apply" {
				f.put("/etc/group", "shell:x:990:\n", 0o600)
				f.put("/etc/passwd", "", 0o600)
				f.put("/etc/shadow", "", 0o600)
			}
			now := f.now
			hostBlocked, release := make(chan struct{}), make(chan struct{})
			finished := make(chan struct{})
			defer func() {
				close(release)
				if err := waitPressureGate(t.Context(), finished); err != nil {
					t.Errorf("%s failed to finish after release: %v", method, err)
				}
			}()
			stop := errors.New("fixture released")
			block := func(ctx context.Context) error {
				close(hostBlocked)
				select {
				case <-release:
					return stop
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			var kill []string
			f.env.Now = func() time.Time { return now }
			f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
				switch {
				case c.Name == "kill":
					kill = append(kill, strings.Join(c.Args, " "))
				case method == "Apply" && c.Name == "rpm":
					return linux.Result{ExitCode: 1}, nil
				case method == "Apply" && c.Name == "dnf" && c.Args[0] == "install":
					return linux.Result{}, block(ctx)
				case method == "Inspect" && c.Name == "systemctl" && c.Args[0] == "list-units":
					return linux.Result{}, block(ctx)
				}
				return linux.Result{}, nil
			}
			f.env.Fetch = func(ctx context.Context, _ string) (io.ReadCloser, error) {
				return nil, block(ctx)
			}
			f.host = linux.New(f.env)
			f.relieve()
			now = now.Add(linux.StuckAfter)
			go func() {
				defer close(finished)
				switch method {
				case "Apply":
					_ = f.host.Apply(t.Context(), protocol.DesiredState{})
				case "Inspect":
					_, _ = f.host.Inspect(t.Context(), f.state)
				case "Stream":
					_ = f.host.Stream(t.Context(), installTestState())
				case "Backup":
					_ = f.host.Backup(t.Context(), installTestState())
				}
			}()
			if err := waitPressureGate(t.Context(), hostBlocked); err != nil {
				t.Fatalf("%s failed to enter its fixture: %v", method, err)
			}
			relieved := make(chan struct{})
			var relieveErr error
			go func() {
				defer close(relieved)
				relieveErr = f.host.Relieve(t.Context(), f.state)
			}()
			if err := waitPressureGate(t.Context(), relieved); err != nil {
				t.Fatalf("Relieve waited for %s: %v", method, err)
			}
			if relieveErr != nil || !slices.Equal(kill, []string{"-s KILL 20"}) {
				t.Fatalf("Relieve during %s recorded %v and returned %v", method, kill, relieveErr)
			}
		})
	}
}

func TestPressureAndInspectCanReadAndWriteConcurrently(t *testing.T) {
	// R-IEQI-4MVY
	f := newPressureFixture(t)
	f.psi(highPSI)
	f.env.Now = func() time.Time { return f.now }
	f.env.Execute = func(context.Context, linux.Command) (linux.Result, error) { return linux.Result{}, nil }
	h := linux.New(f.env)
	start := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		<-start
		for range 32 {
			if err := h.Relieve(t.Context(), f.state); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	close(start)
	for range 32 {
		if _, err := h.Inspect(t.Context(), f.state); err != nil {
			t.Error(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func waitPressureGate(ctx context.Context, done <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
