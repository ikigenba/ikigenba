package machine_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

var _ machine.Machine = (*machine.Memory)(nil)

func TestMachineContracts(t *testing.T) {
	// R-HWG0-E2RJ R-7QOL-B9O2 R-Y9A9-165I
	var _ machine.Machine = (interface {
		Apply(context.Context, protocol.DesiredState) error
		Inspect(context.Context, protocol.DesiredState) (protocol.Report, error)
		InstallDaemon(context.Context, io.Reader, string) error
		Stream(context.Context, protocol.DesiredState) error
		Backup(context.Context, protocol.DesiredState) error
		Relieve(context.Context, protocol.DesiredState) error
	})(nil)
	const delay = 33 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	var sleeps int
	now := time.Date(2026, 2, 3, 4, 5, 6, 7, time.FixedZone("test", -3600))
	var m machine.Machine = machine.NewMemory(machine.MemoryConfig{
		ApplyDelay: delay,
		Sleep: func(received context.Context, d time.Duration) {
			sleeps++
			if received != ctx || d != delay {
				t.Fatalf("Sleep = %v, %v", received, d)
			}
			cancel()
		},
		Now: func() time.Time { return now },
	})
	if err := m.Apply(ctx, protocol.DesiredState{}); !errors.Is(err, context.Canceled) || sleeps != 1 {
		t.Fatalf("cancelled Apply = %v, sleeps = %d", err, sleeps)
	}
	if report, err := m.Inspect(ctx, protocol.DesiredState{}); err != nil || report.Booted != now.UTC().Truncate(time.Second) {
		t.Fatalf("Inspect = %+v, %v", report, err)
	}
	if err := m.InstallDaemon(t.Context(), strings.NewReader(""), ""); !errors.Is(err, machine.ErrNotExecutable) {
		t.Fatalf("InstallDaemon with empty body = %v", err)
	}
	if err := m.Stream(t.Context(), protocol.DesiredState{}); err != nil {
		t.Fatal(err)
	}
	if err := m.Backup(t.Context(), protocol.DesiredState{}); err != nil {
		t.Fatal(err)
	}
	if err := m.Relieve(t.Context(), protocol.DesiredState{}); err != nil {
		t.Fatal(err)
	}
	if got := m.(*machine.Memory).State(); !reflect.DeepEqual(got, machine.Snapshot{
		Accounts: nil, Users: nil, Folders: nil, Daemon: "", Applies: 0, Allowlist: nil, Bans: nil,
	}) {
		t.Fatalf("initial snapshot = %+v", got)
	}
	if state := machine.NewMemory(machine.MemoryConfig{}).State(); state.Applies != 0 {
		t.Fatalf("default MemoryConfig state = %+v", state)
	}
	errs := []error{
		machine.ErrNoDataVolume, machine.ErrDigestMismatch, machine.ErrNotExecutable,
		machine.ErrTooLarge, machine.ErrIdentity, machine.ErrInvalidState,
	}
	for i, err := range errs {
		if err == nil {
			t.Fatalf("error at index %d is nil", i)
		}
		for _, prior := range errs[:i] {
			if errors.Is(err, prior) || errors.Is(prior, err) {
				t.Fatalf("error at index %d matches an earlier error", i)
			}
		}
	}
}

func fixedMachine() *machine.Memory {
	return machine.NewMemory(machine.MemoryConfig{
		Sleep: func(context.Context, time.Duration) {},
		Now:   func() time.Time { return time.Unix(48, 1234) },
	})
}

func apply(t *testing.T, m *machine.Memory, s protocol.DesiredState) {
	t.Helper()
	if err := m.Apply(t.Context(), s); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryApplyAndSnapshot(t *testing.T) {
	// R-2Q2T-G1P4 R-BGLH-DLLB R-2RAP-TTFT R-2SIM-7L6I
	m := fixedMachine()
	if got := m.State().Hostname; got != "" {
		t.Fatalf("initial hostname = %q", got)
	}
	first := protocol.DesiredState{
		Host:       "host01",
		Domain:     "hosts.example.com",
		DataVolume: "vol-00000001",
		Accounts: []protocol.Account{
			{Slug: "zebra", GID: 20000, State: protocol.AccountActive},
			{Slug: "alpaca", GID: 20001, State: protocol.AccountActive},
		},
		Users: []protocol.User{
			{Name: "zoe", Account: "zebra", UID: 20002, State: protocol.UserLocked, Keys: []string{"z", "a"}},
			{Name: "alice", Account: "alpaca", UID: 20003, State: protocol.UserActive, Keys: []string{"b"}},
			{Name: "eric", Account: "alpaca", UID: 20004, State: protocol.UserActive},
		},
	}
	apply(t, m, first)
	want := machine.Snapshot{
		Accounts: []machine.Account{{Slug: "alpaca", GID: 20001}, {Slug: "zebra", GID: 20000}},
		Users: []machine.User{
			{Name: "alice", Account: "alpaca", UID: 20003, Keys: []string{"b"}},
			{Name: "eric", Account: "alpaca", UID: 20004},
			{Name: "zoe", Account: "zebra", UID: 20002, Locked: true, Keys: []string{"z", "a"}},
		},
		Folders: []string{"alpaca", "zebra"}, Applies: 1,
		Hostname: "host01.hosts.example.com",
		Seeds:    m.State().Seeds, // Seeding is covered by TestMemorySeeds.
		Homes:    m.State().Homes, // Home recording is covered by TestMemoryHomes.
	}
	got := m.State()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("State = %+v, want %+v", got, want)
	}
	first.Users[0].Keys[0] = "unrecorded"
	got.Users[0].Keys[0] = "modified"
	got.Users[1].Name = ""
	got.Folders[0], got.Accounts[0].Slug = "", ""
	if again := m.State(); !reflect.DeepEqual(again, want) {
		t.Fatalf("State aliases mutable slices: %+v", again)
	}
	failure := errors.New("injected")
	m.SetFailure(failure)
	if err := m.Apply(t.Context(), protocol.DesiredState{Host: "failed", Domain: first.Domain}); !errors.Is(err, failure) {
		t.Fatalf("faulted Apply = %v", err)
	}
	m.SetFailure(nil)
	if err := m.Apply(t.Context(), protocol.DesiredState{Host: "failed", Domain: first.Domain, Users: first.Users}); !errors.Is(err, machine.ErrNoDataVolume) {
		t.Fatalf("Apply without volume = %v", err)
	}
	if after := m.State(); !reflect.DeepEqual(after, want) {
		t.Fatalf("failed Apply changed machine: %+v", after)
	}
	apply(t, m, protocol.DesiredState{
		DataVolume: first.DataVolume,
		Accounts:   []protocol.Account{{Slug: "zebra", GID: 20000, State: protocol.AccountRemoved}},
		Users: []protocol.User{
			{Name: "zoe", State: protocol.UserDeleted},
			{Name: "eric", Account: "alpaca", UID: 20004, State: protocol.UserLocked, Keys: []string{"new"}},
		},
	})
	want.Accounts = want.Accounts[:1]
	want.Users = want.Users[:2]
	want.Users[0].Locked, want.Users[1].Locked = true, true
	want.Users[1].Keys = []string{"new"}
	want.Folders = want.Folders[:1]
	want.Seeds = want.Seeds[:1]
	want.Homes = want.Homes[:2]
	want.Applies++
	if got := m.State(); !reflect.DeepEqual(got, want) {
		t.Fatalf("reconciled state = %+v, want %+v", got, want)
	}
	apply(t, m, protocol.DesiredState{Host: "host02", Domain: "hosts2.example.com"})
	if got := m.State(); got.Hostname != "host02.hosts2.example.com" || len(got.Folders) != 0 {
		t.Fatalf("state after changing hostname and detaching disk = %+v", got)
	}
}

// R-2TQI-LCX7 R-2UYE-Z4NW
func TestMemoryRemovesOnlyTheOwningGID(t *testing.T) {
	m := fixedMachine()
	s := protocol.DesiredState{Host: "host01", DataVolume: "volume-one", Accounts: []protocol.Account{
		{Slug: "acme", GID: 20000, State: protocol.AccountActive},
	}}
	apply(t, m, s)
	before := m.State()
	s.Accounts[0].State, s.Accounts[0].GID = protocol.AccountRemoved, 20002
	apply(t, m, s)
	if got := m.State(); len(got.Accounts) != 0 || !slices.Equal(got.Folders, []string{"acme"}) || !reflect.DeepEqual(got.Seeds, before.Seeds) {
		t.Fatalf("removal under another gid changed the folder or retained the account: %+v", got)
	}
	s.Accounts[0].GID = 20000
	apply(t, m, s)
	if got := m.State(); len(got.Accounts) != 0 || len(got.Folders) != 0 || len(got.Seeds) != 0 {
		t.Fatalf("removal under the owning gid retained the account, folder or seed: %+v", got)
	}
	s.Host = "host02"
	s.Accounts[0].State, s.Accounts[0].GID = protocol.AccountActive, 20002
	apply(t, m, s)
	if got := m.State(); !slices.Equal(got.Accounts, []machine.Account{{Slug: "acme", GID: 20002}}) ||
		!slices.Equal(got.Folders, []string{"acme"}) || len(got.Seeds) != 1 || got.Seeds[0].Email != "acme@host02" {
		t.Fatalf("placement under a new gid did not create a fresh folder and one seed: %+v", got)
	}
}

// R-2W6B-CWEL
func TestMemoryFolderConflictChangesNothing(t *testing.T) {
	now := fixtureTime
	disks := machine.NewDisks()
	m := backupMachine(&now, disks, nil)
	initial := protocol.DesiredState{Version: 1, Host: "host01", Domain: "hosts.example.com", DataVolume: "volume-one", Accounts: []protocol.Account{
		{Slug: "acme", GID: 20000, State: protocol.AccountActive},
		{Slug: "zebra", GID: 20004, State: protocol.AccountActive},
	}, Users: []protocol.User{{Name: "ada", Account: "acme", UID: 20001, State: protocol.UserActive}}, Allowlist: []string{"2001:db8::/64"}}
	apply(t, m, initial)
	const covered, unbanned = "192.0.2.77", "198.51.100.7"
	m.Ban(covered)
	m.Ban(unbanned)
	before := m.State()
	if len(before.Bans) != 2 || !slices.Equal(before.Allowlist, initial.Allowlist) {
		t.Fatalf("initial bans and allowlist: %v and %v", before.Bans, before.Allowlist)
	}
	conflict := protocol.DesiredState{
		Version: 2, Host: "new-host", Domain: "hosts.example.com", DataVolume: initial.DataVolume,
		Accounts: []protocol.Account{
			{Slug: "camel", GID: 20006, State: protocol.AccountActive},
			{Slug: "zebra", GID: 20004, State: protocol.AccountRemoved},
			{Slug: "acme", GID: 20002, State: protocol.AccountActive},
		},
		Users:     []protocol.User{{Name: "ada", State: protocol.UserDeleted}},
		Allowlist: []string{"192.0.2.0/24"}, Unban: []string{unbanned}, Backup: backupState().Backup,
	}
	conflict.Backup.Close = "close-request"
	failure := errors.New("injected")
	m.SetFailure(failure)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.Apply(ctx, conflict); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Apply with a conflicting gid returned %v", err)
	}
	if err := m.Apply(t.Context(), conflict); !errors.Is(err, failure) {
		t.Fatalf("faulted Apply with a conflicting gid returned %v", err)
	}
	m.SetFailure(nil)
	for _, run := range []struct {
		name    string
		machine *machine.Memory
	}{
		{name: "attached disk", machine: m},
		{name: "shared disk", machine: backupMachine(&now, disks, nil)},
	} {
		t.Run(run.name, func(t *testing.T) {
			prior := run.machine.State()
			if err := run.machine.Apply(t.Context(), conflict); !errors.Is(err, machine.ErrFolderTaken) {
				t.Fatalf("Apply with a conflicting gid returned %v", err)
			}
			if got := run.machine.State(); !reflect.DeepEqual(got, prior) {
				t.Fatalf("failed Apply changed machine: %+v, want %+v", got, prior)
			}
			if got := m.State(); !reflect.DeepEqual(got, before) {
				t.Fatalf("failed Apply changed shared disk: %+v, want %+v", got, before)
			}
		})
	}
	closeState := conflict
	closeState.Accounts, closeState.Users = initial.Accounts[:1], initial.Users
	pending := protocol.Step{ID: closeState.Backup.Close, State: protocol.StepPending}
	runPass(t, m.Backup, closeState)
	now = now.Add(backupDelay)
	runPass(t, m.Backup, closeState)
	if r := inspect(t, m, closeState); r.HostBackup.Final != pending || r.Backups[0].Final != pending {
		t.Fatalf("rejected Apply locked the close: host %+v, accounts %+v", r.HostBackup, r.Backups)
	}
	apply(t, m, closeState)
	runPass(t, m.Backup, closeState)
	now = now.Add(backupDelay)
	runPass(t, m.Backup, closeState)
	done := protocol.Step{ID: closeState.Backup.Close, State: protocol.StepDone, At: now}
	if r := inspect(t, m, closeState); r.HostBackup.Final != done || r.Backups[0].Final != done {
		t.Fatalf("Apply with the owning gid did not lock the close: host %+v, accounts %+v", r.HostBackup, r.Backups)
	}
}

// R-3ZDX-TJ0V R-XE7F-IH06
func TestSnapshotShape(_ *testing.T) {
	var _ struct {
		Accounts  []machine.Account
		Users     []machine.User
		Folders   []string
		Daemon    string
		Applies   int
		Allowlist []string
		Bans      []protocol.Ban
		Hostname  string
		Seeds     []machine.Seed
		Backups   []protocol.AccountBackup
		Restored  []string
		Restores  []protocol.RestoreResult
		Homes     []machine.Home
		Groups    []machine.Group
		Programs  []machine.Program
	} = fixedMachine().State()
	var _ struct {
		Slug         string
		GID          int64
		ProtectedUID int64
	} = machine.Account{}
	var _ struct {
		Name, Account string
		UID           int64
		Locked        bool
		Keys          []string
	} = machine.User{}
	var _ struct {
		Account                        string
		Files                          []string
		Commits                        int
		Author, Email, Message, Commit string
	} = machine.Seed{}
	var _ struct {
		User, Account string
		Files         []string
		Commit        string
	} = machine.Home{}
	var _ struct {
		Account, Name string
		GID           int64
		Members       []string
	} = machine.Group{}
	var _ struct {
		Account, Name, Group, Data, SHA256 string
		Generation                         int64
	} = machine.Program{}
}

// R-XFFB-W8QV R-XGN8-A0HK
func TestMemoryTemplate(t *testing.T) {
	type simulatedCommit string
	const commit simulatedCommit = machine.MemoryTemplateCommit
	if commit != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("memory template commit = %q", commit)
	}
	for _, tc := range []struct {
		name  string
		files func() []string
		want  []string
	}{
		{"seed", machine.MemorySeedFiles, []string{".gitignore", "AGENTS.md", "data/.keep"}},
		{"home", machine.MemoryHomeFiles, []string{"AGENTS.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second := tc.files(), tc.files()
			if !slices.Equal(first, tc.want) || !slices.Equal(second, tc.want) {
				t.Fatalf("template paths = %v and %v, want %v", first, second, tc.want)
			}
			first[0] = "changed"
			if !slices.Equal(second, tc.want) || !slices.Equal(tc.files(), tc.want) {
				t.Fatal("template paths share storage across calls")
			}
		})
	}
}

// R-TX19-O8IE
func TestSeedMessage(t *testing.T) {
	const message string = machine.SeedMessage
	if message == "" || strings.ContainsAny(message, "\r\n") {
		t.Fatalf("SeedMessage = %q, want a nonempty line", message)
	}
}

// R-TY96-2093 R-2Q2T-G1P4
func TestMemorySeeds(t *testing.T) {
	const message = machine.SeedMessage
	paths := machine.MemorySeedFiles()
	m := fixedMachine()
	if got := m.State().Seeds; len(got) != 0 {
		t.Fatalf("initial seeds = %+v", got)
	}
	state := protocol.DesiredState{
		Host: "host01", Domain: "hosts.example.com", DataVolume: "vol-00000001",
		Accounts: []protocol.Account{
			{Slug: "zebra", GID: 20000, State: protocol.AccountActive},
			{Slug: "alpaca", GID: 20001, State: protocol.AccountRemoved},
		},
	}
	apply(t, m, state)
	zebra := machine.Seed{
		Account: "zebra", Files: paths, Commits: 1, Author: "zebra", Email: "zebra@host01.hosts.example.com",
		Message: message, Commit: machine.MemoryTemplateCommit,
	}
	if got := m.State().Seeds; !reflect.DeepEqual(got, []machine.Seed{zebra}) {
		t.Fatalf("seeds after first apply = %+v, want %+v", got, zebra)
	}
	state.Host = "later"
	apply(t, m, state)
	if got := m.State().Seeds; !reflect.DeepEqual(got, []machine.Seed{zebra}) {
		t.Fatalf("seeds after applying the same account again = %+v, want %+v", got, zebra)
	}
	state.Accounts[0].State = protocol.AccountRemoved
	apply(t, m, state)
	if got := m.State().Seeds; len(got) != 0 {
		t.Fatalf("seeds after removal = %+v", got)
	}
	state.Host, state.Domain = "host02", ""
	state.Accounts[0].State = protocol.AccountActive
	state.Accounts[0].GID = 20005
	state.Accounts[1].State = protocol.AccountActive
	state.DataVolume = ""
	if err := m.Apply(t.Context(), state); !errors.Is(err, machine.ErrNoDataVolume) {
		t.Fatalf("apply without data volume = %v", err)
	}
	if got := m.State().Seeds; len(got) != 0 {
		t.Fatalf("seeds after failed apply = %+v", got)
	}
	state.DataVolume = "vol-00000001"
	apply(t, m, state)
	zebra.Email = "zebra@host02"
	want := []machine.Seed{
		{Account: "alpaca", Files: paths, Commits: 1, Author: "alpaca", Email: "alpaca@host02", Message: message, Commit: machine.MemoryTemplateCommit},
		zebra,
	}
	snapshot := m.State()
	if !reflect.DeepEqual(snapshot.Seeds, want) {
		t.Fatalf("seeds after reactivation and new account = %+v, want %+v", snapshot.Seeds, want)
	}
	snapshot.Seeds[0].Files[0] = "changed"
	snapshot.Seeds[1] = machine.Seed{}
	if got := m.State().Seeds; !reflect.DeepEqual(got, want) {
		t.Fatalf("seeds after modifying snapshot = %+v, want %+v", got, want)
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	failure := errors.New("injected")
	for _, tc := range []struct {
		slug    string
		gid     int64
		ctx     context.Context
		failure error
		wantErr error
	}{
		{slug: "bison", gid: 20002, ctx: canceled, wantErr: context.Canceled},
		{slug: "camel", gid: 20003, ctx: t.Context(), failure: failure, wantErr: failure},
	} {
		state.Accounts = []protocol.Account{{Slug: tc.slug, GID: tc.gid, State: protocol.AccountActive}}
		m.SetFailure(tc.failure)
		if err := m.Apply(tc.ctx, state); !errors.Is(err, tc.wantErr) {
			t.Fatalf("apply for %s = %v, want %v", tc.slug, err, tc.wantErr)
		}
		if got := m.State().Seeds; !reflect.DeepEqual(got, want) {
			t.Fatalf("seeds after failed apply for %s = %+v, want %+v", tc.slug, got, want)
		}
		m.SetFailure(nil)
		apply(t, m, state)
		want = slices.Insert(want, len(want)-1, machine.Seed{
			Account: tc.slug, Files: paths, Commits: 1, Author: tc.slug, Email: tc.slug + "@host02", Message: message,
			Commit: machine.MemoryTemplateCommit,
		})
		if got := m.State().Seeds; !reflect.DeepEqual(got, want) {
			t.Fatalf("seeds after successful retry for %s = %+v, want %+v", tc.slug, got, want)
		}
	}
}

// R-XKAX-FBPN
func TestMemoryInspectReportsTemplateCommits(t *testing.T) {
	m := fixedMachine()
	state := protocol.DesiredState{
		Host: "host01", DataVolume: "vol-00000001",
		Accounts: []protocol.Account{
			{Slug: "acme", GID: 20000, State: protocol.AccountActive},
			{Slug: "beta", GID: 20002, State: protocol.AccountActive},
			{Slug: "cedar", GID: 20004, State: protocol.AccountActive},
			{Slug: "delta", GID: 20006, State: protocol.AccountRemoved},
			{Slug: "elm", GID: 20008, State: protocol.AccountActive},
		},
		Users: []protocol.User{
			{Name: "alice", UID: 20001, Account: "acme", State: protocol.UserActive},
			{Name: "bob", UID: 20003, Account: "beta", State: protocol.UserLocked},
			{Name: "cora", UID: 20005, Account: "cedar", State: protocol.UserActive},
			{Name: "dan", UID: 20007, Account: "delta", State: protocol.UserDeleted},
			{Name: "evan", UID: 20009, Account: "elm", State: protocol.UserActive},
		},
	}
	check := func(s protocol.DesiredState, wantSeeds []protocol.Seed, wantHomes []protocol.Home) {
		t.Helper()
		report := inspect(t, m, s)
		if !slices.Equal(report.Seeds, wantSeeds) || !slices.Equal(report.Homes, wantHomes) {
			t.Fatalf("report seeds = %v and homes = %v, want %v and %v", report.Seeds, report.Homes, wantSeeds, wantHomes)
		}
	}
	check(state, nil, nil)
	apply(t, m, protocol.DesiredState{DataVolume: state.DataVolume})
	check(state, nil, nil)
	seeded := state
	seeded.Accounts = state.Accounts[:3]
	seeded.Users = state.Users[:3]
	apply(t, m, seeded)
	check(state, []protocol.Seed{
		{GID: 20000, Commit: machine.MemoryTemplateCommit},
		{GID: 20002, Commit: machine.MemoryTemplateCommit},
		{GID: 20004, Commit: machine.MemoryTemplateCommit},
	}, []protocol.Home{
		{UID: 20001, Commit: machine.MemoryTemplateCommit},
		{UID: 20003, Commit: machine.MemoryTemplateCommit},
		{UID: 20005, Commit: machine.MemoryTemplateCommit},
	})

	// Inspect must use the names, states and ids from the supplied state.
	state.Accounts[0].GID = 20010
	state.Accounts[2].State = protocol.AccountRemoved
	state.Accounts[3].State = protocol.AccountActive
	state.Accounts = state.Accounts[:4]
	state.Users[0].UID = 20011
	state.Users[2].State = protocol.UserDeleted
	state.Users[3].State = protocol.UserLocked
	state.Users = state.Users[:4]
	check(state, []protocol.Seed{
		{GID: 20002, Commit: machine.MemoryTemplateCommit},
		{GID: 20010, Commit: machine.MemoryTemplateCommit},
	}, []protocol.Home{
		{UID: 20003, Commit: machine.MemoryTemplateCommit},
		{UID: 20011, Commit: machine.MemoryTemplateCommit},
	})
	check(protocol.DesiredState{}, nil, nil)
}

func TestMemoryInspect(t *testing.T) {
	// R-BE5O-M23X R-2OUX-29YF
	now := time.Unix(48, 1234).In(time.FixedZone("test", -3600))
	m := backupMachine(&now, nil, nil)
	s := protocol.DesiredState{Host: "host01", Domain: "hosts.example.com", RootGB: 20, DataGB: 30, DataVolume: "vol-00000001", Accounts: []protocol.Account{
		{Slug: "zebra", GID: 20000, State: protocol.AccountActive},
		{Slug: "alpaca", GID: 20001, State: protocol.AccountActive},
	}, Users: []protocol.User{
		{Name: "zoe", UID: 20002, Account: "zebra", State: protocol.UserActive},
		{Name: "alice", UID: 20003, Account: "zebra", State: protocol.UserLocked},
	}}
	apply(t, m, s)
	now = now.Add(time.Minute)
	if got := inspect(t, m, s); len(got.Allowlist) != 0 || len(got.Bans) != 0 || got.BanTotal != 0 {
		t.Fatalf("initial allowlist or bans: %+v", got)
	}
	m.Ban("192.0.2.77")
	m.Ban("192.0.2.7")
	s.Allowlist = []string{"2001:db8::1", "198.51.100.0/24"}
	apply(t, m, s)
	if machine.MemoryUsed != 512<<20 || machine.MemoryAvailable != 3<<30 ||
		machine.MemoryDiskUsed != 1<<30 || machine.MemoryInodesUsed != 50000 || machine.MemoryInodesTotal != 10000000 {
		t.Fatal("memory machine fixture constants differ from their specified values")
	}
	want := protocol.Report{
		OS: machine.MemoryOS, Kernel: machine.MemoryKernel, Booted: time.Unix(48, 0).UTC(),
		MemoryUsed: machine.MemoryUsed, MemoryAvailable: machine.MemoryAvailable,
		Root: protocol.Disk{UsedBytes: machine.MemoryDiskUsed, SizeBytes: 21 << 30, InodesUsed: machine.MemoryInodesUsed, InodesTotal: machine.MemoryInodesTotal},
		Data: protocol.Disk{UsedBytes: machine.MemoryDiskUsed, SizeBytes: 31 << 30, InodesUsed: machine.MemoryInodesUsed, InodesTotal: machine.MemoryInodesTotal},
		Slices: []protocol.Slice{
			{Account: "alpaca"},
			{Account: "zebra", Users: []protocol.SliceUser{{Name: "alice"}, {Name: "zoe"}}},
		},
		Bans: []protocol.Ban{
			{Address: "192.0.2.7", Banned: time.Unix(108, 0).UTC(), Expires: time.Unix(708, 0).UTC()},
			{Address: "192.0.2.77", Banned: time.Unix(108, 0).UTC(), Expires: time.Unix(708, 0).UTC()},
		},
		BanTotal:  2,
		Allowlist: []string{"198.51.100.0/24", "2001:db8::1"},
		Hostname:  "host01.hosts.example.com",
		Backups:   []protocol.AccountBackup{{Account: "alpaca"}, {Account: "beaver"}},
		Seeds:     []protocol.Seed{{GID: 20001, Commit: machine.MemoryTemplateCommit}},
	}
	s.Domain = ""
	s.RootGB, s.DataGB = 21, 31
	s.Accounts[0].State = protocol.AccountRemoved
	s.Accounts = append(s.Accounts, protocol.Account{Slug: "beaver", State: protocol.AccountActive})
	s.Users = []protocol.User{{Name: "unapplied", UID: 20004, Account: "alpaca", State: protocol.UserActive}}
	for _, volume := range []string{s.DataVolume, ""} {
		s.DataVolume = volume
		if volume == "" {
			want.Data = protocol.Disk{}
		}
		if got, err := m.Inspect(t.Context(), s); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("Inspect(%q) = %+v, %v, want %+v", volume, got, err, want)
		}
	}
}

// R-IOHP-6STI
func TestMemoryRelievePreservesStateAndReports(t *testing.T) {
	now := fixtureTime
	m := backupMachine(&now, nil, nil)
	s := backupState()
	apply(t, m, s)
	m.Ban("192.0.2.77")
	m.AddDatabase("acme", "data/main.db", true)
	runPass(t, m.Stream, s)
	runPass(t, m.Backup, s)
	wantState, wantReport := m.State(), inspect(t, m, s)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	different := protocol.DesiredState{Version: s.Version + 1, Host: "different"}
	checkUnchanged := func() {
		t.Helper()
		if got := m.State(); !reflect.DeepEqual(got, wantState) {
			t.Fatalf("State after Relieve = %+v, want %+v", got, wantState)
		}
		if got := inspect(t, m, s); !reflect.DeepEqual(got, wantReport) {
			t.Fatalf("Inspect after Relieve = %+v, want %+v", got, wantReport)
		}
	}
	for range 3 {
		if err := m.Relieve(t.Context(), different); err != nil {
			t.Fatalf("Relieve = %v", err)
		}
		checkUnchanged()
		if err := m.Relieve(ctx, different); !errors.Is(err, ctx.Err()) || !reflect.DeepEqual(err, ctx.Err()) {
			t.Fatalf("canceled Relieve = %v, want %v", err, ctx.Err())
		}
		checkUnchanged()
	}
}

type finiteReader struct {
	left    int
	largest int
}

func (r *finiteReader) Read(p []byte) (int, error) {
	r.largest = max(r.largest, len(p))
	if r.left == 0 {
		return 0, io.EOF
	}
	n := min(r.left, len(p))
	clear(p[:n])
	r.left -= n
	return n, nil
}

func TestMemoryInstallDaemon(t *testing.T) {
	// R-BLH2-WOK3 R-2Q2T-G1P4
	m := fixedMachine()
	body := "\x7fELFpayload"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))
	if err := m.InstallDaemon(t.Context(), strings.NewReader(body), digest); err != nil || m.State().Daemon != digest {
		t.Fatalf("valid install = %v, digest = %s", err, m.State().Daemon)
	}
	over := &finiteReader{left: protocol.MaxBinaryBytes + 2*protocol.DigestBuffer}
	for _, test := range []struct {
		body io.Reader
		err  error
	}{
		{over, machine.ErrTooLarge},
		{strings.NewReader("wrong format"), machine.ErrNotExecutable},
		{strings.NewReader(body + "!"), machine.ErrDigestMismatch},
	} {
		if err := m.InstallDaemon(t.Context(), test.body, digest); !errors.Is(err, test.err) || m.State().Daemon != digest {
			t.Fatalf("invalid install = %v, digest = %s, want %v", err, m.State().Daemon, test.err)
		}
	}
	if over.left != 0 || over.largest > protocol.DigestBuffer {
		t.Fatalf("oversize stream left = %d, read maximum = %d", over.left, over.largest)
	}
}
