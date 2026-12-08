package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// R-VKBB-PLFN
var _ struct {
	Account, Host     string
	GID, ProtectedUID int64
} = store.Protection{}

// R-VLJ8-3D6C
var _ interface {
	ProtectionAs(context.Context, string) (store.Protection, error)
} = (*store.Store)(nil)

// R-VP6X-8OEF
func TestProtectionAsOnFreshDatabase(t *testing.T) {
	_, s, _ := fixture(t)
	for _, actor := range []string{"daffy", "bugs"} {
		observe(s.ProtectionAs(ctx, actor)).assertZero(t, store.ErrNotActive)
	}
}

// R-VMR4-H4X1
func TestProtectionAsReadsTheActiveMembersAccountWithoutAllocating(t *testing.T) {
	d, s, _ := fixture(t)
	h := readyHost(t, s)
	a, op := place(t, s, "acme", h.Name)
	u := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))

	want := store.Protection{Account: "acme", Host: "host01", GID: 20000, ProtectedUID: 20001}
	eq(t, value(t, result(s.ProtectionAs(ctx, u.Name))), want)
	checkErr(t, s.Fail(ctx, op.ID, "placement failed"), nil)
	eq(t, value(t, result(s.Account(ctx, a.Slug))).State, store.AccountFailed)
	eq(t, value(t, result(s.ProtectionAs(ctx, u.Name))), want)

	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE accounts SET state = ? WHERE slug = ?", store.AccountActive, a.Slug)
		return err
	}), nil)
	_, _, err := s.SetAdmin(ctx, a.Slug, u.Name, true)
	checkErr(t, err, nil)
	eq(t, value(t, result(s.ProtectionAs(ctx, u.Name))), want)
	eq(t, value(t, result(s.Desired(ctx, h.Name))).Accounts[0].ProtectedUID, want.ProtectedUID)

	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE accounts SET protected_uid = 0 WHERE slug = ?", a.Slug)
		return err
	}), nil)
	want.ProtectedUID = 0
	before := value(t, result(s.Host(ctx, h.Name)))
	eq(t, value(t, result(s.ProtectionAs(ctx, u.Name))), want)
	eq(t, value(t, result(s.Host(ctx, h.Name))), before)
	next := value(t, result(s.AddUser(ctx, a.Slug, "next", firstKey, caller)))
	eq(t, next.UID, u.UID+1)
	want.ProtectedUID = value(t, result(s.Desired(ctx, h.Name))).Accounts[0].ProtectedUID
	eq(t, want.ProtectedUID, next.UID+1)
	eq(t, value(t, result(s.ProtectionAs(ctx, u.Name))), want)

	long := seedEarlierAccount(t, d, h, strings.Repeat("a", valid.MaxNewSlug+1), want.ProtectedUID+1)
	legacy := seedEarlierUser(t, d, long, "legacy", long.GID+1)
	legacyProtection := store.Protection{Account: long.Slug, Host: h.Name, GID: long.GID}
	eq(t, value(t, result(s.ProtectionAs(ctx, legacy.Name))), legacyProtection)
	value(t, result(s.Desired(ctx, h.Name)))
	eq(t, value(t, result(s.ProtectionAs(ctx, legacy.Name))), legacyProtection)
}

// R-VNZ0-UWNQ
func TestProtectionAsRequiresAnActiveUserAndAnAccountThatIsStaying(t *testing.T) {
	d, s, _ := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	actor := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	observe(s.ProtectionAs(ctx, "missing")).assertZero(t, store.ErrNotActive)
	for _, state := range []string{store.UserLocked, store.UserRemoving, store.UserActive} {
		checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
			if state == store.UserActive {
				if _, err := tx.ExecContext(ctx, "UPDATE accounts SET state = ? WHERE slug = ?", store.AccountRemoving, a.Slug); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx, "UPDATE ssh_users SET state = ? WHERE name = ?", state, actor.Name)
			return err
		}), nil)
		before := value(t, result(s.Desired(ctx, h.Name)))
		observe(s.ProtectionAs(ctx, actor.Name)).assertZero(t, store.ErrNotActive)
		eq(t, value(t, result(s.Desired(ctx, h.Name))), before)
	}
}

// R-VQET-MG54
func TestProtectionAsGivesDatabaseFailurePrecedence(t *testing.T) {
	d, s, _ := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	u := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	_, _, err := s.SetAdmin(ctx, a.Slug, u.Name, true)
	checkErr(t, err, nil)
	before := value(t, result(s.Desired(ctx, h.Name)))

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, actor := range []string{u.Name, "missing", ""} {
		observe(s.ProtectionAs(cancelled, actor)).assertZero(t, store.ErrUnreachable)
	}
	d.SetFailing(true)
	for _, actor := range []string{u.Name, "missing", ""} {
		observe(s.ProtectionAs(ctx, actor)).assertZero(t, store.ErrUnreachable)
	}
	d.SetFailing(false)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), before)
	eq(t, value(t, result(s.ProtectionAs(ctx, u.Name))).ProtectedUID, before.Accounts[0].ProtectedUID)
	checkErr(t, d.Close(), nil)
	for _, actor := range []string{u.Name, "missing", ""} {
		observe(s.ProtectionAs(ctx, actor)).assertZero(t, store.ErrUnreachable)
	}
}

// R-9IPT-7IJ3 R-VGNM-KA7K
func TestProtectedUIDsShareTheUIDAndGIDCounter(t *testing.T) {
	d, s, now, reopen := protectedFixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	u := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	b := activeAccount(t, s, "bugs", h.Name)
	s = reopen(d)
	got := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, []int64{a.GID, got.Accounts[0].ProtectedUID, u.UID, b.GID, got.Accounts[1].ProtectedUID},
		[]int64{store.FirstID, store.FirstID + 1, store.FirstID + 2, store.FirstID + 3, store.FirstID + 4})
	observe(s.ActiveUserByUID(ctx, h.Name, got.Accounts[0].ProtectedUID)).assertZero(t, store.ErrNotFound)
	value(t, result(s.Lock(ctx, a.Slug, u.Name)))
	u = value(t, result(s.Delete(ctx, a.Slug, u.Name)))
	value(t, result(s.RecordReport(ctx, h.Name, protocol.Report{Applied: u.Version}, *now)))
	next := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
	eq(t, next.UID, int64(store.FirstID+5))
}

// R-VJ3F-BTOY
func TestProtectedUIDsDoNotCountTowardTheUserCap(t *testing.T) {
	for _, lastByInvite := range []bool{false, true} {
		t.Run(fmt.Sprintf("last-by-invite-%t", lastByInvite), func(t *testing.T) {
			_, s, _ := fixture(t)
			h := readyHost(t, s)
			a := activeAccount(t, s, "acme", h.Name)
			b := activeAccount(t, s, "bugs", h.Name)
			for i := range valid.MaxUsersPerHost - 1 {
				value(t, result(s.AddUser(ctx, a.Slug, fmt.Sprintf("user-%05d", i), firstKey, caller)))
			}
			_, token, err := s.CreateInvite(ctx, b.Slug, false, caller)
			checkErr(t, err, nil)
			if lastByInvite {
				_, _, err = s.Enroll(ctx, token, "last-user", firstKey)
				checkErr(t, err, nil)
				_, token, err = s.CreateInvite(ctx, b.Slug, false, caller)
				checkErr(t, err, nil)
			} else {
				value(t, result(s.AddUser(ctx, b.Slug, "last-user", firstKey, caller)))
			}
			observe(s.AddUser(ctx, b.Slug, "overflow", firstKey, caller)).assertZero(t, store.ErrAccountFull)
			observe2(s.Enroll(ctx, token, "overflow", firstKey)).assertZero(t, store.ErrAccountFull)
		})
	}
}
