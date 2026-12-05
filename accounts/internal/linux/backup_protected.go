package linux

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

func protectedBackupRecord(slug, data string) string {
	return BackupDir + "/protected/" + slug + "/" + data
}

func (h *Host) readProtectedBackupRecord(slug, data string) (string, error) {
	record := protectedBackupRecord(slug, data)
	if err := h.backupDirectory(filepath.Dir(record), "", false); err != nil {
		return "", err
	}
	value, err := h.readBounded(record)
	return string(value), err
}

func (h *Host) backupProtectedFinals(ctx context.Context, s protocol.DesiredState, accounts []protocol.Account) error {
	if !machine.ProtectedAllowed(s.Accounts) {
		return nil
	}
	var passErr error
	for _, account := range accounts {
		credentials, ok := accountBackupCredentials(s.Backup, account.Slug)
		if !ok || account.ProtectedUID == 0 {
			continue
		}
		for _, program := range account.Programs {
			if program.State != protocol.ProgramRemoving || program.Discard || valid.ProgramName(program.Data) != nil ||
				slices.ContainsFunc(account.Programs, func(other protocol.Program) bool {
					return other.State != protocol.ProgramRemoving && other.Data == program.Data
				}) {
				continue
			}
			path := ProtectedRoot + "/" + account.Slug + "/data/" + program.Data
			stat, err := h.restoreEntry(path)
			switch {
			case err == nil && stat.Mode&unix.S_IFMT == unix.S_IFDIR:
				err = h.backupProtectedFinal(ctx, s, account, credentials, program, path)
			case missingBackupDirectory(err):
				err = nil
			}
			passErr = firstBackupError(passErr, err)
		}
	}
	return passErr
}

func (h *Host) backupProtectedFinal(ctx context.Context, s protocol.DesiredState, account protocol.Account, c protocol.Credentials, program protocol.Program, path string) error {
	record := protectedBackupRecord(account.Slug, program.Data)
	done := fmt.Sprintf("done %d\n", program.Generation)
	failed := fmt.Sprintf("failed %d ", program.Generation)
	current, err := h.readProtectedBackupRecord(account.Slug, program.Data)
	if err == nil && (current == done || strings.HasPrefix(current, failed)) {
		return nil
	}
	failure := h.snapshotProtectedFinal(ctx, s, account, c, path)
	if failure != nil {
		done = failed + strings.NewReplacer("\r", " ", "\n", " ").Replace(backupErrorPrefix(failure.Error())) + "\n"
	}
	_, err = h.writeBackupFile(record, []byte(done))
	return errors.Join(failure, err)
}

func (h *Host) snapshotProtectedFinal(ctx context.Context, s protocol.DesiredState, account protocol.Account, c protocol.Credentials, path string) error {
	unit := streamInstance(account.Slug)
	result, err := h.run(ctx, "systemctl", "stop", unit)
	stopErr := streamCommandFailure("systemctl stop", result, err)
	markBackupPassActivity(ctx, account.Slug, stopErr)
	if stopErr != nil {
		return stopErr
	}
	if err := h.checkProtectedStreamStopped(ctx, account.Slug, unit); err != nil {
		return err
	}
	repo := h.resticCommand(s.Backup, c, protocol.FilesPrefix(account.Slug), account.Slug)
	repo.prepare = func(args []string) ([]string, error) {
		prepared, err := h.prepareAccountRestic(ctx, s, account, args, nil, path)
		if errors.Is(err, errResticWalkUnavailable) {
			return nil, errors.New(machine.WalkUnrecorded)
		}
		return prepared, err
	}
	if err = repo.ready(ctx); err == nil {
		_, _, err = repo.snapshot(ctx, account.Slug, nil, false)
	}
	return firstBackupError(err, h.checkProtectedStreamStopped(ctx, account.Slug, unit))
}

func (h *Host) checkProtectedStreamStopped(ctx context.Context, slug, unit string) error {
	result, err := h.query(ctx, Command{Name: "systemctl", Args: []string{"is-active", unit}})
	if err != nil {
		failure := streamCommandFailure("systemctl is-active", result, err)
		markBackupPassActivity(ctx, slug, failure)
		return failure
	}
	if result.ExitCode == 0 {
		return backupCommandFailure("systemctl is-active", result, nil)
	}
	return nil
}
