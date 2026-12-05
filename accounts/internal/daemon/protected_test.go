package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// R-13JN-323S
func TestRunSuppressesProtectedWorkUntilLegacyAccountLeavesState(t *testing.T) {
	acme := protocol.Account{
		Slug: "acme", State: protocol.AccountActive, GID: 20000, ProtectedUID: 20001,
		Groups: []protocol.Group{{Name: "acme_ledger", GID: 20002}},
		Programs: []protocol.Program{{
			Name: "ledger", Group: "acme_ledger", Data: "ledger", Generation: 4,
			State: protocol.ProgramInstalling, SourceUID: 20003, SourcePath: "/home/alice/ledger",
		}},
	}
	legacy := protocol.Account{Slug: "protected", State: protocol.AccountActive, GID: 20010, ProtectedUID: 20011}
	state := protocol.DesiredState{Protocol: protocol.Version, Host: "host01", DataVolume: "vol-a", Version: 3}
	stateReply := func(accounts ...protocol.Account) reply {
		t.Helper()
		state.Accounts = accounts
		body, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		return reply{http.StatusOK, string(body)}
	}
	activeLegacy := stateReply(acme, legacy)
	state.Version++
	legacy.State = protocol.AccountRemoved
	removedLegacy := stateReply(acme, legacy)
	withoutLegacy := stateReply(acme)
	accepted := reply{status: http.StatusNoContent}
	s := newScenario(t, activeLegacy, accepted, removedLegacy, accepted, withoutLegacy, accepted)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var snapshots []machine.Snapshot
	s.after = func(req *http.Request, _ *http.Response, _ int) {
		if req.URL.Path == protocol.ReportPath {
			snapshots = append(snapshots, s.memory.State())
			if len(snapshots) == 3 {
				cancel()
			}
		}
	}
	if err := s.run(ctx, t); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if len(s.reports) != 3 || len(snapshots) != 3 {
		t.Fatalf("Run posted %d reports for %d snapshots", len(s.reports), len(snapshots))
	}

	wantAccounts := []machine.Account{{Slug: acme.Slug, GID: acme.GID, ProtectedUID: acme.ProtectedUID}}
	versions := []int64{3, 4, 4}
	for i, snapshot := range snapshots {
		report := s.reports[i]
		if report.Attempted != versions[i] || report.Applied != versions[i] || report.Error != "" {
			t.Errorf("report %d: attempted %d, applied %d, error %q, want applied version %d without error",
				i, report.Attempted, report.Applied, report.Error, versions[i])
		}
		want := wantAccounts
		if i == 0 {
			want = append(slices.Clone(want), machine.Account{Slug: legacy.Slug, GID: legacy.GID, ProtectedUID: legacy.ProtectedUID})
		}
		if !slices.Equal(snapshot.Accounts, want) {
			t.Errorf("snapshot %d accounts = %v, want %v", i, snapshot.Accounts, want)
		}
		if len(report.Protected) != len(want) || report.Protected[0].GID != acme.GID ||
			len(report.Protected[0].Programs) != 1 {
			t.Fatalf("report %d protected facts = %+v", i, report.Protected)
		}
		account := report.Protected[0]
		program := account.Programs[0]
		if i < 2 {
			if len(snapshot.Groups) != 0 || len(snapshot.Programs) != 0 || account.Reason != protocol.ReasonFailed ||
				program != (protocol.ProgramReport{Name: acme.Programs[0].Name}) {
				t.Errorf("protected work ran in guarded state %d: facts %+v, groups %+v, programs %+v",
					i, account, snapshot.Groups, snapshot.Programs)
			}
			if i == 0 && (report.Protected[1].GID != legacy.GID || report.Protected[1].Reason != protocol.ReasonFailed) {
				t.Errorf("legacy account facts = %+v", report.Protected[1])
			}
			continue
		}
		wantProgram := protocol.ProgramReport{
			Name:       acme.Programs[0].Name,
			Generation: acme.Programs[0].Generation,
			SHA256:     fmt.Sprintf("%x", sha256.Sum256([]byte(acme.Programs[0].SourcePath))),
		}
		if len(snapshot.Groups) != 1 || snapshot.Groups[0].Name != acme.Groups[0].Name ||
			len(snapshot.Programs) != 1 || snapshot.Programs[0].Name != acme.Programs[0].Name ||
			account.Reason != "" || program != wantProgram {
			t.Errorf("protected work did not resume: facts %+v, groups %+v, programs %+v, want program report %+v",
				account, snapshot.Groups, snapshot.Programs, wantProgram)
		}
	}
}
