package machine_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestMemoryStreamPausesOnlyForReleasedProtectedData(t *testing.T) {
	// R-LFX6-LK7T R-KNVH-SU5U
	for _, tc := range []struct {
		name      string
		discard   bool
		peer      string
		protected bool
		paused    bool
	}{
		{name: "last program", protected: true, paused: true},
		{name: "both programs removing", protected: true, peer: protocol.ProgramRemoving, paused: true},
		{name: "shared data", protected: true, peer: protocol.ProgramInstalled},
		{name: "discard", protected: true, discard: true},
		{name: "protected uid absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := fixtureTime
			puts := make(map[string]int)
			m := backupMachine(&now, machine.NewDisks(), func(_ protocol.Credentials, key string) error {
				puts[key]++
				return nil
			})
			s := backupState()
			s.Accounts = append(s.Accounts, protocol.Account{Slug: "bravo", GID: 20002, State: protocol.AccountActive})
			credentials := s.Backup.Accounts[0].Credentials
			s.Backup.Accounts = append(s.Backup.Accounts, protocol.AccountCredentials{Account: "bravo", Credentials: credentials})
			a := &s.Accounts[0]
			if tc.protected {
				a.ProtectedUID = 20100
			}
			runPass(t, m.Apply, s)
			const original = "data/app.db"
			const added = "data/other.db"
			m.AddDatabase(a.Slug, original, true)
			runPass(t, m.Stream, s)
			m.AddDatabase(a.Slug, added, true)
			m.AddDatabase("bravo", original, true)
			before := inspect(t, m, s).Backups[0].Databases

			a.Programs = []protocol.Program{
				{Name: "ledger", Data: "ledger", Generation: 2, State: protocol.ProgramRemoving, Discard: tc.discard},
			}
			if tc.peer != "" {
				a.Programs = append(a.Programs, protocol.Program{Name: "peer", Data: "ledger", State: tc.peer})
			}
			now = now.Add(time.Minute)
			runPass(t, m.Stream, s)
			report := inspect(t, m, s)
			during := report.Backups[0].Databases
			bravo := report.Backups[1].Databases
			if len(bravo) != 1 || !bravo[0].Synced.Equal(now) {
				t.Fatalf("bravo was not streamed: %+v", bravo)
			}
			wantPuts := map[string]int{protocol.AccountPrefix(a.Slug) + original: 1, protocol.AccountPrefix("bravo") + original: 1}
			if tc.paused {
				if !maps.Equal(puts, wantPuts) || !slices.Equal(during, before) {
					t.Fatalf("paused replica facts = %+v, before = %+v, puts = %v", during, before, puts)
				}
				backup := s.Backup
				s.Backup = nil
				runPass(t, m.Stream, s)
				if got := inspect(t, m, s).Backups[0].Databases; !slices.Equal(got, before) {
					t.Fatalf("paused stream without valid backup changed database facts: %+v", got)
				}
				s.Backup = backup
				a.Programs = nil
				now = now.Add(time.Minute)
				runPass(t, m.Stream, s)
				during = inspect(t, m, s).Backups[0].Databases
			}
			wantPuts[protocol.AccountPrefix(a.Slug)+added] = 1
			if len(during) != 2 || !maps.Equal(puts, wantPuts) ||
				!during[0].Oldest.Equal(fixtureTime) || !during[1].Oldest.Equal(now) ||
				!during[0].Synced.Equal(now) || !during[1].Synced.Equal(now) {
				t.Fatalf("streamed replica facts = %+v, puts = %v", during, puts)
			}
		})
	}
}
