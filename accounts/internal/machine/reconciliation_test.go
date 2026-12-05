package machine_test

import (
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// R-LN8K-W6NZ
func TestMemoryProtectedSnapshotAfterFolderConflict(t *testing.T) {
	m := fixedMachine()
	state := protocol.DesiredState{
		DataVolume: "volume-one",
		Accounts: []protocol.Account{
			{
				Slug: "acme2", GID: 20000, State: protocol.AccountActive, ProtectedUID: 20001,
				Groups: []protocol.Group{{Name: "acme2_index", GID: 20002}},
				Programs: []protocol.Program{
					{Name: "index", Group: "acme2_index", Data: "books", State: protocol.ProgramInstalling, Generation: 1, SourcePath: "/home/bob/index"},
				},
			},
			{
				Slug: "acme", GID: 20010, State: protocol.AccountActive, ProtectedUID: 20011,
				Groups: []protocol.Group{{Name: "acme_writer", GID: 20012}, {Name: "acme_reader", GID: 20013}},
				Programs: []protocol.Program{
					{Name: "writer", Group: "acme_writer", Data: "books", State: protocol.ProgramInstalling, Generation: 1, SourcePath: "/home/alice/writer"},
					{Name: "reader", Group: "acme_reader", Data: "books", State: protocol.ProgramInstalling, Generation: 1, SourcePath: "/home/alice/reader"},
				},
			},
		},
	}
	apply(t, m, state)
	before := m.State()
	wantGroups := []machine.Group{
		{Account: "acme2", Name: "acme2_index", GID: 20002},
		{Account: "acme", Name: "acme_reader", GID: 20013},
		{Account: "acme", Name: "acme_writer", GID: 20012},
	}
	if !reflect.DeepEqual(before.Groups, wantGroups) {
		t.Fatalf("groups = %+v, want %+v", before.Groups, wantGroups)
	}
	wantPrograms := [][2]string{{"acme", "reader"}, {"acme", "writer"}, {"acme2", "index"}}
	if len(before.Programs) != len(wantPrograms) {
		t.Fatalf("programs = %+v, want account and name pairs %v", before.Programs, wantPrograms)
	}
	for i, program := range before.Programs {
		if got := [2]string{program.Account, program.Name}; got != wantPrograms[i] {
			t.Fatalf("program %d = %v, want %v", i, got, wantPrograms[i])
		}
	}
	protectedBefore := inspect(t, m, state).Protected

	conflict := state
	conflict.Accounts = slices.Clone(state.Accounts)
	conflict.Accounts[0].State, conflict.Accounts[0].ProtectedUID = protocol.AccountRemoved, 0
	conflict.Accounts[1].GID = 20015
	if err := m.Apply(t.Context(), conflict); !errors.Is(err, machine.ErrFolderTaken) {
		t.Fatalf("Apply with a conflicting folder GID = %v", err)
	}
	if got := m.State(); !reflect.DeepEqual(got, before) {
		t.Fatalf("Apply with a conflicting folder changed State to %+v, want %+v", got, before)
	}
	if got := inspect(t, m, state).Protected; !reflect.DeepEqual(got, protectedBefore) {
		t.Fatalf("Apply with a conflicting folder changed protected report to %+v, want %+v", got, protectedBefore)
	}
}

func TestMemoryStreamUsesEachAccountsAccessKey(t *testing.T) {
	// R-LFX6-LK7T
	s := backupState()
	s.Accounts[0].ProtectedUID = 20001
	s.Accounts = append(s.Accounts,
		protocol.Account{Slug: "beta", State: protocol.AccountActive},
		protocol.Account{Slug: "cedar", State: protocol.AccountActive},
		protocol.Account{Slug: "delta", State: protocol.AccountActive},
	)
	beta := protocol.Credentials{AccessKeyID: "beta-key"}
	cedar := protocol.Credentials{SecretAccessKey: "cedar-secret", SessionToken: "cedar-token"}
	delta := protocol.Credentials{AccessKeyID: "delta-key"}
	acme := s.Backup.Accounts[0].Credentials
	s.Backup.Accounts = []protocol.AccountCredentials{
		{Account: "beta", Credentials: beta},
		{Account: "delta", Credentials: delta},
		{Account: "cedar", Credentials: cedar},
		{Account: "acme", Credentials: acme},
	}
	now := fixtureTime
	var calls []putCall
	m := backupMachine(&now, nil, func(c protocol.Credentials, key string) error {
		calls = append(calls, putCall{c, key})
		return nil
	})
	apply(t, m, s)
	const path = "data/books.db"
	const protectedPath = "protected/data/books/books.db"
	for _, account := range s.Accounts {
		m.AddDatabase(account.Slug, path, true)
	}
	m.AddDatabase("acme", protectedPath, true)
	m.AddDatabase("beta", protectedPath, true)
	s.Accounts[3].State = protocol.AccountRemoved
	runPass(t, m.Stream, s)
	want := []putCall{
		{acme, protocol.AccountPrefix("acme") + path},
		{acme, protocol.AccountPrefix("acme") + protectedPath},
		{beta, protocol.AccountPrefix("beta") + path},
		{beta, protocol.AccountPrefix("beta") + protectedPath},
	}
	if !maps.Equal(putCounts(calls), putCounts(want)) {
		t.Fatalf("Put calls = %+v, want %+v", calls, want)
	}
	databases := []protocol.Database{
		{Path: path, Oldest: now, Written: now, Synced: now},
		{Path: protectedPath, Oldest: now, Written: now, Synced: now},
	}
	wantBackups := []protocol.AccountBackup{
		{Account: "acme", Databases: databases, DatabaseTotal: 2, Written: now, Synced: now},
		{Account: "beta", Databases: databases, DatabaseTotal: 2, Written: now, Synced: now},
		{Account: "cedar", Error: machine.NoCredentials, Databases: []protocol.Database{{Path: path}}, DatabaseTotal: 1},
	}
	if got := inspect(t, m, s).Backups; !reflect.DeepEqual(got, wantBackups) {
		t.Fatalf("backups = %+v, want %+v", got, wantBackups)
	}
}
