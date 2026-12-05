package linux

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

func (h *Host) backupRemovalFinals(ctx context.Context, s protocol.DesiredState) error {
	var passErr error
	protectedReserved := backupProtectedRootReserved(s)
	for _, account := range s.Accounts {
		if account.State != protocol.AccountRemoved || valid.Slug(account.Slug) != nil {
			continue
		}
		paths, err := h.removalSnapshotPaths(account, protectedReserved)
		if err == nil && len(paths) != 0 {
			err = h.backupRemovalFinal(ctx, s.Backup, account, paths)
		}
		passErr = firstBackupError(passErr, err)
	}
	return passErr
}

func (h *Host) removalSnapshotPaths(account protocol.Account, protectedReserved bool) ([]string, error) {
	var paths []string
	folder := "/srv/" + account.Slug
	_, owned, err := h.accountFolder(folder, account.GID)
	if err != nil {
		return nil, err
	}
	if owned {
		paths = append(paths, h.path(folder))
	}
	if protectedReserved {
		return paths, nil
	}
	protected := ProtectedRoot + "/" + account.Slug
	stat, err := h.restoreEntry(protected)
	if missingBackupDirectory(err) {
		return paths, nil
	}
	if err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT == unix.S_IFDIR && int64(stat.Gid) == account.GID {
		paths = append(paths, h.path(protected))
	}
	return paths, nil
}

func (h *Host) backupRemovalFinal(ctx context.Context, b *protocol.Backup, account protocol.Account, paths []string) error {
	slug := account.Slug
	done := removalDone(account.GID)
	if record, err := h.readRemovalRecord(slug); err == nil && record == done {
		return nil
	}
	if stopped, err := h.checkRemovalUnits(ctx, slug, false); !stopped {
		return err
	}
	snapshotErr := h.snapshotRemoval(ctx, b, slug, paths)
	_, unitErr := h.checkRemovalUnits(ctx, slug, true)
	failure := firstBackupError(snapshotErr, unitErr)
	record := done
	if failure != nil {
		message := failure.Error()
		if snapshotErr != nil {
			message = backupErrorPrefix(message)
		}
		record = fmt.Sprintf("failed %d %s\n", account.GID, message)
	}
	_, err := h.writeBackupFile(removalRecordPath(slug), []byte(record))
	return errors.Join(failure, err)
}

func (h *Host) snapshotRemoval(ctx context.Context, b *protocol.Backup, slug string, paths []string) error {
	credentials, ok := accountBackupCredentials(b, slug)
	if !ok {
		return errors.New(machine.NoCredentials)
	}
	repo := h.resticCommand(b, credentials, protocol.FilesPrefix(slug), slug)
	if err := repo.ready(ctx); err != nil {
		return err
	}
	// With Litestream stopped, restic takes the entire folder, including
	// the databases and their sidecars. The exit status is the final's result.
	_, err := repo.run(ctx, append([]string{"backup", "--json", "--host", slug}, paths...), nil, 0, 3)
	return err
}

func (h *Host) checkRemovalUnits(ctx context.Context, slug string, afterSnapshot bool) (bool, error) {
	allStopped := true
	var probeErr, activeErr error
	for _, unit := range removalUnits(slug) {
		result, err := h.query(ctx, Command{Name: "systemctl", Args: []string{"is-active", unit}})
		stopped := result.ExitCode != 0
		allStopped = allStopped && stopped && err == nil
		if afterSnapshot && !stopped && err == nil && activeErr == nil {
			activeErr = backupCommandFailure("systemctl is-active", result, nil)
		}
		probeErr = firstBackupError(probeErr, err)
	}
	return allStopped, firstBackupError(activeErr, probeErr)
}
