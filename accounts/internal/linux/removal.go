package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	for _, account := range accounts {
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
	return h.removeAccountResidue(ctx, account, work)
}

func (h *Host) removeAccountResidue(ctx context.Context, account protocol.Account, work *accountApply) error {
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
	if account.ProtectedUID != 0 {
		h.protectedDiagnostic(slug, h.removeProtectedIdentity(ctx, account))
	}
	return nil
}

func (h *Host) removeProtectedIdentity(ctx context.Context, account protocol.Account) error {
	name := "_" + account.Slug
	uid, found, err := h.accountUID(name)
	if err != nil {
		return err
	}
	if found && uid == account.ProtectedUID {
		if _, err := h.run(ctx, "userdel", name); err != nil {
			return err
		}
	}
	var groupMatches bool
	if err := h.groups(func(group string, gid int64, _ []string) {
		groupMatches = groupMatches || (group == name && gid == account.ProtectedUID)
	}); err != nil || !groupMatches {
		return err
	}
	var primaryGroupInUse bool
	if err := h.passwd(func(_ string, _, gid int64, _ string) {
		primaryGroupInUse = primaryGroupInUse || gid == account.ProtectedUID
	}); err != nil || primaryGroupInUse {
		return err
	}
	_, err = h.run(ctx, "groupdel", name)
	return err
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
