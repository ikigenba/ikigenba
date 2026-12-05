package store_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
)

// R-6LVR-TH5H R-R44Y-837Q R-AR78-HA45
func TestProgramInstallMaintainsOwnGroupAndKeepsData(t *testing.T) {
	d, s, now, reopen := protectedFixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	daffy := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	g := value(t, result(s.CreateGroupAs(ctx, admin.Name, "ledger")))
	observe(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)).assertZero(t, store.ErrTaken)
	value(t, result(s.DeleteGroupAs(ctx, admin.Name, g.Name)))
	observe(s.InstallProgramAs(ctx, "unknown", "bad_name", "", "/home/unknown/a")).assertZero(t, store.ErrUnreachable)
	observe(s.InstallProgramAs(ctx, admin.Name, "ledger", "bad_data", ledgerSource)).assertZero(t, store.ErrUnreachable)
	observe(s.InstallProgramAs(ctx, admin.Name, "ledger", "", "/home/daffy/ledger")).assertZero(t, store.ErrUnreachable)
	before := value(t, result(s.Host(ctx, h.Name))).Version
	first := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
	eq(t, first, store.Program{Name: "ledger", Account: a.Slug, Group: g.Name, Data: "ledger",
		State: protocol.ProgramInstalling, Generation: first.Generation, InstalledBy: admin.Name, Installed: now.UTC().Truncate(time.Second)})
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+1)
	s = reopen(d)
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{first})
	eq(t, value(t, result(s.NameHeld(ctx, first.Group))), true)
	groups := value(t, result(s.Groups(ctx, a.Slug)))
	eq(t, groups, []store.Group{{Name: first.Group, Account: a.Slug, GID: g.GID + 1, Program: true, Members: []string{}}})
	group := value(t, result(s.AddGroupMemberAs(ctx, admin.Name, first.Group, daffy.Name)))
	beforeReplacement := value(t, result(s.Desired(ctx, h.Name)))
	desired := beforeReplacement.Accounts[0]
	eq(t, desired.Groups, []protocol.Group{{Name: group.Name, GID: group.GID, Members: []string{daffy.Name}}})
	eq(t, desired.Programs, []protocol.Program{{Name: first.Name, Group: first.Group, Data: first.Data, Generation: first.Generation,
		State: protocol.ProgramInstalling, SourceUID: admin.UID, SourcePath: ledgerSource}})

	observe(s.InstallProgramAs(ctx, admin.Name, "ledger", "other", ledgerSource)).assertZero(t, store.ErrDataChange)
	*now = now.Add(time.Minute)
	const newerSource = "/home/bugs/new/ledger"
	newer := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", newerSource)))
	eq(t, newer.Data, first.Data)
	eq(t, newer.Group, first.Group)
	eq(t, newer.Installed, now.UTC().Truncate(time.Second))
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{group})
	afterReplacement := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, afterReplacement.Version, beforeReplacement.Version+1)
	eq(t, afterReplacement.Accounts[0].Programs[0].SourcePath, newerSource)

	viewer := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger-viewer", "ledger", ledgerSource)))
	eq(t, viewer.Data, first.Data)
	eq(t, viewer.Group, "acme_ledger-viewer")
	for i := 2; i < protocol.MaxPrograms; i++ {
		value(t, result(s.InstallProgramAs(ctx, admin.Name, fmt.Sprintf("batch-%02d", i), "", ledgerSource)))
	}
	observe(s.InstallProgramAs(ctx, admin.Name, "overflow", "", ledgerSource)).assertZero(t, store.ErrTooManyPrograms)
	removing := value(t, result(s.RemoveProgramAs(ctx, admin.Name, first.Name, true)))
	observe(s.InstallProgramAs(ctx, admin.Name, removing.Name, "", ledgerSource)).assertZero(t, store.ErrProgramRemoving)
	observe(s.DeleteGroupAs(ctx, admin.Name, removing.Group)).assertZero(t, store.ErrProgramGroup)
}

// R-OGRV-T2T5 R-9ZSE-KAWT R-AR78-HA45 R-R5CU-LUYF
func TestProgramRemovalRequiresBackupOnlyForLastUserOfData(t *testing.T) {
	_, s, now := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	ledger := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
	viewer := value(t, result(s.InstallProgramAs(ctx, admin.Name, "archive-viewer", ledger.Data, ledgerSource)))
	observe(s.RemoveProgramAs(ctx, admin.Name, "", false)).assertZero(t, store.ErrNotFound)
	before := value(t, result(s.Host(ctx, h.Name))).Version
	removedViewer := value(t, result(s.RemoveProgramAs(ctx, admin.Name, viewer.Name, false)))
	if removedViewer.Generation <= viewer.Generation || viewer.Generation <= ledger.Generation {
		t.Fatalf("generations did not increase: %d, %d, %d", ledger.Generation, viewer.Generation, removedViewer.Generation)
	}
	viewer.Generation, viewer.State = removedViewer.Generation, protocol.ProgramRemoving
	eq(t, removedViewer, viewer)
	eq(t, value(t, result(s.RemoveProgramAs(ctx, admin.Name, viewer.Name, true))), viewer)
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+1)
	observe(s.RemoveProgramAs(ctx, admin.Name, ledger.Name, false)).assertZero(t, store.ErrBackupUnhealthy)

	settings := store.DefaultBackupSettings()
	for _, backup := range []protocol.AccountBackup{
		{Account: a.Slug, Snapshot: now.Add(-time.Duration(settings.FilesStaleMinutes+1) * time.Minute)},
		{Account: a.Slug, Snapshot: *now, Error: "snapshot error"},
	} {
		recordBackup(t, s, h, *now, backup)
		observe(s.RemoveProgramAs(ctx, admin.Name, ledger.Name, false)).assertZero(t, store.ErrBackupUnhealthy)
	}
	recordBackup(t, s, h, *now, protocol.AccountBackup{Account: a.Slug, Snapshot: *now})
	removal := value(t, result(s.RemoveProgramAs(ctx, admin.Name, ledger.Name, false)))
	eq(t, removal.State, protocol.ProgramRemoving)
	eq(t, removal.Group, ledger.Group)
	eq(t, removal.Data, ledger.Data)
	eq(t, removal.Installed, ledger.Installed)
	eq(t, removal.InstalledBy, ledger.InstalledBy)
	eq(t, removal.SHA256, ledger.SHA256)
	d := value(t, result(s.Desired(ctx, h.Name))).Accounts[0].Programs
	eq(t, d, []protocol.Program{
		{Name: viewer.Name, Group: viewer.Group, Data: viewer.Data, State: protocol.ProgramRemoving, Generation: viewer.Generation},
		{Name: removal.Name, Group: removal.Group, Data: removal.Data, State: protocol.ProgramRemoving, Generation: removal.Generation},
	})
}

// R-A73S-UXCZ R-9ZSE-KAWT R-AR78-HA45 R-R6KQ-ZMP4 R-R7SN-DEFT
func TestProgramReportsSettleMatchingGenerationsAndRetainOwnHostOnly(t *testing.T) {
	_, s, now := fixture(t)
	h, other := readyHost(t, s), readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	b := activeAccount(t, s, "elsewhere", other.Name)
	c := activeAccount(t, s, "second", h.Name)
	addAdmin(t, s, a.Slug, "bugs")
	addAdmin(t, s, b.Slug, "outside")
	p := value(t, result(s.InstallProgramAs(ctx, "bugs", "ledger", "", ledgerSource)))
	foreign := value(t, result(s.InstallProgramAs(ctx, "outside", "ledger", "", "/home/outside/build/ledger")))
	if foreign.Generation <= p.Generation {
		t.Fatalf("generation of another account %d did not exceed %d", foreign.Generation, p.Generation)
	}
	member := value(t, result(s.AddGroupMemberAs(ctx, "bugs", p.Group, "bugs")))
	desired := value(t, result(s.Desired(ctx, h.Name)))
	digest := strings.Repeat("a", 64)
	digest2 := strings.Repeat("b", 64)
	entry := protocol.ProgramReport{Name: p.Name, Generation: p.Generation - 1, SHA256: digest}
	stale := protocol.Protected{GID: a.GID, Programs: []protocol.ProgramReport{entry}}
	kept := protocol.Protected{GID: c.GID, Reason: protocol.ReasonNoSource}
	value(t, result(s.RecordReport(ctx, h.Name, protocol.Report{Protected: []protocol.Protected{
		kept, {GID: b.GID, Programs: []protocol.ProgramReport{{Name: foreign.Name, Generation: foreign.Generation, SHA256: digest}}}, stale, {GID: -1},
	}}, *now)))
	storedReport := value(t, result(s.Report(ctx, h.Name)))
	eq(t, storedReport.Body.Protected, []protocol.Protected{kept, stale})
	eq(t, value(t, result(s.Programs(ctx, b.Slug))), []store.Program{foreign})
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{p})
	eq(t, value(t, result(s.Desired(ctx, h.Name))), desired)
	settleProgram(t, s, h, a, protocol.ProgramReport{Name: "unknown", Generation: p.Generation + 1, SHA256: digest}, *now)
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{p})
	eq(t, value(t, result(s.Desired(ctx, h.Name))), desired)
	entry.Generation = p.Generation + 1
	entry.Reason = protocol.ReasonNoSource
	settleProgram(t, s, h, a, entry, *now)
	p.State, p.SHA256, p.Reason = protocol.ProgramInstalled, digest, entry.Reason
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{p})
	got := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, got.Version, desired.Version+1)
	eq(t, got.Accounts[0].Programs, []protocol.Program{{Name: p.Name, Group: p.Group,
		Data: p.Data, Generation: p.Generation, State: p.State}})
	entry.Generation, entry.SHA256, entry.Reason = p.Generation, digest2, ""
	settleProgram(t, s, h, a, entry, *now)
	p.SHA256 = digest2
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{p})
	eq(t, value(t, result(s.Desired(ctx, h.Name))), got)

	replacing := value(t, result(s.InstallProgramAs(ctx, "bugs", p.Name, "", ledgerSource)))
	eq(t, replacing.SHA256, digest2)
	eq(t, replacing.Reason, "")
	r := value(t, result(s.RemoveProgramAs(ctx, "bugs", p.Name, true)))
	eq(t, r.Reason, "")
	removing := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, removing.Accounts[0].Programs[0].Discard, true)
	entry.Generation, entry.Reason = r.Generation-1, ""
	settleProgram(t, s, h, a, entry, *now)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), removing)
	entry.Generation, entry.Reason = r.Generation, protocol.ReasonNotBackedUp
	settleProgram(t, s, h, a, entry, *now)
	r.State, r.Reason = protocol.ProgramInstalled, entry.Reason
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{r})
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{member})
	refused := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, refused.Version, removing.Version+1)
	eq(t, refused.Accounts[0].Programs[0].Discard, false)
	settleProgram(t, s, h, a, entry, *now)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), refused)

	r = value(t, result(s.RemoveProgramAs(ctx, "bugs", p.Name, true)))
	eq(t, r.Reason, "")
	entry.Generation, entry.Reason = r.Generation, ""
	before := value(t, result(s.Host(ctx, h.Name))).Version
	settleProgram(t, s, h, a, entry, *now)
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+1)
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{})
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{})
	eq(t, value(t, result(s.NameHeld(ctx, p.Group))), false)
	got = value(t, result(s.Desired(ctx, h.Name)))
	eq(t, got.Accounts[0].Groups, []protocol.Group{})
	eq(t, got.Accounts[0].Programs, []protocol.Program{})
	settleProgram(t, s, h, a, entry, *now)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), got)
	reinstalled := value(t, result(s.InstallProgramAs(ctx, "bugs", p.Name, "", ledgerSource)))
	if reinstalled.Generation <= r.Generation {
		t.Fatalf("reinstallation generation %d must exceed removal %d", reinstalled.Generation, r.Generation)
	}
	settleProgram(t, s, h, a, entry, *now)
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{reinstalled})
}

// R-R6KQ-ZMP4 R-R7SN-DEFT
func TestReportSettlesInstallsAndRemovalsWithOneVersionBump(t *testing.T) {
	d, s, now, reopen := protectedFixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	var installed []store.Program
	var removedGroups []string
	report := protocol.Report{Protected: []protocol.Protected{{GID: a.GID}}}
	digest := strings.Repeat("a", 64)
	for _, name := range []string{"books", "ledger"} {
		p := value(t, result(s.InstallProgramAs(ctx, admin.Name, name, "", ledgerSource)))
		report.Protected[0].Programs = append(report.Protected[0].Programs, protocol.ProgramReport{
			Name: p.Name, Generation: p.Generation, SHA256: digest,
		})
		p.State, p.SHA256 = protocol.ProgramInstalled, digest
		installed = append(installed, p)
	}
	for _, name := range []string{"old-books", "old-ledger"} {
		value(t, result(s.InstallProgramAs(ctx, admin.Name, name, "", ledgerSource)))
		p := value(t, result(s.RemoveProgramAs(ctx, admin.Name, name, true)))
		report.Protected[0].Programs = append(report.Protected[0].Programs, protocol.ProgramReport{Name: name, Generation: p.Generation})
		removedGroups = append(removedGroups, p.Group)
	}
	before := value(t, result(s.Desired(ctx, h.Name)))
	report.Applied = before.Version
	watch, release := s.Watch(h.Name)
	defer release()
	tooLarge := report
	tooLarge.Error = strings.Repeat("x", protocol.MaxReportBytes)
	observe(s.RecordReport(ctx, h.Name, tooLarge, *now)).assertZero(t, store.ErrUnreachable)
	closed(t, watch, false)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), before)
	eq(t, value(t, result(s.Report(ctx, h.Name))), (*store.Report)(nil))

	transition := value(t, result(s.RecordReport(ctx, h.Name, report, *now)))
	closed(t, watch, true)
	eq(t, transition.Applied, before.Version)
	eq(t, transition.After, store.HealthPending)
	s = reopen(d)
	eq(t, value(t, result(s.Report(ctx, h.Name))).Body, report)
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), installed)
	after := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, after.Version, before.Version+1)
	for _, group := range removedGroups {
		eq(t, value(t, result(s.NameHeld(ctx, group))), false)
	}
	value(t, result(s.RecordReport(ctx, h.Name, report, *now)))
	eq(t, value(t, result(s.Desired(ctx, h.Name))), after)
}

// R-R44Y-837Q R-R5CU-LUYF R-R6KQ-ZMP4 R-R7SN-DEFT
func TestProgramChangesArePublishedAtReplacementAdmission(t *testing.T) {
	db, s, now, reopen := protectedFixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	old := value(t, result(s.InstallProgramAs(ctx, admin.Name, "old", "", ledgerSource)))
	retiring := value(t, result(s.InstallProgramAs(ctx, admin.Name, "retiring", "", ledgerSource)))
	sharing := value(t, result(s.InstallProgramAs(ctx, admin.Name, "sharing", retiring.Data, ledgerSource)))
	sharing = value(t, result(s.RemoveProgramAs(ctx, admin.Name, sharing.Name, false)))
	_, op, _ := replaceHost(t, s, h.Name, store.ReplaceBackup, store.Target{})
	checkErr(t, s.Retire(ctx, op.ID), nil)
	withheld := value(t, result(s.Desired(ctx, h.Name)))

	ledger := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	digest := strings.Repeat("a", 64)
	settleProgram(t, s, h, a, protocol.ProgramReport{Name: ledger.Name, Generation: ledger.Generation, SHA256: digest}, *now)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	old = value(t, result(s.RemoveProgramAs(ctx, admin.Name, old.Name, true)))
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	settleProgram(t, s, h, a, protocol.ProgramReport{Name: old.Name, Generation: old.Generation}, *now)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	settleProgram(t, s, h, a, protocol.ProgramReport{Name: sharing.Name, Generation: sharing.Generation,
		SHA256: digest, Reason: protocol.ReasonNotBackedUp}, *now)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	retiring = value(t, result(s.RemoveProgramAs(ctx, admin.Name, retiring.Name, true)))
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)

	s = reopen(db)
	ledger.State, ledger.SHA256 = protocol.ProgramInstalled, digest
	sharing.State, sharing.SHA256, sharing.Reason = protocol.ProgramInstalled, digest, protocol.ReasonNotBackedUp
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{ledger, retiring, sharing})
	eq(t, value(t, result(s.NameHeld(ctx, old.Group))), false)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	checkErr(t, s.Admit(ctx, op.ID), nil)
	published := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, published.Version, withheld.Version+1)
	eq(t, published.Accounts[0].Programs, []protocol.Program{
		{Name: ledger.Name, Group: ledger.Group, Data: ledger.Data, State: ledger.State, Generation: ledger.Generation},
		{Name: retiring.Name, Group: retiring.Group, Data: retiring.Data, State: protocol.ProgramRemoving, Generation: retiring.Generation, Discard: true},
		{Name: sharing.Name, Group: sharing.Group, Data: sharing.Data, State: sharing.State, Generation: sharing.Generation},
	})
}

func settleProgram(t *testing.T, s *store.Store, h store.Host, a store.Account, p protocol.ProgramReport, when time.Time) {
	t.Helper()
	value(t, result(s.RecordReport(ctx, h.Name, protocol.Report{Protected: []protocol.Protected{
		{GID: a.GID, Programs: []protocol.ProgramReport{p}},
	}}, when)))
}

// R-R6KQ-ZMP4 R-R7SN-DEFT
func TestReportKeepsButDoesNotFoldProgramsOfRemovingAccount(t *testing.T) {
	_, s, now := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	installing := value(t, result(s.InstallProgramAs(ctx, admin.Name, "books", "", ledgerSource)))
	installed := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
	installed.SHA256 = strings.Repeat("a", 64)
	settleProgram(t, s, h, a, protocol.ProgramReport{Name: installed.Name, Generation: installed.Generation, SHA256: installed.SHA256}, *now)
	installed.State = protocol.ProgramInstalled
	confirmed := value(t, result(s.InstallProgramAs(ctx, admin.Name, "old-books", "", ledgerSource)))
	confirmed = value(t, result(s.RemoveProgramAs(ctx, admin.Name, confirmed.Name, true)))
	refused := value(t, result(s.InstallProgramAs(ctx, admin.Name, "old-ledger", "", ledgerSource)))
	refused = value(t, result(s.RemoveProgramAs(ctx, admin.Name, refused.Name, true)))
	value(t, result(s.Lock(ctx, a.Slug, admin.Name)))
	u := value(t, result(s.Delete(ctx, a.Slug, admin.Name)))
	value(t, result(s.RecordReport(ctx, h.Name, protocol.Report{Applied: u.Version}, *now)))
	removing, _ := remove(t, s, a.Slug)
	eq(t, removing.State, store.AccountRemoving)

	before := value(t, result(s.Desired(ctx, h.Name)))
	groups := value(t, result(s.Groups(ctx, a.Slug)))
	digest := strings.Repeat("b", 64)
	report := protocol.Report{Protected: []protocol.Protected{{GID: a.GID, Programs: []protocol.ProgramReport{
		{Name: installing.Name, Generation: installing.Generation, SHA256: digest},
		{Name: installed.Name, Generation: installed.Generation, SHA256: digest},
		{Name: confirmed.Name, Generation: confirmed.Generation},
		{Name: refused.Name, Generation: refused.Generation, SHA256: digest, Reason: protocol.ReasonNotBackedUp},
	}}}}
	value(t, result(s.RecordReport(ctx, h.Name, report, *now)))
	eq(t, value(t, result(s.Report(ctx, h.Name))).Body.Protected, report.Protected)
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{installing, installed, confirmed, refused})
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), groups)
	eq(t, value(t, result(s.NameHeld(ctx, confirmed.Group))), true)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), before)
}

// R-L2HJ-MJUR
func TestFinishingAccountRemovalFreesAllProtectedNames(t *testing.T) {
	for _, kind := range []string{store.OpUnplace, store.OpDelete} {
		t.Run(kind, func(t *testing.T) {
			_, s, now := fixture(t)
			h := readyHost(t, s)
			a := activeAccount(t, s, "acme", h.Name)
			admin := addAdmin(t, s, a.Slug, "bugs")
			g := value(t, result(s.CreateGroupAs(ctx, admin.Name, "books")))
			p := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
			value(t, result(s.Lock(ctx, a.Slug, admin.Name)))
			u := value(t, result(s.Delete(ctx, a.Slug, admin.Name)))
			value(t, result(s.RecordReport(ctx, h.Name, protocol.Report{Applied: u.Version}, *now)))
			_, op := remove(t, s, a.Slug)
			d := value(t, result(s.Desired(ctx, h.Name))).Accounts[0]
			eq(t, d.State, protocol.AccountRemoved)
			eq(t, d.Groups, []protocol.Group{})
			eq(t, d.Programs, []protocol.Program{})
			if kind == store.OpDelete {
				_, op = deleteHost(t, s, h.Name, true)
			}
			checkErr(t, s.Finish(ctx, op.ID, store.Update{}), nil)
			observe(s.Groups(ctx, a.Slug)).assertZero(t, store.ErrNotFound)
			observe(s.Programs(ctx, a.Slug)).assertZero(t, store.ErrNotFound)
			for _, name := range []string{g.Name, p.Group} {
				eq(t, value(t, result(s.NameHeld(ctx, name))), false)
			}
			if kind == store.OpDelete {
				h = readyHost(t, s)
			}
			activeAccount(t, s, a.Slug, h.Name)
			eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{})
			eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{})
		})
	}
}
