package machine_test

import (
	"maps"
	"reflect"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestMemoryStreamUsesEachAccountsAccessKey(t *testing.T) {
	// R-IQXM-C3A3
	s := backupState()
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
	const secondPath = "data/notes.db"
	for _, account := range s.Accounts {
		m.AddDatabase(account.Slug, path, true)
	}
	m.AddDatabase("acme", secondPath, true)
	m.AddDatabase("beta", secondPath, true)
	s.Accounts[3].State = protocol.AccountRemoved
	runPass(t, m.Stream, s)
	want := []putCall{
		{acme, protocol.AccountPrefix("acme") + path},
		{acme, protocol.AccountPrefix("acme") + secondPath},
		{beta, protocol.AccountPrefix("beta") + path},
		{beta, protocol.AccountPrefix("beta") + secondPath},
	}
	if !maps.Equal(putCounts(calls), putCounts(want)) {
		t.Fatalf("Put calls = %+v, want %+v", calls, want)
	}
	databases := []protocol.Database{
		{Path: path, Oldest: now, Written: now, Synced: now},
		{Path: secondPath, Oldest: now, Written: now, Synced: now},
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
