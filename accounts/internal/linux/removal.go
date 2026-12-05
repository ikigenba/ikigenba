package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func removalUnits(slug string) [2]string {
	return [2]string{AccountSlice(slug), streamInstance(slug)}
}

func (h *Host) unitStopped(ctx context.Context, unit string) (bool, Result, error) {
	out, err := h.env.Execute(ctx, Command{Name: "systemctl", Args: []string{"is-active", unit}})
	stopped := string(out.Stdout) == "inactive\n" || string(out.Stdout) == "failed\n"
	out, err = protectCommandDiagnostic(ctx, out, err)
	if err != nil {
		err = &CommandError{Label: "systemctl is-active", Result: out, Err: err}
	}
	return stopped, out, err
}

func (h *Host) stopRemovalUnits(ctx context.Context, accounts []protocol.Account) error {
	for _, account := range accounts {
		if account.State != protocol.AccountRemoved {
			continue
		}
		for _, unit := range removalUnits(account.Slug) {
			stopped, _, err := h.unitStopped(ctx, unit)
			if err != nil {
				return err
			}
			if !stopped {
				if _, err := h.run(ctx, "systemctl", "stop", unit); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func removalRecordPath(slug string) string { return filepath.Join(BackupDir, "removed", slug) }

func removalDone(gid int64) string { return fmt.Sprintf("done %d\n", gid) }

func (h *Host) readRemovalRecord(slug string) (string, error) {
	path := removalRecordPath(slug)
	if err := h.backupDirectory(filepath.Dir(path), "", false); err != nil {
		return "", err
	}
	data, err := h.readBounded(path)
	return string(data), err
}

func (h *Host) removalPending(account protocol.Account, backup *protocol.Backup) error {
	if !backupReady(backup) {
		return nil
	}
	record, err := h.readRemovalRecord(account.Slug)
	if err == nil && record == removalDone(account.GID) {
		return nil
	}
	prefix := fmt.Sprintf("failed %d ", account.GID)
	if detail, ok := strings.CutPrefix(record, prefix); ok && strings.HasSuffix(detail, "\n") {
		return fmt.Errorf("%s: %w: %s", account.Slug, machine.ErrRemovalPending, strings.TrimSuffix(detail, "\n"))
	}
	return fmt.Errorf("%s: %w", account.Slug, machine.ErrRemovalPending)
}

// Identify foreign folders before a deleted user's files can be reassigned.
func (h *Host) identifyForeignRemovedFolders(accounts []protocol.Account, work *accountApply) error {
	inspectProtected := machine.ProtectedAllowed(accounts) && slices.ContainsFunc(accounts, func(a protocol.Account) bool {
		return a.ProtectedUID != 0
	}) && h.realProtectedDirectory(ProtectedRoot)
	for _, account := range accounts {
		if account.ProtectedUID != 0 && inspectProtected {
			path := filepath.Join(ProtectedRoot, account.Slug)
			if info, err := h.protectedEntry(path); err == nil && info != nil && !protectedFolderOwned(info, account.GID) {
				if work.foreignProtected == nil {
					work.foreignProtected = make(map[string]bool)
				}
				work.foreignProtected[account.Slug] = true
			}
		}
		if account.State != protocol.AccountRemoved {
			continue
		}
		info, owned, err := h.accountFolder(filepath.Join("/srv", account.Slug), account.GID)
		if err != nil {
			return err
		}
		if info != nil && !owned {
			if work.foreignRemovedFolders == nil {
				work.foreignRemovedFolders = make(map[string]bool)
			}
			work.foreignRemovedFolders[account.Slug] = true
		}
	}
	return nil
}

func (h *Host) removedAccounts(ctx context.Context, s protocol.DesiredState, work *accountApply) error {
	for _, account := range s.Accounts {
		if account.State == protocol.AccountRemoved {
			if err := h.removeAccount(ctx, account, s, work); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Host) removeAccount(ctx context.Context, account protocol.Account, s protocol.DesiredState, work *accountApply) error {
	slug := account.Slug
	if account.ProtectedUID != 0 && machine.ProtectedAllowed(s.Accounts) {
		if proceed, err := h.removeProtectedFolder(ctx, account, s.Backup, work); err != nil || !proceed {
			return err
		}
	}
	building := filepath.Join("/srv", "."+slug+".seed")
	removing := filepath.Join("/srv", "."+slug+".remove")
	path := filepath.Join("/srv", slug)
	for _, residue := range []string{building, removing} {
		if ok, err := h.removeTreeIfPresent(ctx, residue, work); err != nil || !ok {
			return err
		}
	}
	_, owned, err := h.accountFolder(path, account.GID)
	if err != nil {
		return err
	}
	if owned {
		if work.foreignRemovedFolders[slug] {
			return hostError(path, fs.ErrExist)
		}
		if pending := h.removalPending(account, s.Backup); pending != nil {
			work.deferError(pending)
			return nil
		}
		if err := os.Rename(h.path(path), h.path(removing)); err != nil {
			return hostError(path, err)
		}
		if !h.removeTree(ctx, removing, work) {
			return nil
		}
	}
	return h.removeAccountResidue(ctx, account, s, work)
}

func (h *Host) removeProtectedFolder(ctx context.Context, account protocol.Account, backup *protocol.Backup, work *accountApply) (bool, error) {
	if !h.realProtectedDirectory(ProtectedRoot) {
		return true, nil
	}
	path := filepath.Join(ProtectedRoot, account.Slug)
	owned := func() (bool, error) {
		info, err := h.protectedEntry(path)
		return !work.foreignProtected[account.Slug] && protectedFolderOwned(info, account.GID), err
	}
	if pending := h.removalPending(account, backup); pending != nil {
		matches, err := owned()
		if matches {
			work.deferError(pending)
		}
		return !matches, err
	}
	stage := filepath.Join(ProtectedRoot, "."+account.Slug+".new")
	removing := filepath.Join(ProtectedRoot, "."+account.Slug+".remove")
	for _, residue := range []string{stage, removing} {
		if ok, err := h.removeTreeIfPresent(ctx, residue, work); err != nil || !ok {
			return false, err
		}
	}
	matches, err := owned()
	if err != nil || !matches {
		return err == nil, err
	}
	if err := os.Rename(h.path(path), h.path(removing)); err != nil {
		return false, hostError(path, err)
	}
	return h.removeTree(ctx, removing, work), nil
}

func (h *Host) removeAccountResidue(ctx context.Context, account protocol.Account, s protocol.DesiredState, work *accountApply) error {
	slug := account.Slug
	exists, err := h.hasAccount(slug)
	if err != nil {
		return err
	}
	if exists {
		if _, err := h.run(ctx, "userdel", slug); err != nil {
			return err
		}
	}
	if err := h.dropGroup(ctx, slug); err != nil {
		return err
	}
	if account.ProtectedUID != 0 && machine.ProtectedAllowed(s.Accounts) {
		if ok, err := h.removeProtectedIdentity(ctx, account, s, work); err != nil || !ok {
			return err
		}
	}
	path := filepath.Join("/srv", slug)
	if err := h.readSafeDirectories(ctx, work); err != nil {
		return err
	}
	for _, directory := range accountSafeDirectories(path) {
		if !work.safeDirectories[directory] {
			continue
		}
		if _, err := h.run(ctx, "git", "config", "--file", h.path(gitConfig), "--fixed-value", "--unset-all", "safe.directory", directory); err != nil {
			return err
		}
		work.safeDirectories[directory] = false
	}
	for _, residue := range []string{
		filepath.Join(BackupDir, slug+".yml"), filepath.Join(BackupDir, slug+".env"),
		filepath.Join(BackupDir, "meta", slug), filepath.Join(BackupDir, "manifest", slug),
		filepath.Join(ResticCache, slug), filepath.Join("/var/spool/mail", slug), removalRecordPath(slug),
	} {
		if ok, err := h.removeTreeIfPresent(ctx, residue, work); err != nil || !ok {
			return err
		}
	}
	return nil
}

func (h *Host) removeProtectedIdentity(ctx context.Context, account protocol.Account, s protocol.DesiredState, work *accountApply) (bool, error) {
	if err := h.dropStaleGroups(ctx, account.Slug, s); err != nil {
		return false, err
	}
	name := "_" + account.Slug
	uid, found, err := h.accountUID(name)
	if err != nil {
		return false, err
	}
	if found && uid == account.ProtectedUID {
		if _, err := h.run(ctx, "userdel", name); err != nil {
			return false, err
		}
	}
	gid, found, err := h.protectedGroupID(name)
	if err != nil {
		return false, err
	}
	if found && gid == account.ProtectedUID {
		if _, err := h.run(ctx, "groupdel", name); err != nil {
			return false, err
		}
	}
	for _, residue := range []string{
		filepath.Join(ProtectedDir, account.Slug),
		filepath.Join(BackupDir, "protected", account.Slug),
	} {
		if err := h.backupDirectory(filepath.Dir(residue), "", false); err != nil {
			return false, err
		}
		if ok, err := h.removeTreeIfPresent(ctx, residue, work); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func (h *Host) removeTreeIfPresent(ctx context.Context, path string, work *accountApply) (bool, error) {
	_, err := os.Lstat(h.path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, hostError(path, err)
	}
	return h.removeTree(ctx, path, work), nil
}

func (h *Host) removeTree(ctx context.Context, path string, work *accountApply) bool {
	if _, err := h.run(ctx, "rm", "-r", "-f", "--one-file-system", "--", h.path(path)); err != nil {
		work.deferError(err)
		return false
	}
	_, err := os.Lstat(h.path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err == nil {
		err = fs.ErrExist
	}
	work.deferError(hostError(path, err))
	return false
}
