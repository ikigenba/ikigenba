package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// MaxHandGroups is the limit on manually created groups in one account.
const MaxHandGroups = 20

// Protected group and program guards.
var (
	ErrTooManyGroups   = fmt.Errorf("account group limit reached: %w", ErrConflict)
	ErrTooManyPrograms = fmt.Errorf("account program limit reached: %w", ErrConflict)
	ErrProgramGroup    = fmt.Errorf("group belongs to a program: %w", ErrConflict)
	ErrProgramRemoving = fmt.Errorf("program is being removed: %w", ErrConflict)
	ErrDataChange      = fmt.Errorf("cannot change the program's data name: %w", ErrConflict)
	ErrBackupUnhealthy = fmt.Errorf("account backup is unhealthy: %w", ErrConflict)
	ErrNoGroup         = fmt.Errorf("group not found in account: %w", ErrNotFound)
)

// Group records an account's group and its membership.
type Group struct {
	Name, Account string
	GID           int64
	Program       bool
	Members       []string
}

const groupSelect = "SELECT name, account, gid, program FROM protected_groups"

func scanGroup(r scanner) (g Group, err error) {
	err = r.Scan(&g.Name, &g.Account, &g.GID, &g.Program)
	return g, err
}

func loadGroups(q query, account string, desired bool) ([]Group, error) {
	groups, err := collect(q, scanGroup, groupSelect+" WHERE account = ? ORDER BY name", account)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		if err := loadMembers(q, &groups[i], desired); err != nil {
			return nil, err
		}
	}
	return groups, nil
}

func loadMembers(q query, g *Group, desired bool) error {
	stmt := "SELECT user_name FROM protected_members WHERE group_name = ?"
	args := []any{g.Name}
	if desired {
		stmt += " AND EXISTS (SELECT 1 FROM ssh_users WHERE name = user_name AND state <> ?)"
		args = append(args, UserRemoving)
	}
	var err error
	g.Members, err = collect(q, scanString, stmt+" ORDER BY user_name", args...)
	return err
}

// Groups lists an account's groups, including their members.
func (s *recordReader) Groups(ctx context.Context, account string) ([]Group, error) {
	return read(ctx, s, account != "", func(q query) ([]Group, error) {
		if _, err := getAccount(q, account); err != nil {
			return nil, err
		}
		return loadGroups(q, account, false)
	})
}

// GroupsAs lists the groups of an active user's own account.
func (s *Store) GroupsAs(ctx context.Context, actor string) ([]Group, error) {
	return read(ctx, &s.recordReader, actor != "", func(q query) ([]Group, error) {
		u, err := readActor(q, actor, false)
		if err != nil {
			return nil, err
		}
		return loadGroups(q, u.Account, false)
	})
}

func insertGroup(q query, name, account string, program bool) (Group, error) {
	gid, err := allocate(q, "uid_gid", FirstID)
	if err != nil {
		return Group{}, err
	}
	g := Group{Name: name, Account: account, GID: gid, Program: program, Members: []string{}}
	return g, q.exec("INSERT INTO protected_groups (name, account, gid, program) VALUES (?, ?, ?, ?)",
		g.Name, g.Account, g.GID, g.Program)
}

// CreateGroupAs creates a manual group in an active admin's account.
func (s *Store) CreateGroupAs(ctx context.Context, actor, short string) (Group, error) {
	return s.createGroupAs(ctx, actor, "", short)
}

// CreateGroupInAs also requires the account implied by a box call's full group name.
func (s *Store) CreateGroupInAs(ctx context.Context, actor, account, short string) (Group, error) {
	return s.createGroupAs(ctx, actor, account, short)
}

func (s *Store) createGroupAs(ctx context.Context, actor, account, short string) (Group, error) {
	return write(ctx, s, actor != "" && valid.Short(short) == nil, func(w *writing) (Group, error) {
		u, err := readActor(w.query, actor, true)
		if err != nil {
			return Group{}, err
		}
		if account != "" && account != u.Account {
			return Group{}, ErrNoGroup
		}
		name, err := valid.GroupName(u.Account, short)
		if err != nil {
			return Group{}, ErrUnreachable
		}
		if err := claimName(w.query, name); err != nil {
			return Group{}, err
		}
		var count int
		if err := w.row("SELECT count(*) FROM protected_groups WHERE account = ? AND program = 0", u.Account).Scan(&count); err != nil {
			return Group{}, err
		}
		if count >= MaxHandGroups {
			return Group{}, ErrTooManyGroups
		}
		g, err := insertGroup(w.query, name, u.Account, false)
		if err != nil {
			return Group{}, err
		}
		return g, bumpAccount(w, u.Account)
	})
}

func getGroup(q query, account, name string) (Group, error) {
	g, err := scanGroup(q.row(groupSelect+" WHERE account = ? AND name = ?", account, name))
	if errors.Is(err, sql.ErrNoRows) {
		return Group{}, ErrNoGroup
	}
	if err != nil {
		return Group{}, err
	}
	err = loadMembers(q, &g, false)
	return g, err
}

func deleteProtectedGroup(q query, name string) error {
	if err := q.exec("DELETE FROM protected_groups WHERE name = ?", name); err != nil {
		return err
	}
	return q.exec("DELETE FROM names WHERE name = ?", name)
}

func bumpAccount(w *writing, account string) error {
	var h Host
	if err := w.row(`SELECT h.name, h.seq, h.operation, h.version
		FROM hosts h JOIN accounts a ON a.host = h.name WHERE a.slug = ?`, account).
		Scan(&h.Name, &h.Seq, &h.Operation, &h.Version); err != nil {
		return err
	}
	_, err := w.bumpPublishedAccounts(h)
	return err
}

// bumpPublishedAccounts changes the version only if Desired includes the
// host's accounts. Admission publishes withheld changes with its own bump.
func (w *writing) bumpPublishedAccounts(h Host) (int64, error) {
	withheld, _, err := replacementState(w.query, h)
	if err != nil || withheld {
		return h.Version, err
	}
	return w.bump(h.Name)
}

// DeleteGroupAs deletes a manual group in an active admin's account.
func (s *Store) DeleteGroupAs(ctx context.Context, actor, name string) (Group, error) {
	return write(ctx, s, actor != "", func(w *writing) (Group, error) {
		u, err := readActor(w.query, actor, true)
		if err != nil {
			return Group{}, err
		}
		g, err := getGroup(w.query, u.Account, name)
		if err != nil {
			return Group{}, err
		}
		if g.Program {
			return Group{}, ErrProgramGroup
		}
		if err := deleteProtectedGroup(w.query, name); err != nil {
			return Group{}, err
		}
		return g, bumpAccount(w, u.Account)
	})
}

// AddGroupMemberAs adds a user to a group in an active admin's account.
func (s *Store) AddGroupMemberAs(ctx context.Context, actor, group, user string) (Group, error) {
	g, _, err := s.AddGroupMemberChangeAs(ctx, actor, group, user)
	return g, err
}

// RemoveGroupMemberAs removes a user from a group in an active admin's account.
func (s *Store) RemoveGroupMemberAs(ctx context.Context, actor, group, user string) (Group, error) {
	g, _, err := s.RemoveGroupMemberChangeAs(ctx, actor, group, user)
	return g, err
}

// AddGroupMemberChangeAs also reports whether the transaction changed membership.
func (s *Store) AddGroupMemberChangeAs(ctx context.Context, actor, group, user string) (Group, bool, error) {
	return s.changeGroupMembership(ctx, actor, group, user, true)
}

// RemoveGroupMemberChangeAs also reports whether the transaction changed membership.
func (s *Store) RemoveGroupMemberChangeAs(ctx context.Context, actor, group, user string) (Group, bool, error) {
	return s.changeGroupMembership(ctx, actor, group, user, false)
}

type groupChange struct {
	group   Group
	changed bool
}

func (s *Store) changeGroupMembership(ctx context.Context, actor, group, user string, add bool) (Group, bool, error) {
	out, err := write(ctx, s, actor != "", func(w *writing) (groupChange, error) {
		u, err := readActor(w.query, actor, true)
		if err != nil {
			return groupChange{}, err
		}
		g, err := getGroup(w.query, u.Account, group)
		if err != nil {
			return groupChange{}, err
		}
		var state string
		err = w.row("SELECT state FROM ssh_users WHERE account = ? AND name = ?", u.Account, user).Scan(&state)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return groupChange{}, ErrNoUser
		case err != nil:
			return groupChange{}, err
		case add && state == UserRemoving:
			return groupChange{}, ErrUserRemoving
		}
		index, held := slices.BinarySearch(g.Members, user)
		if held == add {
			return groupChange{group: g}, nil
		}
		if err := applyGroupMembership(w.query, &g, user, index, add); err != nil {
			return groupChange{}, err
		}
		out := groupChange{group: g, changed: true}
		if state == UserRemoving {
			// Desired already omits this member.
			return out, nil
		}
		return out, bumpAccount(w, u.Account)
	})
	return out.group, out.changed, err
}

func applyGroupMembership(q query, g *Group, user string, index int, add bool) error {
	if add {
		g.Members = slices.Insert(g.Members, index, user)
		return q.exec("INSERT INTO protected_members (group_name, user_name) VALUES (?, ?)", g.Name, user)
	}
	g.Members = slices.Delete(g.Members, index, index+1)
	return q.exec("DELETE FROM protected_members WHERE group_name = ? AND user_name = ?", g.Name, user)
}
