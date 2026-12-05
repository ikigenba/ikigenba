package linux

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

type protectedFinalAccount struct {
	slug string
	gid  int64
}

type protectedFinalPrune struct {
	version  int64
	retained map[string]struct{}
}

type protectedFinalRemoval struct {
	slug string
	done chan struct{}
}

// protectedFinalLifecycle is guarded by protectedFinalMu. It keeps cleanup
// results only while an account is in Apply's state or the in-flight Backup.
type protectedFinalLifecycle struct {
	version  int64
	accounts map[string]int64
	backup   []protocol.Account
	pruned   map[protectedFinalAccount]protectedFinalPrune
	removal  *protectedFinalRemoval
}

func protectedFinalOwner(account protocol.Account) protectedFinalAccount {
	return protectedFinalAccount{slug: account.Slug, gid: account.GID}
}

func (h *Host) trackProtectedFinalAccounts(s protocol.DesiredState) {
	current := make(map[string]int64, len(s.Accounts))
	for _, account := range s.Accounts {
		current[account.Slug] = account.GID
	}
	h.protectedFinalMu.Lock()
	defer h.protectedFinalMu.Unlock()
	h.protectedFinals.version = s.Version
	h.protectedFinals.accounts = current
	h.protectedFinals.dropOldPrunes()
}

func (h *Host) trackProtectedFinalBackup(accounts []protocol.Account) {
	h.protectedFinalMu.Lock()
	defer h.protectedFinalMu.Unlock()
	h.protectedFinals.backup = accounts
	if accounts == nil {
		h.protectedFinals.dropOldPrunes()
	}
}

func (l *protectedFinalLifecycle) dropOldPrunes() {
	for owner := range l.pruned {
		if gid, found := l.accounts[owner.slug]; found && gid == owner.gid {
			continue
		}
		if !slices.ContainsFunc(l.backup, func(account protocol.Account) bool {
			return protectedFinalOwner(account) == owner
		}) {
			delete(l.pruned, owner)
		}
	}
}

// recordProtectedFinalPrune runs under protectedFinalMu after cleanup succeeds.
func (h *Host) recordProtectedFinalPrune(version int64, account protocol.Account, programs []protocol.Program) {
	retained := make(map[string]struct{}, len(programs))
	for _, program := range programs {
		retained[program.Name] = struct{}{}
	}
	if h.protectedFinals.pruned == nil {
		h.protectedFinals.pruned = make(map[protectedFinalAccount]protectedFinalPrune)
	}
	h.protectedFinals.pruned[protectedFinalOwner(account)] = protectedFinalPrune{version: version, retained: retained}
}

func (h *Host) removeProtectedBackupRecords(ctx context.Context, version int64, account protocol.Account, work *accountApply) (bool, error) {
	path := protectedBackupDirectory(account.Slug)
	if err := h.backupDirectory(filepath.Dir(path), "", false); err != nil {
		return false, err
	}
	removal := &protectedFinalRemoval{slug: account.Slug, done: make(chan struct{})}
	h.protectedFinalMu.Lock()
	h.protectedFinals.removal = removal
	h.protectedFinalMu.Unlock()
	ok, err := h.removeTreeIfPresent(ctx, path, work)
	h.protectedFinalMu.Lock()
	defer h.protectedFinalMu.Unlock()
	if ok && err == nil {
		h.recordProtectedFinalPrune(version, account, nil)
	}
	h.protectedFinals.removal = nil
	close(removal.done)
	return ok, err
}

func (h *Host) publishProtectedBackupRecords(ctx context.Context, version int64, account protocol.Account, programs []protocol.Program, failure error) error {
	for {
		h.protectedFinalMu.Lock()
		removal := h.protectedFinals.removal
		if removal == nil || removal.slug != account.Slug {
			break
		}
		h.protectedFinalMu.Unlock()
		select {
		case <-removal.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer h.protectedFinalMu.Unlock()

	// A delayed Backup can enter after Apply has already forgotten the old
	// account's cleanup. Its slug no longer identifies the same directory.
	if gid, present := h.protectedFinals.accounts[account.Slug]; version < h.protectedFinals.version && (!present || gid != account.GID) {
		return nil
	}
	prune := h.protectedFinals.pruned[protectedFinalOwner(account)]
	var err error
	for _, program := range programs {
		if _, kept := prune.retained[program.Name]; kept || version >= prune.version {
			err = errors.Join(err, h.writeProtectedBackupRecord(account.Slug, program, failure))
		}
	}
	return err
}
