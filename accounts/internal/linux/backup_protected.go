package linux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

func protectedBackupDirectory(slug string) string {
	return BackupDir + "/data-final/" + slug
}

func (h *Host) readProtectedBackupRecord(slug, program string) string {
	record := filepath.Join(protectedBackupDirectory(slug), program)
	if err := h.backupDirectory(filepath.Dir(record), "", false); err != nil {
		return ""
	}
	value, _ := h.readBoundedStateFile(record, true)
	return string(value)
}

func (h *Host) backupProtectedFinals(ctx context.Context, s protocol.DesiredState, accounts []protocol.Account) error {
	var passErr error
	for _, account := range accounts {
		credentials, ok := accountBackupCredentials(s.Backup, account.Slug)
		if !ok || account.ProtectedUID == 0 {
			continue
		}
		pending := h.pendingProtectedFinals(account)
		for _, data := range pending.order {
			err := h.backupProtectedFinal(ctx, s, account, credentials, data, pending.programs[data])
			passErr = firstBackupError(passErr, err)
		}
	}
	return passErr
}

type protectedFinals struct {
	order    []string
	programs map[string][]protocol.Program
}

func (h *Host) pendingProtectedFinals(account protocol.Account) protectedFinals {
	pending := protectedFinals{programs: make(map[string][]protocol.Program)}
	for _, program := range account.Programs {
		if valid.ProgramName(program.Name) != nil || valid.ProgramName(program.Data) != nil ||
			!machine.ReleasesProtectedData(account, program) {
			continue
		}
		current := h.readProtectedBackupRecord(account.Slug, program.Name)
		if current == removalDone(program.Generation) || strings.HasPrefix(current, protectedFinalFailed(program.Generation)) {
			continue
		}
		if len(pending.programs[program.Data]) == 0 {
			pending.order = append(pending.order, program.Data)
		}
		pending.programs[program.Data] = append(pending.programs[program.Data], program)
	}
	return pending
}

func (h *Host) backupProtectedFinal(ctx context.Context, s protocol.DesiredState, account protocol.Account, c protocol.Credentials, data string, programs []protocol.Program) error {
	path := filepath.Join(ProtectedRoot, account.Slug, "data", data)
	stat, err := h.restoreEntry(path)
	if missingBackupDirectory(err) {
		return nil
	}
	if err != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return err
	}
	failure := h.snapshotProtectedFinal(ctx, s, account, c, path)
	return errors.Join(failure, h.publishProtectedBackupRecords(ctx, s.Version, account, programs, failure))
}

func protectedFinalFailed(generation int64) string {
	return fmt.Sprintf("failed %d ", generation)
}

func (h *Host) writeProtectedBackupRecord(slug string, program protocol.Program, failure error) error {
	record := filepath.Join(protectedBackupDirectory(slug), program.Name)
	outcome := removalDone(program.Generation)
	if failure != nil {
		outcome = protectedFinalFailed(program.Generation) + strings.NewReplacer("\r", " ", "\n", " ").Replace(backupErrorPrefix(failure.Error())) + "\n"
	}
	_, err := h.writeBackupFile(record, []byte(outcome))
	return err
}

func (h *Host) pruneProtectedBackupRecords(version int64, account protocol.Account) error {
	h.protectedFinalMu.Lock()
	defer h.protectedFinalMu.Unlock()
	path := protectedBackupDirectory(account.Slug)
	if err := h.sweepProtectedBackupRecords(path, account.Programs); err != nil {
		return err
	}
	h.recordProtectedFinalPrune(version, account, account.Programs)
	return nil
}

func (h *Host) sweepProtectedBackupRecords(path string, programs []protocol.Program) error {
	if err := h.backupDirectory(path, "", false); err != nil {
		return err
	}
	dir, err := openBackupDirectory(unix.AT_FDCWD, h.path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return hostError(path, err)
	}
	defer func() { _ = dir.Close() }()
	for {
		entries, err := dir.ReadDir(ReadBatch)
		for _, entry := range entries {
			if entry.IsDir() || slices.ContainsFunc(programs, func(program protocol.Program) bool {
				return program.Name == entry.Name()
			}) {
				continue
			}
			if err := unix.Unlinkat(int(dir.Fd()), entry.Name(), 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return hostError(filepath.Join(path, entry.Name()), err)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return hostError(path, err)
		}
	}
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
