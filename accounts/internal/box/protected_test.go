package box_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/box"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
	"github.com/ikigenba/ikigenba/accounts/internal/trail"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

const (
	booksGroup = "acme_books"
	ledger     = "ledger"
	viewer     = "ledger-viewer"
	ledgerFile = "/home/daffy/build/ledger"
)

func checkGroup(t *testing.T, got tools.Group, name string, program bool, members ...string) {
	t.Helper()
	if got.Name != name || got.Program != program || got.Members == nil || !slices.Equal(got.Members, members) {
		t.Fatalf("group = %+v, want %s (program %t) with %v", got, name, program, members)
	}
}

type protectedBox struct {
	*fixture
	client *mcp.Client
}

func setupProtectedBox(t *testing.T) protectedBox {
	t.Helper()
	f := setup(t)
	f.seed()
	c, _ := f.box(true)
	return protectedBox{f, c}
}

func (f protectedBox) callAs(name, tool string, args any) mcp.Result {
	f.t.Helper()
	return as(f.t, f.client, name, tool, args)
}

func (f protectedBox) call(tool string, args any) mcp.Result {
	f.t.Helper()
	return f.callAs(daffy, tool, args)
}

func (f protectedBox) version() int64 {
	f.t.Helper()
	h, err := f.st.Host(f.t.Context(), f.host)
	must(f.t, err)
	return h.Version
}

func (f protectedBox) advanced(before int64, by int64) {
	f.t.Helper()
	if after := f.version(); after != before+by {
		f.t.Fatalf("version advanced from %d to %d, want advance by %d", before, after, by)
	}
}

func (f protectedBox) desiredAccount() protocol.Account {
	f.t.Helper()
	desired, err := f.st.Desired(f.t.Context(), f.host)
	must(f.t, err)
	for _, a := range desired.Accounts {
		if a.Slug == acme {
			return a
		}
	}
	f.t.Fatalf("desired state has no %s account", acme)
	return protocol.Account{}
}

func (f protectedBox) refuseUnchanged(tool string, args any, want string) {
	f.t.Helper()
	before := f.snapshot()
	refusal(f.t, f.call(tool, args), want)
	f.unchanged(before)
}

// R-RRL7-5I1E R-7YSV-OBDR
func TestProtectedProgramsWalkthrough(t *testing.T) {
	f := setupProtectedBox(t)
	noArgs := box.NoArgs{}
	if got := answer[box.GroupList](t, f.callAs(bugs, box.ToolGroups, noArgs)); got.Groups == nil || len(got.Groups) != 0 {
		t.Fatal(got)
	}
	refusal(t, f.callAs(bugs, box.ToolCreateGroup, box.GroupArgs{Name: booksGroup}), box.OnlyAdmin)
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolCreateGroup, box.GroupArgs{Name: booksGroup})), booksGroup, false)
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, box.MemberArgs{Group: booksGroup, User: bugs})), booksGroup, false, bugs)
	answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Path: "/home/daffy/ledger", Name: ledger}))
	data := ledger
	answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Path: "/home/daffy/ledger", Name: viewer, Data: &data}))
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, box.MemberArgs{Group: "acme_ledger", User: bugs})), "acme_ledger", true, bugs)

	groups := answer[box.GroupList](t, f.call(box.ToolGroups, noArgs)).Groups
	if len(groups) != 3 {
		t.Fatal(groups)
	}
	checkGroup(t, groups[0], booksGroup, false, bugs)
	checkGroup(t, groups[1], "acme_ledger", true, bugs)
	checkGroup(t, groups[2], "acme_ledger-viewer", true)
	programs := answer[box.ProgramList](t, f.call(box.ToolPrograms, noArgs)).Programs
	if len(programs) != 2 || programs[0].Name != ledger || programs[0].State != protocol.ProgramInstalling ||
		programs[1].Name != viewer || programs[1].State != protocol.ProgramInstalling || programs[1].Group != "acme_ledger-viewer" || programs[1].Data != ledger {
		t.Fatal(programs)
	}
	programs[1] = answer[tools.Program](t, f.call(box.ToolRemoveProgram, box.RemoveProgramArgs{Name: viewer}))
	if programs[1].State != protocol.ProgramRemoving {
		t.Fatal(programs)
	}
	f.refuseUnchanged(box.ToolDeleteGroup, box.GroupArgs{Name: "acme_ledger"}, box.ProgramGroup)
	f.refuseUnchanged(box.ToolAddGroupMember, box.MemberArgs{Group: booksGroup, User: elmer}, tools.NoUser)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Path: "/home/daffy/ledger", Name: "books"}, tools.NameTaken)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Path: "/home/bugs/ledger", Name: "x"}, box.InvalidSource)
	central := answer[tools.AccountRead](t, as(t, f.central(), daffy, tools.ToolAccount, tools.AccountArgs{Account: acme}))
	if !reflect.DeepEqual(central.Groups, groups) || !slices.Equal(central.Programs, programs) {
		t.Fatalf("central account answered %+v, want groups %+v and programs %+v", central, groups, programs)
	}
	if got := answer[box.ProgramList](t, f.callAs(elmer, box.ToolPrograms, noArgs)); got.Programs == nil || len(got.Programs) != 0 {
		t.Fatal(got)
	}
}

// R-R90J-R66I R-RA8G-4XX7 R-RBGC-IPNW R-RCO8-WHEL R-G1N9-SHMM
func TestProtectedGroupChanges(t *testing.T) {
	f := setupProtectedBox(t)
	ctx := t.Context()
	_, _, err := f.st.SetAdmin(ctx, beta, elmer, true)
	must(t, err)
	_, err = f.st.CreateGroupAs(ctx, elmer, "ops")
	must(t, err)

	for _, name := range []string{"books", "acme_Books", "acme_-x", ""} {
		f.refuseUnchanged(box.ToolCreateGroup, box.GroupArgs{Name: name}, tools.InvalidName)
	}
	f.refuseUnchanged(box.ToolCreateGroup, box.GroupArgs{Name: "beta_x"}, box.NoGroup)
	before := f.version()
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolCreateGroup, box.GroupArgs{Name: booksGroup})), booksGroup, false)
	f.advanced(before, 1)
	f.refuseUnchanged(box.ToolCreateGroup, box.GroupArgs{Name: booksGroup}, tools.NameTaken)

	_, err = f.st.Lock(ctx, acme, bugs)
	must(t, err)
	member := box.MemberArgs{Group: booksGroup, User: bugs}
	before = f.version()
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, member)), booksGroup, false, bugs)
	f.advanced(before, 1)
	before = f.version()
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, member)), booksGroup, false, bugs)
	f.advanced(before, 0)
	_, err = f.st.Unlock(ctx, acme, bugs)
	must(t, err)

	answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Path: ledgerFile, Name: ledger}))
	f.refuseUnchanged(box.ToolCreateGroup, box.GroupArgs{Name: "acme_ledger"}, tools.NameTaken)
	f.refuseUnchanged(box.ToolDeleteGroup, box.GroupArgs{Name: "acme_ledger"}, box.ProgramGroup)
	for _, tool := range []string{box.ToolAddGroupMember, box.ToolRemoveGroupMember} {
		f.refuseUnchanged(tool, box.MemberArgs{Group: "beta_ops", User: elmer}, box.NoGroup)
		for _, name := range []string{"", elmer, "nobody"} {
			f.refuseUnchanged(tool, box.MemberArgs{Group: booksGroup, User: name}, tools.NoUser)
		}
	}
	for _, name := range []string{"books", acme, "", "beta_ops"} {
		f.refuseUnchanged(box.ToolDeleteGroup, box.GroupArgs{Name: name}, box.NoGroup)
	}
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, box.MemberArgs{Group: booksGroup, User: daffy})), booksGroup, false, bugs, daffy)
	groups := answer[box.GroupList](t, f.callAs(bugs, box.ToolGroups, box.NoArgs{})).Groups
	if len(groups) != 2 {
		t.Fatal(groups)
	}
	checkGroup(t, groups[0], booksGroup, false, bugs, daffy)
	checkGroup(t, groups[1], "acme_ledger", true)
	desired := f.desiredAccount()
	if len(desired.Groups) != 2 || desired.Groups[0].Name != booksGroup || desired.Groups[0].GID <= desired.GID ||
		desired.Groups[0].GID == desired.ProtectedUID || !slices.Equal(desired.Groups[0].Members, []string{bugs, daffy}) {
		t.Fatalf("desired groups = %+v", desired.Groups)
	}
	member.Group = "acme_ledger"
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, member)), "acme_ledger", true, bugs)
	before = f.version()
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolRemoveGroupMember, member)), "acme_ledger", true)
	f.advanced(before, 1)
	before = f.version()
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolRemoveGroupMember, member)), "acme_ledger", true)
	f.advanced(before, 0)
	_, err = f.st.Lock(ctx, acme, bugs)
	must(t, err)
	_, err = f.st.Delete(ctx, acme, bugs)
	must(t, err)
	f.refuseUnchanged(box.ToolAddGroupMember, box.MemberArgs{Group: booksGroup, User: bugs}, tools.UserRemoving)
	before = f.version()
	projected := f.desiredAccount()
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolRemoveGroupMember, box.MemberArgs{Group: booksGroup, User: bugs})), booksGroup, false, daffy)
	f.advanced(before, 1)
	if got := f.desiredAccount(); !reflect.DeepEqual(got, projected) {
		t.Fatalf("removing a deleted user's membership changed desired account from %+v to %+v", projected, got)
	}
	before = f.version()
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolDeleteGroup, box.GroupArgs{Name: booksGroup})), booksGroup, false, daffy)
	f.advanced(before, 1)
	groups = answer[box.GroupList](t, f.call(box.ToolGroups, box.NoArgs{})).Groups
	if len(groups) != 1 {
		t.Fatal(groups)
	}
	checkGroup(t, groups[0], "acme_ledger", true)

	user, err := f.st.UserNamed(ctx, elmer)
	must(t, err)
	_, err = f.st.AddUser(ctx, beta, booksGroup, user.Keys[0], identity.Caller{UserID: "central-creator"})
	must(t, err)
	f.refuseUnchanged(box.ToolCreateGroup, box.GroupArgs{Name: booksGroup}, tools.NameTaken)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: "books", Path: ledgerFile}, tools.NameTaken)
	for i := range store.MaxHandGroups {
		name := fmt.Sprintf("acme_g%02d", i)
		checkGroup(t, answer[tools.Group](t, f.call(box.ToolCreateGroup, box.GroupArgs{Name: name})), name, false)
	}
	f.refuseUnchanged(box.ToolCreateGroup, box.GroupArgs{Name: "acme_over"}, box.GroupLimit)
}

// R-RF41-O0VZ R-RGBY-1SMO R-G2V6-69DB
func TestProtectedProgramChanges(t *testing.T) {
	f := setupProtectedBox(t)
	ctx := t.Context()
	for _, name := range []string{"", "Ledger", strings.Repeat("a", 28)} {
		f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: name, Path: "relative"}, tools.InvalidName)
	}
	badData := "data/db"
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: ledger, Data: &badData, Path: "relative"}, tools.InvalidName)
	for _, path := range []string{"/home/bugs/x", "/home/daffy", "build/ledger"} {
		f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: ledger, Path: path}, box.InvalidSource)
	}
	_, err := f.st.CreateGroupAs(ctx, daffy, "books")
	must(t, err)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: "books", Path: "relative"}, box.InvalidSource)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: "books", Path: ledgerFile}, tools.NameTaken)
	foreign, err := f.st.UserNamed(ctx, elmer)
	must(t, err)
	_, err = f.st.AddUser(ctx, beta, "acme_foreign", foreign.Keys[0], identity.Caller{UserID: "central-creator"})
	must(t, err)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: "foreign", Path: "relative"}, box.InvalidSource)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: "foreign", Path: ledgerFile}, tools.NameTaken)
	before := f.version()
	sharedData := "ledger-data"
	install := box.InstallArgs{Name: ledger, Path: ledgerFile}
	first := answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Name: ledger, Path: ledgerFile, Data: &sharedData}))
	f.advanced(before, 1)
	want := tools.Program{Name: ledger, Group: "acme_ledger", Data: sharedData, InstalledBy: daffy, Installed: f.now.UTC().Format(time.RFC3339), State: protocol.ProgramInstalling}
	if first != want {
		t.Fatalf("install answered %+v, want %+v", first, want)
	}
	a := f.desiredAccount()
	admin, err := f.st.UserNamed(ctx, daffy)
	must(t, err)
	if len(a.Programs) != 1 || a.Programs[0].Name != first.Name || a.Programs[0].Data != first.Data ||
		a.Programs[0].Group != first.Group || a.Programs[0].State != first.State ||
		a.Programs[0].SourceUID != admin.UID || a.Programs[0].SourcePath != ledgerFile || a.Programs[0].Discard {
		t.Fatal(a.Programs)
	}
	_, err = f.st.AddGroupMemberAs(ctx, daffy, first.Group, bugs)
	must(t, err)
	digest := strings.Repeat("a", 64)
	generation := a.Programs[0].Generation
	const reportedReason = "host kept a prior build"
	result := protocol.Protected{GID: a.GID, Programs: []protocol.ProgramReport{{
		Name: ledger, Generation: generation, SHA256: digest, Reason: reportedReason,
	}}}
	_, err = f.st.RecordReport(ctx, f.host, protocol.Report{Protected: []protocol.Protected{result}}, f.now)
	must(t, err)
	installed := answer[box.ProgramList](t, f.callAs(bugs, box.ToolPrograms, box.NoArgs{})).Programs
	prior := want
	prior.State, prior.SHA256, prior.Reason = protocol.ProgramInstalled, digest, reportedReason
	if !slices.Equal(installed, []tools.Program{prior}) {
		t.Fatalf("programs answered %+v, want %+v", installed, prior)
	}
	otherData := "other"
	changedData := install
	changedData.Data = &otherData
	f.refuseUnchanged(box.ToolInstallProgram, changedData, box.DataChange)
	before = f.version()
	reinstalled := answer[tools.Program](t, f.call(box.ToolInstallProgram, install))
	f.advanced(before, 1)
	want.SHA256 = digest
	if reinstalled != want || f.desiredAccount().Programs[0].Generation <= generation {
		t.Fatalf("reinstall answered %+v, want %+v", reinstalled, want)
	}
	groups := answer[box.GroupList](t, f.call(box.ToolGroups, box.NoArgs{})).Groups
	checkGroup(t, groups[1], first.Group, true, bugs)

	view := answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Name: viewer, Path: ledgerFile, Data: &sharedData}))
	third := answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Name: "stats", Path: ledgerFile}))
	if third.Data != third.Name {
		t.Fatalf("first install without data answered %+v", third)
	}
	_, _, err = f.st.SetAdmin(ctx, beta, elmer, true)
	must(t, err)
	_, err = f.st.InstallProgramAs(ctx, elmer, "foreign", "", "/home/elmer/build")
	must(t, err)
	a = f.desiredAccount()
	result.Programs[0].Generation = a.Programs[0].Generation
	_, err = f.st.RecordReport(ctx, f.host, protocol.Report{Protected: []protocol.Protected{result}}, f.now)
	must(t, err)
	before = f.version()
	removeViewer := box.RemoveProgramArgs{Name: viewer}
	view.State = protocol.ProgramRemoving
	if removed := answer[tools.Program](t, f.call(box.ToolRemoveProgram, removeViewer)); removed != view {
		t.Fatal(removed, view)
	}
	f.advanced(before, 1)
	before = f.version()
	if again := answer[tools.Program](t, f.call(box.ToolRemoveProgram, removeViewer)); again != view {
		t.Fatal(again, view)
	}
	f.advanced(before, 0)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: viewer, Path: ledgerFile}, box.ProgramRemoving)
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: viewer, Path: ledgerFile, Data: &otherData}, box.ProgramRemoving)
	f.refuseUnchanged(box.ToolRemoveProgram, box.RemoveProgramArgs{Name: "missing"}, box.NoProgram)
	groups = answer[box.GroupList](t, f.call(box.ToolGroups, box.NoArgs{})).Groups
	checkGroup(t, groups[2], view.Group, true)
	want.State, want.Reason = protocol.ProgramInstalled, reportedReason
	programs := answer[box.ProgramList](t, f.callAs(bugs, box.ToolPrograms, box.NoArgs{})).Programs
	if !slices.Equal(programs, []tools.Program{want, view, third}) {
		t.Fatal(programs)
	}

	_, err = f.st.RecordReport(ctx, f.host, protocol.Report{
		Backups: []protocol.AccountBackup{{Account: acme, Snapshot: f.now.Add(-24 * time.Hour)}},
	}, f.now)
	must(t, err)
	for _, args := range []any{
		map[string]any{"name": ledger},
		map[string]any{"name": ledger, "discard": nil},
		map[string]any{"name": ledger, "discard": false},
	} {
		f.refuseUnchanged(box.ToolRemoveProgram, args, box.BackupUnhealthy)
	}
	discard := true
	before = f.version()
	generation = f.desiredAccount().Programs[1].Generation
	want.State, want.Reason = protocol.ProgramRemoving, ""
	removed := answer[tools.Program](t, f.call(box.ToolRemoveProgram, box.RemoveProgramArgs{Name: ledger, Discard: &discard}))
	f.advanced(before, 1)
	if removed != want {
		t.Fatal(removed, want)
	}
	a = f.desiredAccount()
	if a.Programs[0].State != protocol.ProgramRemoving || !a.Programs[0].Discard || a.Programs[0].Generation != generation+1 {
		t.Fatal(a.Programs)
	}
	groups = answer[box.GroupList](t, f.call(box.ToolGroups, box.NoArgs{})).Groups
	checkGroup(t, groups[1], first.Group, true, bugs)
	programs = answer[box.ProgramList](t, f.call(box.ToolPrograms, box.NoArgs{})).Programs
	if !slices.Equal(programs, []tools.Program{want, view, third}) {
		t.Fatalf("programs after removal request = %+v", programs)
	}
	stored, err := f.st.Programs(ctx, acme)
	must(t, err)
	if len(stored) != 3 || stored[0].Name != ledger || stored[0].Reason != "" {
		t.Fatalf("stored programs after removal request = %+v", stored)
	}
	for i := 3; i < protocol.MaxPrograms; i++ {
		answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Name: fmt.Sprintf("p%02d", i), Path: ledgerFile}))
	}
	f.refuseUnchanged(box.ToolInstallProgram, box.InstallArgs{Name: "overflow", Path: ledgerFile}, box.ProgramLimit)
	answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Name: third.Name, Path: ledgerFile}))

	_, err = f.st.RecordReport(ctx, f.host, protocol.Report{
		Backups: []protocol.AccountBackup{{Account: acme, Snapshot: f.now}},
	}, f.now)
	must(t, err)
	before = f.version()
	third.State = protocol.ProgramRemoving
	if got := answer[tools.Program](t, f.call(box.ToolRemoveProgram, box.RemoveProgramArgs{Name: third.Name})); got != third {
		t.Fatal(got, third)
	}
	f.advanced(before, 1)
	for _, p := range f.desiredAccount().Programs {
		if p.Name == third.Name && p.Discard {
			t.Fatal(p)
		}
	}
}

// R-R90J-R66I R-RA8G-4XX7 R-RBGC-IPNW R-RCO8-WHEL R-RF41-O0VZ R-RGBY-1SMO
func TestProtectedBoxChangesPublishAtAdmission(t *testing.T) {
	f := setupProtectedBox(t)
	ctx := t.Context()
	h, err := f.st.Host(ctx, f.host)
	must(t, err)
	must(t, f.st.Finish(ctx, h.Operation, store.Update{
		InstanceID: "original-instance", DataVolume: "data-volume", AllocationID: "elastic-address",
	}))

	const oldGroup = "acme_old"
	_, err = f.st.CreateGroupAs(ctx, daffy, "old")
	must(t, err)
	_, err = f.st.AddGroupMemberAs(ctx, daffy, oldGroup, bugs)
	must(t, err)
	_, err = f.st.InstallProgramAs(ctx, daffy, viewer, "", ledgerFile)
	must(t, err)
	_, replacement, _, err := f.st.ReplaceHost(ctx, f.host, store.ReplaceVolume, store.Target{}, identity.Caller{UserID: "central-creator"})
	must(t, err)
	must(t, f.st.Retire(ctx, replacement.ID))
	withheld, err := f.st.Desired(ctx, f.host)
	must(t, err)
	if len(withheld.Accounts) != 0 || len(withheld.Users) != 0 {
		t.Fatalf("retired host still received accounts or users: %+v", withheld)
	}
	stillWithheld := func(tool string) {
		t.Helper()
		got, err := f.st.Desired(ctx, f.host)
		must(t, err)
		if !reflect.DeepEqual(got, withheld) {
			t.Errorf("%s changed withheld desired state from %+v to %+v", tool, withheld, got)
		}
	}

	checkGroup(t, answer[tools.Group](t, f.call(box.ToolCreateGroup, box.GroupArgs{Name: booksGroup})), booksGroup, false)
	stillWithheld(box.ToolCreateGroup)
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, box.MemberArgs{Group: booksGroup, User: bugs})), booksGroup, false, bugs)
	stillWithheld(box.ToolAddGroupMember)
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolAddGroupMember, box.MemberArgs{Group: booksGroup, User: daffy})), booksGroup, false, bugs, daffy)
	stillWithheld(box.ToolAddGroupMember)
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolRemoveGroupMember, box.MemberArgs{Group: booksGroup, User: daffy})), booksGroup, false, bugs)
	stillWithheld(box.ToolRemoveGroupMember)
	checkGroup(t, answer[tools.Group](t, f.call(box.ToolDeleteGroup, box.GroupArgs{Name: oldGroup})), oldGroup, false, bugs)
	stillWithheld(box.ToolDeleteGroup)

	installed := answer[tools.Program](t, f.call(box.ToolInstallProgram, box.InstallArgs{Path: ledgerFile, Name: ledger}))
	if installed.Name != ledger || installed.Data != ledger || installed.Group != "acme_ledger" || installed.State != protocol.ProgramInstalling {
		t.Fatalf("install while withheld answered %+v", installed)
	}
	stillWithheld(box.ToolInstallProgram)
	discard := true
	removed := answer[tools.Program](t, f.call(box.ToolRemoveProgram, box.RemoveProgramArgs{Name: viewer, Discard: &discard}))
	if removed.Name != viewer || removed.State != protocol.ProgramRemoving {
		t.Fatalf("removal while withheld answered %+v", removed)
	}
	stillWithheld(box.ToolRemoveProgram)

	must(t, f.st.Admit(ctx, replacement.ID))
	f.advanced(withheld.Version, 1)
	a := f.desiredAccount()
	if len(a.Groups) != 3 || a.Groups[0].Name != booksGroup || !slices.Equal(a.Groups[0].Members, []string{bugs}) ||
		a.Groups[1].Name != installed.Group || a.Groups[2].Name != removed.Group {
		t.Fatalf("admitted groups = %+v", a.Groups)
	}
	admin, err := f.st.UserNamed(ctx, daffy)
	must(t, err)
	if len(a.Programs) != 2 || a.Programs[0].Name != installed.Name || a.Programs[0].State != installed.State ||
		a.Programs[0].SourceUID != admin.UID || a.Programs[0].SourcePath != ledgerFile ||
		a.Programs[1].Name != removed.Name || a.Programs[1].State != removed.State || !a.Programs[1].Discard {
		t.Fatalf("admitted programs = %+v", a.Programs)
	}
}

// R-RF41-O0VZ
func TestProgramInstallRecordsBoxTime(t *testing.T) {
	eventNow := time.Date(2026, 11, 25, 17, 30, 1, 234567890, time.FixedZone("event", 2*60*60))
	f := setupWithTelemetryClock(t, func() time.Time { return eventNow })
	f.seed()
	c, _ := f.box(true)
	got := answer[tools.Program](t, as(t, c, daffy, box.ToolInstallProgram, box.InstallArgs{Path: ledgerFile, Name: ledger}))
	stored, err := f.st.Programs(t.Context(), acme)
	must(t, err)
	want := f.w.Now()
	if len(stored) != 1 || stored[0].Installed != want || got.Installed != want.Format(time.RFC3339) {
		t.Fatalf("stored %+v and answered %q, want timestamp %s", stored, got.Installed, want.Format(time.RFC3339Nano))
	}
}

// R-7TXA-58EZ R-PXDE-HTZ5 R-S5Y8-BV7J
func TestProtectedBoxChangeEvents(t *testing.T) {
	f := setupProtectedBox(t)
	const privatePath = "/home/daffy/private-build-marker"
	type changeCase struct {
		tool, actor, user string
		args              any
		refusal, event    string
		attrs             telemetry.Attrs
	}
	books := box.GroupArgs{Name: booksGroup}
	member := box.MemberArgs{Group: booksGroup, User: bugs}
	install := box.InstallArgs{Path: privatePath, Name: ledger}
	discard := true
	remove := box.RemoveProgramArgs{Name: ledger, Discard: &discard}
	for _, step := range []changeCase{
		{box.ToolGroups, bugs, "", box.NoArgs{}, "", "", nil},
		{box.ToolPrograms, bugs, "", box.NoArgs{}, "", "", nil},
		{box.ToolCreateGroup, bugs, "", books, box.OnlyAdmin, "", nil},
		{box.ToolCreateGroup, daffy, "", books, "", trail.EventGroupCreated, telemetry.Attrs{"group": booksGroup}},
		{box.ToolCreateGroup, daffy, "", books, tools.NameTaken, "", nil},
		{box.ToolAddGroupMember, daffy, bugs, member, "", trail.EventGroupMemberAdded, telemetry.Attrs{"group": booksGroup, "user": bugs}},
		{box.ToolAddGroupMember, daffy, bugs, member, "", "", nil},
		{box.ToolInstallProgram, daffy, "", box.InstallArgs{Path: "relative", Name: ledger}, box.InvalidSource, "", nil},
		{box.ToolInstallProgram, daffy, "", install, "", trail.EventProgramInstallAsked, telemetry.Attrs{"program": ledger, "group": "acme_ledger", "data": ledger}},
		{box.ToolRemoveGroupMember, daffy, bugs, member, "", trail.EventGroupMemberRemoved, telemetry.Attrs{"group": booksGroup, "user": bugs}},
		{box.ToolRemoveGroupMember, daffy, bugs, member, "", "", nil},
		{box.ToolRemoveProgram, daffy, "", remove, "", trail.EventProgramRemoveAsked, telemetry.Attrs{"program": ledger, "discard": true}},
		{box.ToolRemoveProgram, daffy, "", remove, "", "", nil},
		{box.ToolDeleteGroup, daffy, "", books, "", trail.EventGroupDeleted, telemetry.Attrs{"group": booksGroup}},
		{box.ToolDeleteGroup, daffy, "", books, box.NoGroup, "", nil},
		{box.ToolGroups, bugs, "", box.NoArgs{}, "", "", nil},
		{box.ToolPrograms, bugs, "", box.NoArgs{}, "", "", nil},
	} {
		start := len(f.events())
		r := f.callAs(step.actor, step.tool, step.args)
		result := trail.ResultOK
		if step.refusal != "" {
			refusal(t, r, step.refusal)
			result = trail.ResultRefused
		} else {
			_ = answer[map[string]any](t, r)
		}
		var got, want []telemetry.Event
		for _, ev := range f.events()[start:] {
			encoded, err := json.Marshal(ev)
			must(t, err)
			if strings.Contains(string(encoded), privatePath) {
				t.Fatalf("%s logged its source path in %s", step.tool, ev.Name)
			}
			if ev.Name != "tool.called" {
				got = append(got, telemetry.Event{Name: ev.Name, User: ev.User, Attrs: ev.Attrs})
			}
		}
		who := box.ActorPrefix + step.actor
		if step.event != "" {
			step.attrs["account"], step.attrs["host"] = acme, f.host
			want = append(want, telemetry.Event{Name: step.event, User: who, Attrs: step.attrs})
		}
		if step.tool != box.ToolGroups && step.tool != box.ToolPrograms {
			want = append(want, telemetry.Event{Name: trail.EventChangeFinished, User: who,
				Attrs: telemetry.Attrs{"tool": step.tool, "account": acme, "host": f.host, "user": step.user, "ip": "", "result": result}})
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s emitted %+v, want %+v", step.tool, got, want)
		}
	}
}

// R-PXDE-HTZ5
func TestProtectedBoxRefusalEvents(t *testing.T) {
	f := setupProtectedBox(t)
	ctx := t.Context()
	for i := range store.MaxHandGroups {
		_, err := f.st.CreateGroupAs(ctx, daffy, fmt.Sprintf("g%02d", i))
		must(t, err)
	}
	for i := range protocol.MaxPrograms {
		_, err := f.st.InstallProgramAs(ctx, daffy, fmt.Sprintf("p%02d", i), "", ledgerFile)
		must(t, err)
	}
	_, err := f.st.RemoveProgramAs(ctx, daffy, "p01", true)
	must(t, err)
	_, err = f.st.Lock(ctx, acme, bugs)
	must(t, err)
	_, err = f.st.Delete(ctx, acme, bugs)
	must(t, err)

	check := func(caller, tool string, args any, text, account, host, user, result string) {
		t.Helper()
		start := len(f.events())
		refusal(t, call(t, f.client, caller, tool, args), text)
		var got []telemetry.Event
		for _, event := range f.events()[start:] {
			if event.Name != "tool.called" {
				got = append(got, telemetry.Event{Name: event.Name, User: event.User, Attrs: event.Attrs})
			}
		}
		want := []telemetry.Event{{
			Name: trail.EventChangeFinished, User: caller,
			Attrs: telemetry.Attrs{"tool": tool, "account": account, "host": host, "user": user, "ip": "", "result": result},
		}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s refused with %q and emitted %+v, want %+v", tool, text, got, want)
		}
	}

	admin := box.ActorPrefix + daffy
	otherData := "other"
	for _, step := range []struct {
		tool, text, user string
		args             any
	}{
		{box.ToolCreateGroup, tools.InvalidName, "", box.GroupArgs{Name: "invalid"}},
		{box.ToolCreateGroup, box.GroupLimit, "", box.GroupArgs{Name: "acme_over"}},
		{box.ToolDeleteGroup, box.ProgramGroup, "", box.GroupArgs{Name: "acme_p00"}},
		{box.ToolAddGroupMember, tools.NoUser, elmer, box.MemberArgs{Group: "acme_g00", User: elmer}},
		{box.ToolAddGroupMember, tools.UserRemoving, bugs, box.MemberArgs{Group: "acme_g00", User: bugs}},
		{box.ToolRemoveGroupMember, box.NoGroup, bugs, box.MemberArgs{Group: "acme_missing", User: bugs}},
		{box.ToolInstallProgram, box.ProgramLimit, "", box.InstallArgs{Name: "overflow", Path: ledgerFile}},
		{box.ToolInstallProgram, box.ProgramRemoving, "", box.InstallArgs{Name: "p01", Path: ledgerFile}},
		{box.ToolInstallProgram, box.DataChange, "", box.InstallArgs{Name: "p00", Path: ledgerFile, Data: &otherData}},
		{box.ToolRemoveProgram, box.NoProgram, "", box.RemoveProgramArgs{Name: "missing"}},
		{box.ToolRemoveProgram, box.BackupUnhealthy, "", box.RemoveProgramArgs{Name: "p00"}},
	} {
		check(admin, step.tool, step.args, step.text, acme, f.host, step.user, trail.ResultRefused)
	}
	member := box.MemberArgs{Group: "acme_g00", User: bugs}
	check(box.ActorPrefix+"missing", box.ToolAddGroupMember, member, box.OnlyAdmin, "", "", bugs, trail.ResultRefused)
	must(t, f.d.Close())
	check("central-creator", box.ToolAddGroupMember, member, box.OnlyAdmin, "", "", bugs, trail.ResultRefused)
	check(admin, box.ToolAddGroupMember, member, store.Unreachable, "", "", bugs, trail.ResultFailed)
}
