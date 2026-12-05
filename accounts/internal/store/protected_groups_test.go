package store_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

const ledgerSource = "/home/bugs/build/ledger"

// R-6AWO-DJH8
var (
	_ struct {
		Name, Account string
		GID           int64
		Program       bool
		Members       []string
	} = store.Group{}
	_ struct {
		Name, Account, Group, Data, State string
		Generation                        int64
		SHA256, InstalledBy               string
		Installed                         time.Time
		Reason                            string
	} = store.Program{}
)

// R-6C4K-RB7X
var _ interface {
	Groups(context.Context, string) ([]store.Group, error)
	Programs(context.Context, string) ([]store.Program, error)
	GroupsAs(context.Context, string) ([]store.Group, error)
	ProgramsAs(context.Context, string) ([]store.Program, error)
	CreateGroupAs(context.Context, string, string) (store.Group, error)
	DeleteGroupAs(context.Context, string, string) (store.Group, error)
	AddGroupMemberAs(context.Context, string, string, string) (store.Group, error)
	RemoveGroupMemberAs(context.Context, string, string, string) (store.Group, error)
	InstallProgramAs(context.Context, string, string, string, string) (store.Program, error)
	RemoveProgramAs(context.Context, string, string, bool) (store.Program, error)
} = (*store.Store)(nil)

func addAdmin(t *testing.T, s *store.Store, account, name string) store.User {
	t.Helper()
	value(t, result(s.AddUser(ctx, account, name, firstKey, caller)))
	u, _, err := s.SetAdmin(ctx, account, name, true)
	checkErr(t, err, nil)
	return u
}

func protectedCalls(s *store.Store, actor, name string) []observation {
	return []observation{
		observe(s.CreateGroupAs(ctx, actor, "books")),
		observe(s.DeleteGroupAs(ctx, actor, name)),
		observe(s.AddGroupMemberAs(ctx, actor, name, "")),
		observe(s.RemoveGroupMemberAs(ctx, actor, name, "")),
		observe(s.InstallProgramAs(ctx, actor, "ledger", "", "/home/"+actor+"/ledger")),
		observe(s.RemoveProgramAs(ctx, actor, name, false)),
	}
}

// R-AARI-08L2
func TestProtectedStoreOnFreshDatabase(t *testing.T) {
	_, s, _ := fixture(t)
	observe(s.Groups(ctx, "acme")).assertZero(t, store.ErrNotFound)
	observe(s.Programs(ctx, "acme")).assertZero(t, store.ErrNotFound)
	observe(s.GroupsAs(ctx, "bugs")).assertZero(t, store.ErrNotActive)
	observe(s.ProgramsAs(ctx, "bugs")).assertZero(t, store.ErrNotActive)
	for _, call := range protectedCalls(s, "bugs", "") {
		call.assertZero(t, store.ErrNotAdmin)
	}
}

// R-ABZE-E0BR R-9OTB-4D8K R-O9GH-IGCZ
func TestProtectedReadsAndWritesRespectActorAccountAndState(t *testing.T) {
	_, s, _ := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	b := activeAccount(t, s, "other", h.Name)
	bugs := addAdmin(t, s, a.Slug, "bugs")
	outsider := addAdmin(t, s, b.Slug, "outsider")
	y := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	manual := value(t, result(s.CreateGroupAs(ctx, bugs.Name, "zebra")))
	prog := value(t, result(s.InstallProgramAs(ctx, bugs.Name, "ledger", "", ledgerSource)))
	group := value(t, result(s.AddGroupMemberAs(ctx, bugs.Name, prog.Group, y.Name)))
	earlier := value(t, result(s.InstallProgramAs(ctx, bugs.Name, "catalog", "", ledgerSource)))
	earlierGroup := value(t, result(s.Groups(ctx, a.Slug)))[0]
	other := value(t, result(s.CreateGroupAs(ctx, outsider.Name, "books")))
	before := value(t, result(s.Desired(ctx, h.Name)))
	for _, actor := range []string{bugs.Name, y.Name} {
		eq(t, value(t, result(s.GroupsAs(ctx, actor))), []store.Group{earlierGroup, group, manual})
		eq(t, value(t, result(s.ProgramsAs(ctx, actor))), []store.Program{earlier, prog})
	}
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{earlierGroup, group, manual})
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{earlier, prog})
	eq(t, value(t, result(s.GroupsAs(ctx, outsider.Name))), []store.Group{other})
	eq(t, value(t, result(s.ProgramsAs(ctx, outsider.Name))), []store.Program{})
	for _, actor := range []string{"missing", y.Name} {
		for _, target := range []string{"", "unknown", other.Name} {
			for _, call := range protectedCalls(s, actor, target) {
				call.assertZero(t, store.ErrNotAdmin)
			}
		}
	}
	eq(t, value(t, result(s.Desired(ctx, h.Name))), before)
	_, _, err := s.SetAdmin(ctx, a.Slug, bugs.Name, false)
	checkErr(t, err, nil)
	for _, call := range protectedCalls(s, bugs.Name, other.Name) {
		call.assertZero(t, store.ErrNotAdmin)
	}
	for _, change := range []func(context.Context, string, string) (store.User, error){s.Lock, s.Delete} {
		value(t, result(change(ctx, b.Slug, outsider.Name)))
		observe(s.GroupsAs(ctx, outsider.Name)).assertZero(t, store.ErrNotActive)
		observe(s.ProgramsAs(ctx, outsider.Name)).assertZero(t, store.ErrNotActive)
		for _, call := range protectedCalls(s, outsider.Name, manual.Name) {
			call.assertZero(t, store.ErrNotAdmin)
		}
	}
}

// R-QZ9C-P08Y R-R0H9-2RZN R-6H06-AE6P R-O88L-4OMA
func TestManualGroupsClaimNamesAndHaveTheirOwnQuota(t *testing.T) {
	d, s, _, reopen := protectedFixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	b := activeAccount(t, s, "other", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	other := addAdmin(t, s, b.Slug, "outside")
	value(t, result(s.AddUser(ctx, a.Slug, "acme_taken", firstKey, caller)))
	observe(s.CreateGroupAs(ctx, admin.Name, "taken")).assertZero(t, store.ErrTaken)
	observe(s.CreateGroupAs(ctx, "missing", "_invalid")).assertZero(t, store.ErrUnreachable)
	p := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
	observe(s.CreateGroupAs(ctx, admin.Name, p.Name)).assertZero(t, store.ErrTaken)
	var limit uint8 = store.MaxHandGroups
	eq(t, limit, uint8(20))
	for i := range limit - 1 {
		value(t, result(s.CreateGroupAs(ctx, admin.Name, fmt.Sprintf("manual-%02d", i))))
	}
	before := value(t, result(s.Host(ctx, h.Name))).Version
	books := value(t, result(s.CreateGroupAs(ctx, admin.Name, "books")))
	eq(t, books.Name, "acme_books")
	eq(t, books.Account, a.Slug)
	eq(t, books.Program, false)
	eq(t, books.Members, []string{})
	s = reopen(d)
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+1)
	eq(t, value(t, result(s.Groups(ctx, a.Slug)))[0], books)
	observe(s.CreateGroupAs(ctx, admin.Name, "books")).assertZero(t, store.ErrTaken)
	observe(s.CreateGroupAs(ctx, admin.Name, "overflow")).assertZero(t, store.ErrTooManyGroups)
	observe(s.DeleteGroupAs(ctx, other.Name, books.Name)).assertZero(t, store.ErrNoGroup)
	observe(s.DeleteGroupAs(ctx, admin.Name, "")).assertZero(t, store.ErrNoGroup)
	observe(s.DeleteGroupAs(ctx, admin.Name, p.Group)).assertZero(t, store.ErrProgramGroup)
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+1)
	eq(t, value(t, result(s.NameHeld(ctx, books.Name))), true)
	observe(s.AddUser(ctx, b.Slug, books.Name, firstKey, caller)).assertZero(t, store.ErrTaken)
	_, token, err := s.CreateInvite(ctx, b.Slug, false, caller)
	checkErr(t, err, nil)
	observe2(s.Enroll(ctx, token, books.Name, firstKey)).assertZero(t, store.ErrTaken)
	eq(t, value(t, result(s.DeleteGroupAs(ctx, admin.Name, books.Name))), books)
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+2)
	eq(t, value(t, result(s.NameHeld(ctx, books.Name))), false)
	value(t, result(s.AddUser(ctx, b.Slug, books.Name, firstKey, caller)))
}

// R-R1P5-GJQC R-R2X1-UBH1 R-9W4P-EZOQ R-AR78-HA45 R-08Q2-MBU7
func TestGroupMembershipUpdatesAndPurges(t *testing.T) {
	_, s, now := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	b := activeAccount(t, s, "other", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	other := addAdmin(t, s, b.Slug, "outside")
	user := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	g := value(t, result(s.CreateGroupAs(ctx, admin.Name, "books")))
	observe(s.AddGroupMemberAs(ctx, admin.Name, "", "")).assertZero(t, store.ErrNoGroup)
	observe(s.AddGroupMemberAs(ctx, admin.Name, g.Name, other.Name)).assertZero(t, store.ErrNoUser)
	observe(s.RemoveGroupMemberAs(ctx, admin.Name, "", "")).assertZero(t, store.ErrNoGroup)
	observe(s.RemoveGroupMemberAs(ctx, admin.Name, g.Name, "")).assertZero(t, store.ErrNoUser)
	observe(s.RemoveGroupMemberAs(ctx, admin.Name, g.Name, other.Name)).assertZero(t, store.ErrNoUser)
	value(t, result(s.Lock(ctx, a.Slug, user.Name)))
	before := value(t, result(s.Host(ctx, h.Name))).Version
	g.Members = []string{user.Name}
	eq(t, value(t, result(s.AddGroupMemberAs(ctx, admin.Name, g.Name, user.Name))), g)
	eq(t, value(t, result(s.AddGroupMemberAs(ctx, admin.Name, g.Name, user.Name))), g)
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+1)
	g.Members = []string{admin.Name, user.Name}
	eq(t, value(t, result(s.AddGroupMemberAs(ctx, admin.Name, g.Name, admin.Name))), g)
	g.Members = []string{user.Name}
	eq(t, value(t, result(s.RemoveGroupMemberAs(ctx, admin.Name, g.Name, admin.Name))), g)
	eq(t, value(t, result(s.RemoveGroupMemberAs(ctx, admin.Name, g.Name, admin.Name))), g)
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, before+3)
	locked := value(t, result(s.AddUser(ctx, a.Slug, "amy", firstKey, caller)))
	value(t, result(s.Lock(ctx, a.Slug, locked.Name)))
	audit := value(t, result(s.CreateGroupAs(ctx, admin.Name, "audit")))
	for _, member := range []string{user.Name, admin.Name, locked.Name} {
		audit = value(t, result(s.AddGroupMemberAs(ctx, admin.Name, audit.Name, member)))
	}
	u := value(t, result(s.Delete(ctx, a.Slug, user.Name)))
	observe(s.AddGroupMemberAs(ctx, admin.Name, g.Name, user.Name)).assertZero(t, store.ErrUserRemoving)
	eq(t, audit.Members, []string{locked.Name, admin.Name, user.Name})
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{audit, g})
	desired := value(t, result(s.Desired(ctx, h.Name)))
	wantMembers := []string{locked.Name, admin.Name}
	eq(t, desired.Accounts[0].Groups, []protocol.Group{
		{Name: audit.Name, GID: audit.GID, Members: wantMembers},
		{Name: g.Name, GID: g.GID, Members: []string{}},
	})
	audit = value(t, result(s.RemoveGroupMemberAs(ctx, admin.Name, audit.Name, user.Name)))
	eq(t, audit.Members, wantMembers)
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{audit, g})
	desired.Version++
	eq(t, value(t, result(s.Desired(ctx, h.Name))), desired)
	eq(t, value(t, result(s.RemoveGroupMemberAs(ctx, admin.Name, audit.Name, user.Name))), audit)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), desired)
	value(t, result(s.RecordReport(ctx, h.Name, protocol.Report{Applied: u.Version}, *now)))
	eq(t, value(t, result(s.Host(ctx, h.Name))).Version, desired.Version)
	g.Members = []string{}
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{audit, g})
}

// R-QZ9C-P08Y R-R0H9-2RZN R-R1P5-GJQC R-R2X1-UBH1
func TestGroupChangesArePublishedAtReplacementAdmission(t *testing.T) {
	db, s, _, reopen := protectedFixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	member := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	retiring := value(t, result(s.AddUser(ctx, a.Slug, "elmer", firstKey, caller)))
	books := value(t, result(s.CreateGroupAs(ctx, admin.Name, "books")))
	books = value(t, result(s.AddGroupMemberAs(ctx, admin.Name, books.Name, member.Name)))
	books = value(t, result(s.AddGroupMemberAs(ctx, admin.Name, books.Name, retiring.Name)))
	value(t, result(s.Lock(ctx, a.Slug, retiring.Name)))
	retiring = value(t, result(s.Delete(ctx, a.Slug, retiring.Name)))
	eq(t, retiring.State, store.UserRemoving)
	old := value(t, result(s.CreateGroupAs(ctx, admin.Name, "old")))
	_, op, _ := replaceHost(t, s, h.Name, store.ReplaceBackup, store.Target{})
	checkErr(t, s.Retire(ctx, op.ID), nil)
	withheld := value(t, result(s.Desired(ctx, h.Name)))

	audit := value(t, result(s.CreateGroupAs(ctx, admin.Name, "audit")))
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	eq(t, value(t, result(s.DeleteGroupAs(ctx, admin.Name, old.Name))), old)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	audit = value(t, result(s.AddGroupMemberAs(ctx, admin.Name, audit.Name, member.Name)))
	eq(t, audit.Members, []string{member.Name})
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	books = value(t, result(s.RemoveGroupMemberAs(ctx, admin.Name, books.Name, member.Name)))
	eq(t, books.Members, []string{retiring.Name})
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	books = value(t, result(s.RemoveGroupMemberAs(ctx, admin.Name, books.Name, retiring.Name)))
	eq(t, books.Members, []string{})
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)

	s = reopen(db)
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{audit, books})
	eq(t, value(t, result(s.NameHeld(ctx, old.Name))), false)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), withheld)
	checkErr(t, s.Admit(ctx, op.ID), nil)
	published := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, published.Version, withheld.Version+1)
	eq(t, published.Accounts[0].Groups, []protocol.Group{
		{Name: audit.Name, GID: audit.GID, Members: []string{member.Name}},
		{Name: books.Name, GID: books.GID, Members: []string{}},
	})
}

// R-9IPT-7IJ3 R-9L5L-Z20H
func TestEveryProtectedIdentitySharesTheUIDAndGIDCounter(t *testing.T) {
	d, s, now, reopen := protectedFixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	u := addAdmin(t, s, a.Slug, "bugs")
	b := activeAccount(t, s, "other", h.Name)
	g := value(t, result(s.CreateGroupAs(ctx, u.Name, "books")))
	s = reopen(d)
	got := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, []int64{a.GID, got.Accounts[0].ProtectedUID, u.UID, b.GID, got.Accounts[1].ProtectedUID, g.GID},
		[]int64{store.FirstID, store.FirstID + 1, store.FirstID + 2, store.FirstID + 3, store.FirstID + 4, store.FirstID + 5})
	observe(s.ActiveUserByUID(ctx, h.Name, got.Accounts[0].ProtectedUID)).assertZero(t, store.ErrNotFound)
	value(t, result(s.Lock(ctx, a.Slug, u.Name)))
	u = value(t, result(s.Delete(ctx, a.Slug, u.Name)))
	value(t, result(s.RecordReport(ctx, h.Name, protocol.Report{Applied: u.Version}, *now)))
	next := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	eq(t, next.UID, int64(store.FirstID+6))
}

// R-OBWA-9ZUD
func TestProtectedIdentitiesDoNotCountTowardUserCap(t *testing.T) {
	_, s, _ := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	addAdmin(t, s, a.Slug, "bugs")
	for i := range store.MaxHandGroups {
		value(t, result(s.CreateGroupAs(ctx, "bugs", fmt.Sprintf("group-%02d", i))))
	}
	for i := range protocol.MaxPrograms {
		value(t, result(s.InstallProgramAs(ctx, "bugs", fmt.Sprintf("program-%02d", i), "", ledgerSource)))
	}
	for i := range valid.MaxUsersPerHost - 2 {
		value(t, result(s.AddUser(ctx, a.Slug, fmt.Sprintf("user-%05d", i), firstKey, caller)))
	}
	_, token, err := s.CreateInvite(ctx, a.Slug, false, caller)
	checkErr(t, err, nil)
	_, _, err = s.Enroll(ctx, token, "last-user", firstKey)
	checkErr(t, err, nil)
	observe(s.AddUser(ctx, a.Slug, "overflow", firstKey, caller)).assertZero(t, store.ErrAccountFull)
	_, token, err = s.CreateInvite(ctx, a.Slug, false, caller)
	checkErr(t, err, nil)
	observe2(s.Enroll(ctx, token, "overflow", firstKey)).assertZero(t, store.ErrAccountFull)
}

// R-6DCH-52YM R-9DU7-OFKB
func TestProtectedErrorsKeepTheirGuardClass(t *testing.T) {
	conflicts := []error{store.ErrTooManyGroups, store.ErrTooManyPrograms, store.ErrProgramGroup,
		store.ErrProgramRemoving, store.ErrDataChange, store.ErrBackupUnhealthy}
	seen := map[error]bool{}
	for _, existing := range []error{
		nil, store.ErrUnreachable, store.ErrNotFound, store.ErrTaken,
		store.ErrConflict, store.ErrBusy, store.ErrHostFailed, store.ErrWithheld,
		store.ErrNotFailed, store.ErrNotRunning, store.ErrNotStopped, store.ErrHasAccounts,
		store.ErrHostFull, store.ErrHostGone, store.ErrNothingToChange, store.ErrShrinks,
		store.ErrGrowLimit, store.ErrHasUsers, store.ErrAccountRemoving, store.ErrAccountFull,
		store.ErrTooManyKeys, store.ErrNotLocked, store.ErrUserRemoving, store.ErrTooManyUnbans,
		store.ErrAllowlistFull, store.ErrNotInAccount, store.ErrTooManyInvites, store.ErrLastKey,
		store.ErrNotActive, store.ErrNotAdmin, store.ErrSelf, store.ErrKeyNotHeld,
		store.ErrVolumeDeleting, store.ErrNotClosed, store.ErrNoDataVolume, store.ErrAccountNotActive,
		store.ErrTooManyRestores, store.ErrAccountExists, store.ErrBackupsDeleting, store.ErrNoAddress,
		store.ErrNotRestorable, store.ErrNoDatabase, store.ErrNoSnapshot, store.ErrNoUser,
	} {
		seen[existing] = true
	}
	for _, guard := range append(conflicts, store.ErrNoGroup) {
		if seen[guard] {
			t.Fatalf("guard is not a distinct error: %v", guard)
		}
		seen[guard] = true
	}
	checkProtectedGuardClass(t, store.ErrNoGroup, store.ErrNotFound, store.ErrConflict)
	for _, guard := range conflicts {
		checkProtectedGuardClass(t, guard, store.ErrConflict, store.ErrNotFound)
	}
}

func TestGroupNameMustFitAnEarlierAccountSlug(t *testing.T) {
	_, s, _ := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, strings.Repeat("a", valid.MaxNewSlug), h.Name)
	addAdmin(t, s, a.Slug, "bugs")
	observe(s.CreateGroupAs(ctx, "bugs", "b")).assertZero(t, store.ErrUnreachable)
	observe(s.InstallProgramAs(ctx, "bugs", "b", "", ledgerSource)).assertZero(t, store.ErrUnreachable)
}

func checkProtectedGuardClass(t *testing.T, guard, want, forbidden error) {
	t.Helper()
	if !errors.Is(guard, want) || errors.Is(guard, forbidden) || errors.Is(guard, store.ErrTaken) || errors.Is(guard, store.ErrUnreachable) {
		t.Fatalf("guard %v must match %v and exclude %v", guard, want, forbidden)
	}
}
