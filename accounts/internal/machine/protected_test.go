package machine_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestMemoryProtectedAccounts(t *testing.T) {
	// R-3ZDX-TJ0V R-O6ZS-E5TV R-O9FL-5PB9
	m := fixedMachine()
	s := backupState()
	s.Accounts = []protocol.Account{
		{
			Slug: "acme", GID: 20010, State: protocol.AccountActive, ProtectedUID: 20011,
			Groups: []protocol.Group{
				{Name: "acme_ledger", GID: 20013},
				{Name: "acme_books", GID: 20012, Members: []string{"zoe", "alice"}},
			},
			Programs: []protocol.Program{
				{Name: "ledger", Group: "acme_ledger", Data: "ledger", Generation: 7, State: protocol.ProgramInstalling, SourcePath: "/home/alice/ledger"},
				{Name: "index", Group: "acme_index", Data: "ledger", Generation: 8, State: protocol.ProgramInstalled},
			},
		},
		{Slug: "legacy", GID: 20004, State: protocol.AccountActive},
		{Slug: "beta", GID: 20000, State: protocol.AccountActive, ProtectedUID: 20001,
			Groups: []protocol.Group{{Name: "beta_ledger", GID: 20002}},
			Programs: []protocol.Program{
				{Name: "ledger", Group: "beta_ledger", Data: "ledger", Generation: 9, State: protocol.ProgramInstalling, SourcePath: "/home/bob/ledger"},
			}},
	}
	apply(t, m, s)
	account := &s.Accounts[0]
	acmeDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(account.Programs[0].SourcePath)))
	betaDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(s.Accounts[2].Programs[0].SourcePath)))
	wantGroups := []machine.Group{
		{Account: "acme", Name: "acme_books", GID: 20012, Members: []string{"alice", "zoe"}},
		{Account: "acme", Name: "acme_ledger", GID: 20013},
		{Account: "beta", Name: "beta_ledger", GID: 20002},
	}
	wantPrograms := []machine.Program{
		{Account: "acme", Name: "ledger", Group: "acme_ledger", Data: "ledger", Generation: 7, SHA256: acmeDigest},
		{Account: "beta", Name: "ledger", Group: "beta_ledger", Data: "ledger", Generation: 9, SHA256: betaDigest},
	}
	wantAccounts := []machine.Account{
		{Slug: "acme", GID: 20010, ProtectedUID: 20011}, {Slug: "beta", GID: 20000, ProtectedUID: 20001}, {Slug: "legacy", GID: 20004},
	}
	check := func() {
		t.Helper()
		got := m.State()
		if !reflect.DeepEqual(got.Groups, wantGroups) || !slices.Equal(got.Programs, wantPrograms) ||
			!slices.Equal(got.Accounts, wantAccounts) {
			t.Fatalf("protected snapshot: groups %+v, programs %+v, accounts %+v", got.Groups, got.Programs, got.Accounts)
		}
	}
	check()
	wantReport := []protocol.Protected{
		{GID: 20000, Programs: []protocol.ProgramReport{{Name: "ledger", Generation: 9, SHA256: betaDigest}}},
		{GID: 20010, Programs: []protocol.ProgramReport{{Name: "index"}, {Name: "ledger", Generation: 7, SHA256: acmeDigest}}},
	}
	if got := inspect(t, m, s).Protected; !reflect.DeepEqual(got, wantReport) {
		t.Fatalf("protected report = %+v, want %+v", got, wantReport)
	}
	reportState := s
	reportState.Accounts = slices.Clone(s.Accounts)
	reportState.Accounts[0].GID = 20020
	reportState.Accounts[2].State = protocol.AccountRemoved
	wantEntry := wantReport[1]
	wantEntry.GID = reportState.Accounts[0].GID
	if got := inspect(t, m, reportState).Protected; !reflect.DeepEqual(got, []protocol.Protected{wantEntry}) {
		t.Fatalf("protected report for supplied state = %+v, want %+v", got, wantEntry)
	}
	reportState.Accounts[0].State = protocol.AccountRemoved
	if got := inspect(t, m, reportState).Protected; len(got) != 0 {
		t.Fatalf("protected report without an active protected account = %+v", got)
	}

	mutable := m.State()
	mutable.Groups[0].Members[0], mutable.Groups[1].Name, mutable.Programs[0].SHA256 = "", "", ""
	account.Groups[1].Members[0] = "changed outside apply"
	check()

	account.Groups = account.Groups[:1]
	apply(t, m, s)
	wantGroups = wantGroups[1:]
	check()

	failure := errors.New("injected apply failure")
	m.SetFailure(failure)
	account.State = protocol.AccountRemoved
	if err := m.Apply(t.Context(), s); !errors.Is(err, failure) {
		t.Fatalf("failed Apply = %v", err)
	}
	check()

	m.SetFailure(nil)
	account.State, account.ProtectedUID, account.Groups = protocol.AccountActive, 0, nil
	apply(t, m, s)
	wantAccounts[0].ProtectedUID = 0
	check()
	if got := inspect(t, m, s).Protected; !reflect.DeepEqual(got, wantReport[:1]) {
		t.Fatalf("report after applying legacy account state = %+v", got)
	}

	account.State, account.ProtectedUID = protocol.AccountRemoved, 20011
	apply(t, m, s)
	wantGroups, wantPrograms, wantAccounts = wantGroups[1:], wantPrograms[1:], wantAccounts[1:]
	check()
	account.State, account.ProtectedUID = protocol.AccountActive, 20011
	if got := inspect(t, m, s).Protected; !reflect.DeepEqual(got, []protocol.Protected{
		wantReport[0], {GID: 20010, Programs: []protocol.ProgramReport{{Name: "index"}, {Name: "ledger"}}},
	}) {
		t.Fatalf("removed account retained program generations = %+v", got)
	}
}

func TestMemoryProgramGenerations(t *testing.T) {
	// R-O87O-RXKK R-O9FL-5PB9
	m := fixedMachine()
	s := backupState()
	account := &s.Accounts[0]
	account.GID, account.ProtectedUID = 20000, 20001
	const path = "/home/alice/ledger"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
	first := protocol.Program{Name: "ledger", Group: "acme_ledger", Data: "ledger", Generation: 1, State: protocol.ProgramInstalling, SourcePath: path}
	second := protocol.Program{Name: "ledger-viewer", Group: "acme_ledger-viewer", Data: first.Data, Generation: 1, State: protocol.ProgramInstalling, SourcePath: path}
	account.Programs = []protocol.Program{second, first}
	account.Groups = []protocol.Group{{Name: first.Group, GID: 20002}}
	check := func(want []protocol.ProgramReport, installed ...string) {
		t.Helper()
		apply(t, m, s)
		report := inspect(t, m, s).Protected
		if len(report) != 1 || !slices.Equal(report[0].Programs, want) {
			t.Fatalf("program report = %+v, want %+v", report, want)
		}
		got := m.State().Programs
		if len(got) != len(installed) {
			t.Fatalf("installed programs = %+v, want %v", got, installed)
		}
		for i, program := range got {
			if program.Name != installed[i] || program.SHA256 != digest {
				t.Fatalf("installed programs = %+v, want %v with digest %s", got, installed, digest)
			}
		}
	}
	initial := []protocol.ProgramReport{
		{Name: first.Name, SHA256: digest, Generation: 1},
		{Name: second.Name, Generation: 1, Reason: protocol.ReasonNoGroup},
	}
	check(initial, first.Name)
	disabled := s
	disabled.Accounts = slices.Clone(s.Accounts)
	disabledAccount := &disabled.Accounts[0]
	disabledAccount.ProtectedUID = 0
	disabledAccount.Groups = append(slices.Clone(account.Groups), protocol.Group{Name: second.Group, GID: 20003})
	disabledAccount.Programs = slices.Clone(account.Programs)
	disabledAccount.Programs[0].Generation++
	apply(t, m, disabled)
	if got := inspect(t, m, s).Protected; !reflect.DeepEqual(got, []protocol.Protected{{GID: account.GID, Programs: initial}}) {
		t.Fatalf("program records after disabled Apply = %+v", got)
	}

	account.Groups = append(account.Groups, protocol.Group{Name: second.Group, GID: 20003})
	account.Programs[1].SourcePath = "/home/alice/replaced"
	check([]protocol.ProgramReport{
		{Name: first.Name, SHA256: digest, Generation: 1},
		{Name: second.Name, Generation: 1, Reason: protocol.ReasonNoGroup},
	}, first.Name)
	account.Programs[0].Generation = 2
	account.Programs[1].Generation = 0
	check([]protocol.ProgramReport{
		{Name: first.Name, SHA256: digest, Generation: 1},
		{Name: second.Name, SHA256: digest, Generation: 2},
	}, first.Name, second.Name)

	m.FailBackups(account.Slug, true)
	account.Programs[0].State, account.Programs[0].Generation = protocol.ProgramRemoving, 3
	account.Programs[1].State = protocol.ProgramInstalled
	check([]protocol.ProgramReport{
		{Name: first.Name, SHA256: digest, Generation: 1},
		{Name: second.Name, Generation: 3},
	}, first.Name)

	account.Programs[1].State, account.Programs[1].Generation = protocol.ProgramRemoving, 4
	check([]protocol.ProgramReport{
		{Name: first.Name, SHA256: digest, Generation: 4, Reason: protocol.ReasonNotBackedUp},
		{Name: second.Name, Generation: 3},
	}, first.Name)

	account.Programs[1].Discard = true
	check([]protocol.ProgramReport{
		{Name: first.Name, SHA256: digest, Generation: 4, Reason: protocol.ReasonNotBackedUp},
		{Name: second.Name, Generation: 3},
	}, first.Name)
	account.Programs[1].Generation = 5
	check([]protocol.ProgramReport{
		{Name: first.Name, Generation: 5},
		{Name: second.Name, Generation: 3},
	})

	m.FailBackups(account.Slug, false)
	first.Generation = 6
	account.Programs = []protocol.Program{first}
	check([]protocol.ProgramReport{{Name: first.Name, SHA256: digest, Generation: 6}}, first.Name)
	account.Programs[0].Generation, account.Programs[0].Group = 7, second.Group
	check([]protocol.ProgramReport{{Name: first.Name, SHA256: digest, Generation: 7, Reason: protocol.ReasonNoGroup}}, first.Name)

	account.Programs[0].Generation, account.Programs[0].Group = 8, first.Group
	account.Programs[0].SourcePath = "/home/alice/ledger-new"
	digest = fmt.Sprintf("%x", sha256.Sum256([]byte(account.Programs[0].SourcePath)))
	check([]protocol.ProgramReport{{Name: first.Name, SHA256: digest, Generation: 8}}, first.Name)

	account.Programs = nil
	check(nil, first.Name)
	account.Programs = []protocol.Program{first}
	check([]protocol.ProgramReport{{Name: first.Name, SHA256: digest, Generation: 8}}, first.Name)

	account.Programs[0].State, account.Programs[0].Generation = protocol.ProgramRemoving, 9
	check([]protocol.ProgramReport{{Name: first.Name, Generation: 9}})

	account.Programs = nil
	check(nil)
	if got := inspect(t, m, s).Protected; !reflect.DeepEqual(got, []protocol.Protected{{GID: account.GID}}) {
		t.Fatalf("report for account with no programs = %+v", got)
	}
	first.Generation = 1
	account.Programs = []protocol.Program{first}
	digest = fmt.Sprintf("%x", sha256.Sum256([]byte(first.SourcePath)))
	check([]protocol.ProgramReport{{Name: first.Name, SHA256: digest, Generation: 1}}, first.Name)
}

func TestMemoryProgramHistoryUsesLastSuccessfulApply(t *testing.T) {
	// R-O87O-RXKK R-O9FL-5PB9
	for _, tc := range []struct {
		name   string
		update func(protocol.Account) []protocol.Account
	}{
		{"account absent", func(protocol.Account) []protocol.Account { return nil }},
		{"protected work disabled", func(account protocol.Account) []protocol.Account {
			account.ProtectedUID, account.Programs = 0, nil
			return []protocol.Account{account}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixedMachine()
			state := backupState()
			account := &state.Accounts[0]
			account.ProtectedUID = account.GID + 1
			account.Groups = []protocol.Group{{Name: "acme_ledger", GID: account.GID + 2}}
			account.Programs = []protocol.Program{
				{Name: "ledger", Group: "acme_ledger", Data: "ledger", Generation: 4, State: protocol.ProgramInstalling, SourcePath: "/home/alice/ledger"},
				{Name: "viewer", Group: "acme_viewer", Data: "ledger", Generation: 4, State: protocol.ProgramInstalling, SourcePath: "/home/alice/viewer"},
			}
			apply(t, m, state)
			ledgerDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(account.Programs[0].SourcePath)))
			viewerDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(account.Programs[1].SourcePath)))
			ledger := protocol.ProgramReport{Name: "ledger", Generation: 4, SHA256: ledgerDigest}
			check := func(viewer protocol.ProgramReport) {
				t.Helper()
				want := []protocol.Protected{{GID: account.GID, Programs: []protocol.ProgramReport{ledger, viewer}}}
				if got := inspect(t, m, state).Protected; !reflect.DeepEqual(got, want) {
					t.Fatalf("protected report = %+v, want %+v", got, want)
				}
			}
			omitted := state
			omitted.Accounts = tc.update(*account)
			failure := errors.New("injected apply failure")
			m.SetFailure(failure)
			if err := m.Apply(t.Context(), omitted); !errors.Is(err, failure) {
				t.Fatalf("failed Apply = %v", err)
			}
			check(protocol.ProgramReport{Name: "viewer", Generation: 4, Reason: protocol.ReasonNoGroup})
			m.SetFailure(nil)
			apply(t, m, omitted)
			if got := inspect(t, m, omitted).Protected; len(got) != 0 {
				t.Fatalf("protected report for omitted accounts = %+v", got)
			}
			check(protocol.ProgramReport{Name: "viewer"})
			account.Groups = append(account.Groups, protocol.Group{Name: "acme_viewer", GID: account.GID + 3})
			account.Programs[0].SourcePath = "/home/alice/replacement"
			account.Programs[1].Generation = 1
			apply(t, m, state)
			check(protocol.ProgramReport{Name: "viewer", Generation: 1, SHA256: viewerDigest})
		})
	}
}

func TestMemoryProgramRemovalRequiresUsableBackup(t *testing.T) {
	// R-O87O-RXKK
	for _, tc := range []struct {
		name    string
		disable func(*protocol.DesiredState)
	}{
		{"usable backup", nil},
		{"missing backup", func(s *protocol.DesiredState) { s.Backup = nil }},
		{"missing bucket", func(s *protocol.DesiredState) { s.Backup.Bucket = "" }},
		{"zero interval", func(s *protocol.DesiredState) { s.Backup.Settings.EveryMinutes = 0 }},
		{"negative interval", func(s *protocol.DesiredState) { s.Backup.Settings.EveryMinutes = -1 }},
		{"missing account entry", func(s *protocol.DesiredState) { s.Backup.Accounts = nil }},
		{"missing access key", func(s *protocol.DesiredState) { s.Backup.Accounts[0].Credentials.AccessKeyID = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixedMachine()
			s := backupState()
			account := &s.Accounts[0]
			account.GID, account.ProtectedUID = 20000, 20001
			account.Groups = []protocol.Group{{Name: "acme_ledger", GID: 20002}}
			account.Programs = []protocol.Program{{
				Name: "ledger", Group: "acme_ledger", Data: "ledger", Generation: 1,
				State: protocol.ProgramInstalling, SourcePath: "/home/alice/ledger",
			}}
			p := &account.Programs[0]
			apply(t, m, s)
			installed := m.State().Programs
			if len(installed) != 1 || installed[0].Name != p.Name || installed[0].SHA256 == "" {
				t.Fatalf("initial install = %+v", installed)
			}
			wantHeld := installed
			wantProgram := protocol.ProgramReport{Name: p.Name, Generation: 2}
			if tc.disable == nil {
				wantHeld = nil
			} else {
				tc.disable(&s)
				wantProgram.SHA256 = installed[0].SHA256
				wantProgram.Reason = protocol.ReasonNotBackedUp
			}
			p.State, p.Generation = protocol.ProgramRemoving, 2
			apply(t, m, s)
			want := []protocol.Protected{{GID: account.GID, Programs: []protocol.ProgramReport{wantProgram}}}
			if got := inspect(t, m, s).Protected; !reflect.DeepEqual(got, want) {
				t.Fatalf("protected report = %+v, want %+v", got, want)
			}
			if got := m.State().Programs; !slices.Equal(got, wantHeld) {
				t.Fatalf("installed programs after removal = %+v, want %+v", got, wantHeld)
			}
		})
	}
}
