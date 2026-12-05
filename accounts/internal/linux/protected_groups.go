package linux

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func (h *Host) ensureProtectedGroups(ctx context.Context, groups []protocol.Group) error {
	for _, desired := range groups {
		var exists, conflict bool
		if err := h.groups(func(name string, gid int64, _ []string) {
			if name == desired.Name {
				exists = true
				conflict = conflict || gid != desired.GID
			} else {
				conflict = conflict || gid == desired.GID
			}
		}); err != nil {
			return err
		}
		if conflict {
			return fmt.Errorf("%s: %w", desired.Name, machine.ErrIdentity)
		}
		if !exists {
			if _, err := h.run(ctx, "groupadd", "--gid", strconv.FormatInt(desired.GID, 10), desired.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Host) reconcileProtectedGroup(ctx context.Context, desired protocol.Group, slug string, users []protocol.User) error {
	active := make(map[string]bool, len(desired.Members))
	listed := make(map[string]bool)
	for _, user := range users {
		if user.Account == slug && (user.State == protocol.UserActive || user.State == protocol.UserLocked) &&
			slices.Contains(desired.Members, user.Name) {
			listed[user.Name] = true
		}
	}
	if err := h.passwd(func(name string, _, _ int64, _ string) {
		if listed[name] {
			active[name] = true
		}
	}); err != nil {
		return err
	}
	current := make(map[string]bool)
	if err := h.groups(func(name string, _ int64, members []string) {
		if name == desired.Name {
			for _, member := range members {
				if member != "" {
					current[member] = true
				}
			}
		}
	}); err != nil {
		return err
	}
	for _, member := range slices.Sorted(maps.Keys(active)) {
		if !current[member] {
			if _, err := h.run(ctx, "gpasswd", "--add", member, desired.Name); err != nil {
				return err
			}
		}
	}
	for _, member := range slices.Sorted(maps.Keys(current)) {
		if !active[member] {
			if _, err := h.run(ctx, "gpasswd", "--delete", member, desired.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Host) dropStaleGroups(ctx context.Context, slug string, s protocol.DesiredState) error {
	var stale []string
	var readErr error
	err := h.groups(func(name string, gid int64, _ []string) {
		if readErr != nil || !groupOfSlug(name, slug) ||
			slices.ContainsFunc(s.Users, func(user protocol.User) bool { return user.Name == name }) {
			return
		}
		for _, account := range s.Accounts {
			if slices.ContainsFunc(account.Groups, func(group protocol.Group) bool { return group.Name == name }) {
				return
			}
		}
		index, found := slices.BinarySearch(stale, name)
		if found || index == protocol.MaxGroups {
			return
		}
		var primary bool
		readErr = h.passwd(func(_ string, _, primaryGID int64, _ string) {
			primary = primary || primaryGID == gid
		})
		if readErr != nil || primary {
			return
		}
		if len(stale) == protocol.MaxGroups {
			stale = stale[:len(stale)-1]
		}
		stale = slices.Insert(stale, index, name)
	})
	if err != nil {
		return err
	}
	if readErr != nil {
		return readErr
	}
	for _, name := range stale {
		if _, err := h.run(ctx, "groupdel", name); err != nil {
			return err
		}
	}
	return nil
}

func groupOfSlug(group, slug string) bool {
	suffix, ok := strings.CutPrefix(group, slug+"_")
	return ok && suffix != ""
}
