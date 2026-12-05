package linux

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

var (
	errBackupSummary         = errors.New("no valid snapshot summary")
	errResticWalkUnavailable = errors.New("restic walk unavailable")
	errResticFinalNotSynced  = errors.New("restic final not synced")
)

type backupRestic struct {
	h           *Host
	repo        string
	cache       string
	account     string
	env         []string
	restoreOnly bool
	prepare     func([]string) ([]string, error)
}

type backupPassActivityKey struct{}

type backupPassActivity map[string]error

func markBackupPassActivity(ctx context.Context, slug string, err error) {
	activity, _ := ctx.Value(backupPassActivityKey{}).(backupPassActivity)
	if activity != nil {
		activity[slug] = firstBackupError(activity[slug], err)
	}
}

func (h *Host) resticCommand(b *protocol.Backup, c protocol.Credentials, prefix, cacheName string) backupRestic {
	cache := ResticCache + "/" + cacheName
	return backupRestic{
		h: h, repo: "s3:s3." + b.Region + ".amazonaws.com/" + b.Bucket + "/" + strings.TrimRight(prefix, "/"), cache: cache, account: cacheName,
		env: append(backupAWSEnv(c), "AWS_DEFAULT_REGION="+b.Region, "RESTIC_CACHE_DIR="+h.path(cache)),
	}
}

func (r backupRestic) command(args []string, stdout io.Writer) Command {
	if stdout == nil {
		stdout = io.Discard
	}
	return Command{
		Name: r.h.path(ResticPath), Args: append([]string{"-r", r.repo, "--insecure-no-password"}, args...),
		Stdout: stdout, Env: r.env,
	}
}

func (r backupRestic) run(ctx context.Context, args []string, stdout io.Writer, allowed ...int) (Result, error) {
	if err := r.h.lockedBackupRepos[r.repo]; !r.restoreOnly && err != nil {
		return Result{}, err
	}
	if err := r.h.privateBackupDir(r.cache); err != nil {
		err = hostError(r.cache, err)
		markBackupPassActivity(ctx, r.account, err)
		return Result{}, err
	}
	prepared, err := r.prepareArgs(args)
	if err != nil {
		return Result{}, err
	}
	markBackupPassActivity(ctx, r.account, nil)
	result, err := r.h.query(ctx, r.command(prepared, stdout), allowed...)
	if err == nil {
		return result, nil
	}
	var failed *CommandError
	_ = errors.As(err, &failed)
	failure := backupCommandFailure("restic "+args[0], result, failed.Err)
	if !r.restoreOnly && result.ExitCode == 11 && failed.Err == nil {
		if unlock, err := r.prepareArgs([]string{"unlock"}); err == nil {
			_, _ = r.h.query(ctx, r.command(unlock, nil))
		}
		r.h.lockedBackupRepos[r.repo] = errors.New(backupErrorPrefix(failure.Error()))
	}
	return result, failure
}

func (r backupRestic) prepareArgs(args []string) ([]string, error) {
	if r.prepare == nil {
		return args, nil
	}
	return r.prepare(args)
}

func (r backupRestic) ready(ctx context.Context) error {
	result, err := r.run(ctx, []string{"cat", "config"}, nil, 0, 10)
	if err == nil && result.ExitCode == 10 {
		_, err = r.run(ctx, []string{"init"}, nil, 0)
	}
	return err
}

func (r backupRestic) snapshot(ctx context.Context, host string, args []string, timestampRequired bool) (at time.Time, partial error, fatal error) {
	arguments := append([]string{"backup", "--json", "--host", host}, args...)
	var validSummary bool
	writer := lineWriter{limit: MaxJournalLine, emit: func(line []byte) {
		var row struct {
			Type string          `json:"message_type"`
			ID   string          `json:"snapshot_id"`
			End  json.RawMessage `json:"backup_end"`
		}
		if json.Unmarshal(line, &row) != nil || row.Type != "summary" || row.ID == "" {
			return
		}
		validSummary = true
		if !timestampRequired {
			return
		}
		var end string
		if json.Unmarshal(row.End, &end) != nil {
			validSummary = false
			return
		}
		var err error
		at, err = time.Parse(time.RFC3339Nano, end)
		validSummary = err == nil
	}}
	result, err := r.run(ctx, arguments, &writer, 0, 3)
	if err != nil {
		return time.Time{}, nil, err
	}
	writer.finish()
	if !validSummary {
		return time.Time{}, nil, backupCommandFailure("restic backup", result, errBackupSummary)
	}
	if result.ExitCode == 3 {
		partial = backupCommandFailure("restic backup", result, nil)
	}
	return at, partial, nil
}

func (r backupRestic) forget(ctx context.Context, name string, s protocol.Settings) error {
	args := []string{"forget", "--host", name, "--group-by", "host",
		"--keep-hourly", strconv.Itoa(s.Hourly), "--keep-daily", strconv.Itoa(s.Daily)}
	if s.Weekly > 0 {
		args = append(args, "--keep-weekly", strconv.Itoa(s.Weekly))
	}
	if s.Monthly > 0 {
		args = append(args, "--keep-monthly", strconv.Itoa(s.Monthly))
	}
	_, err := r.run(ctx, append(args, "--prune"), nil, 0)
	return err
}

func (r backupRestic) snapshots(ctx context.Context, slug string) ([]int64, error) {
	snapshots := make([]int64, 0, protocol.MaxSnapshots)
	writer := newBackupJSONArray([]string{"time"}, func(row map[string]string) {
		at, err := time.Parse(time.RFC3339Nano, row["time"])
		if err != nil {
			return
		}
		second := at.Unix()
		i, _ := slices.BinarySearchFunc(snapshots, second, func(a, b int64) int { return cmp.Compare(b, a) })
		if i < protocol.MaxSnapshots {
			if len(snapshots) == protocol.MaxSnapshots {
				snapshots = snapshots[:len(snapshots)-1]
			}
			snapshots = slices.Insert(snapshots, i, second)
		}
	})
	_, err := r.run(ctx, []string{"snapshots", "--host", slug, "--json"}, writer, 0)
	writer.finish()
	return snapshots, err
}

func backupDue(last, now time.Time, count int, unit time.Duration) bool {
	if last.IsZero() {
		return true
	}
	elapsed := now.Sub(last)
	return elapsed >= 0 && int64(elapsed/unit) >= int64(count)
}

func backupCheckDue(facts backupAccountFacts, now time.Time, settings protocol.Settings) bool {
	return settings.CheckDays > 0 && backupDue(facts.Checked, now, settings.CheckDays, 24*time.Hour)
}

// Backup takes due restic snapshots and checks, or executes a requested restore.
func (h *Host) Backup(ctx context.Context, s protocol.DesiredState) (result error) {
	h.trackProtectedFinalBackup(s.Accounts)
	defer h.trackProtectedFinalBackup(nil)
	ctx, pruneErr := h.beginBackupFacts(ctx, s)
	b := s.Backup
	dirErr := h.privateBackupDir(BackupDir)
	cacheErr := h.privateBackupDir(ResticCache)
	if b != nil && dirErr == nil {
		pruneErr = errors.Join(pruneErr, h.prunePartialRestores(s))
	}
	if !backupReady(b) {
		if b != nil && b.Restore == nil {
			_ = h.clearWholeRestores()
		}
		return nil
	}
	ctx = withBackupDiagnosticRedactor(ctx, b)
	installErr := h.ensureRestic(ctx)
	h.lockedBackupRepos = make(map[string]error)
	defer func() { h.lockedBackupRepos = nil }()
	passErr := firstBackupError(pruneErr, firstBackupError(dirErr, cacheErr))
	if dirErr == nil {
		passErr = firstBackupError(passErr, h.updateHostBackup(func(facts *backupHostFacts) {
			facts.ResticInstallError = h.resticInstall.reportError("")
		}))
	}
	if b.Restore != nil {
		// The restore owns the disk until the state clears it, including
		// when that state also names accounts awaiting a removal final.
		if blocked := firstBackupError(installErr, firstBackupError(dirErr, cacheErr)); blocked != nil {
			return firstBackupError(blocked, passErr)
		}
		return firstBackupError(passErr, h.backupWholeRestore(ctx, s))
	}
	cleanupErr := h.clearWholeRestores()
	if installErr != nil {
		return firstBackupError(installErr, firstBackupError(passErr, cleanupErr))
	}
	accounts := backupActiveAccounts(s)
	activity := make(backupPassActivity, len(accounts))
	ctx = context.WithValue(ctx, backupPassActivityKey{}, activity)
	defer func() {
		for _, account := range accounts {
			if err, attempted := activity[account.Slug]; attempted {
				result = firstBackupError(result, h.recordBackupPassError(ctx, account.Slug, false, err))
			}
		}
	}()
	finals, finalErr := h.backupFinals(ctx, s)
	passErr = firstBackupError(finalErr, firstBackupError(passErr, cleanupErr))
	passErr = firstBackupError(passErr, h.backupRemovalFinals(ctx, s))
	for _, account := range accounts {
		slug := account.Slug
		creds, ok := accountBackupCredentials(b, slug)
		if !ok || finals.Accounts[slug] {
			continue
		}
		facts, walk, _ := h.accountBackupForPass(ctx, account)
		if walk == walkNotAttempted {
			continue
		}
		now := h.env.Now()
		snapshot := backupDue(facts.Snapshot, now, b.Settings.EveryMinutes, time.Minute)
		check := backupCheckDue(facts, now, b.Settings)
		if !snapshot && !check {
			continue
		}
		if walk == walkUnrecorded {
			passErr = firstBackupError(passErr, h.recordUnkeptWalk(ctx, slug))
			continue
		}
		_, err := h.backupAccount(ctx, s, account, creds, facts, snapshot, check, nil)
		passErr = firstBackupError(passErr, err)
	}
	if !finals.Host {
		passErr = firstBackupError(passErr, h.backupHostKeys(ctx, s, false))
	}
	passErr = firstBackupError(passErr, h.backupProtectedFinals(ctx, s, accounts))
	return firstBackupError(passErr, h.backupPartialRestores(ctx, s))
}

func (h *Host) recordUnkeptWalk(ctx context.Context, slug string) error {
	return h.updateAccountBackup(ctx, slug, func(facts *backupAccountFacts) { facts.Error = machine.WalkUnrecorded })
}

func (h *Host) backupAccount(ctx context.Context, s protocol.DesiredState, account protocol.Account, c protocol.Credentials, facts backupAccountFacts, snapshot, check bool, final *backupCloseLock) (interrupted error, result error) {
	slug := account.Slug
	repo := h.resticCommand(s.Backup, c, protocol.FilesPrefix(slug), slug)
	var ran bool
	repo.prepare = func(args []string) ([]string, error) {
		prepared, err := h.prepareAccountRestic(ctx, s, account, args, final, "")
		switch {
		case errors.Is(err, errResticWalkUnavailable):
			interrupted = errResticWalkUnavailable
		case errors.Is(err, errResticFinalNotSynced):
			interrupted = errResticFinalNotSynced
		case err == nil:
			ran = true
		}
		return prepared, err
	}
	var partial error
	err := repo.ready(ctx)
	if err == nil && snapshot {
		partial, err = h.backupAccountSnapshot(ctx, s, slug, &facts, repo)
	}
	if err == nil && check {
		_, err = repo.run(ctx, []string{"check", "--read-data-subset=" + CheckSubset}, nil, 0)
		if err == nil {
			facts.Checked = h.env.Now()
		}
	}
	var commandError *CommandError
	switch {
	case errors.Is(interrupted, errResticWalkUnavailable):
		facts.Error = machine.WalkUnrecorded
	case errors.As(err, &commandError):
		facts.Error = backupErrorPrefix(err.Error())
		h.lockedBackupRepos[repo.repo] = errors.New(facts.Error)
	case partial != nil:
		facts.Error = backupErrorPrefix(partial.Error())
	case ran:
		facts.Error = ""
	}
	if interrupted != nil && errors.Is(err, interrupted) {
		err = nil
	}
	saveErr := h.updateAccountBackup(ctx, slug, func(current *backupAccountFacts) {
		current.Snapshot, current.Snapshots, current.Checked, current.Error = facts.Snapshot, facts.Snapshots, facts.Checked, facts.Error
	})
	return interrupted, errors.Join(partial, err, saveErr)
}

func (h *Host) prepareAccountRestic(ctx context.Context, s protocol.DesiredState, account protocol.Account, args []string, final *backupCloseLock, includeDatabasesUnder string) ([]string, error) {
	slug := account.Slug
	protectedEnabled := account.ProtectedUID != 0
	for {
		facts, walk, readiness := h.accountBackupForPass(ctx, account)
		if walk != walkKept {
			return nil, unavailableResticWalk(final, readiness)
		}
		if args[0] != "backup" {
			return args, nil
		}
		if final != nil && !facts.syncedAfter(final.at) {
			return nil, errResticFinalNotSynced
		}
		manifest, paths, err := h.backupManifest(ctx, slug, facts.Walk, !protectedEnabled)
		if err != nil {
			if !errors.Is(err, errResticWalkUnavailable) {
				err = hostError(BackupDir+"/manifest/"+slug, err)
				markBackupPassActivity(ctx, slug, err)
				return nil, err
			}
			return nil, unavailableResticWalk(final, readiness)
		}
		prepared := slices.Concat(args, h.backupAccountArgs(s, account, manifest, paths, includeDatabasesUnder, protectedEnabled))
		// A new walk can finish while the manifest is being written. Use
		// that walk before launching the snapshot, without locking restic.
		latest, walk, readiness := h.accountBackupForPass(ctx, account)
		if walk != walkKept {
			return nil, unavailableResticWalk(final, readiness)
		}
		if latest.WalkToken == facts.WalkToken {
			if final != nil && !latest.syncedAfter(final.at) {
				return nil, errResticFinalNotSynced
			}
			return prepared, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}

func unavailableResticWalk(final *backupCloseLock, readiness backupWalkReadiness) error {
	if final != nil && !readiness.syncedAfter(final.at) {
		return errResticFinalNotSynced
	}
	return errResticWalkUnavailable
}

func (h *Host) backupAccountSnapshot(ctx context.Context, s protocol.DesiredState, slug string, facts *backupAccountFacts, repo backupRestic) (partial, fatal error) {
	at, partial, err := repo.snapshot(ctx, slug, nil, true)
	if err != nil {
		return partial, err
	}
	facts.Snapshot = at
	if err := repo.forget(ctx, slug, s.Backup.Settings); err != nil {
		return partial, err
	}
	snapshots, err := repo.snapshots(ctx, slug)
	if err == nil {
		facts.Snapshots = snapshots
	}
	return partial, err
}

func (h *Host) backupManifest(ctx context.Context, slug string, walk backupWalk, omitProtected bool) (string, []string, error) {
	manifest := BackupDir + "/manifest/" + slug
	var body strings.Builder
	var paths []string
	for _, p := range walPaths(walk) {
		if omitProtected && strings.HasPrefix(p, protectedDatabasePrefix) {
			continue
		}
		info, err := os.Lstat(h.path(backupDatabaseHostPath(slug, p)))
		if err != nil {
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}
		fmt.Fprintf(&body, "%d %d %04o %s\n", stat.Uid, stat.Gid, stat.Mode&0o7777, p)
		paths = append(paths, p)
	}
	h.backupFactsMu.Lock()
	defer h.backupFactsMu.Unlock()
	if h.currentBackupPlacement(ctx, slug) == nil {
		return "", nil, errResticWalkUnavailable
	}
	_, err := h.writeBackupFile(manifest, []byte(body.String()))
	return manifest, paths, err
}

var resticPatternEscape = strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[")

func escapeResticPattern(s string) string { return resticPatternEscape.Replace(s) }

func (h *Host) backupAccountArgs(s protocol.DesiredState, account protocol.Account, manifest string, paths []string, includeDatabasesUnder string, protectedEnabled bool) []string {
	slug := account.Slug
	var args []string
	for _, path := range paths {
		hostPath := backupDatabaseHostPath(slug, path)
		if includeDatabasesUnder != "" && strings.HasPrefix(hostPath, includeDatabasesUnder+"/") {
			continue
		}
		pattern := escapeResticPattern(h.path(hostPath))
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			args = append(args, "--exclude", pattern+suffix)
		}
	}
	var homes []string
	for _, user := range s.Users {
		if user.Account == slug && (user.State == protocol.UserActive || user.State == protocol.UserLocked) && valid.Name(user.Name) == nil {
			home := h.path("/home/" + user.Name)
			if info, err := os.Lstat(home); err == nil && info.IsDir() {
				homes = append(homes, home)
			}
		}
	}
	slices.Sort(homes)
	if includeDatabasesUnder == "" {
		for _, home := range homes {
			for _, suffix := range []string{"/.cache", "/.npm", "/.local/share/claude", "/.local/state/claude"} {
				args = append(args, "--exclude", home+suffix)
			}
		}
	}
	args = append(args, h.path("/srv/"+slug))
	if protectedEnabled {
		protected := ProtectedRoot + "/" + slug
		if stat, err := h.restoreEntry(protected); err == nil && stat.Mode&syscall.S_IFMT == syscall.S_IFDIR {
			args = append(args, h.path(protected))
		}
	}
	args = append(args, homes...)
	return append(args, h.path(manifest))
}

func (h *Host) backupHostKeys(ctx context.Context, s protocol.DesiredState, force bool) error {
	if !hostBackupCredentials(s.Backup) {
		return nil
	}
	digests, err := h.backupHostDigests()
	if err != nil {
		return errors.Join(err, h.updateHostBackup(func(facts *backupHostFacts) { facts.Error = boundBackupError(err.Error()) }))
	}
	if digests == [2]string{} {
		if force {
			return hostError(HostKeyDir, fs.ErrNotExist)
		}
		return nil
	}
	facts := h.readHostBackup()
	if !force && facts.KeyDigests == digests && !backupDue(facts.Snapshot, h.env.Now(), s.Backup.Settings.EveryMinutes, time.Minute) {
		return nil
	}
	repo := h.resticCommand(s.Backup, s.Backup.Host, s.Backup.HostPrefix, ".host")
	if err = repo.ready(ctx); err == nil {
		var at time.Time
		var partial error
		at, partial, err = repo.snapshot(ctx, s.Host, []string{h.path(HostKeyDir)}, true)
		if err == nil {
			facts.Snapshot, facts.KeyDigests = at, digests
			err = repo.forget(ctx, s.Host, s.Backup.Settings)
			if err == nil {
				err = partial
			}
		}
	}
	facts.Error = ""
	if err != nil {
		facts.Error = backupErrorPrefix(err.Error())
	}
	return errors.Join(err, h.updateHostBackup(func(current *backupHostFacts) {
		current.Snapshot, current.KeyDigests, current.Error = facts.Snapshot, facts.KeyDigests, facts.Error
	}))
}

func (h *Host) backupHostDigests() ([2]string, error) {
	var digests [2]string
	for i, suffix := range []string{"", ".pub"} {
		path := HostKeyDir + "/" + hostKeyName + suffix
		digest, err := h.backupKeyDigest(path)
		if errors.Is(err, fs.ErrNotExist) {
			return [2]string{}, nil
		}
		if err != nil {
			return [2]string{}, err
		}
		digests[i] = digest
	}
	return digests, nil
}

func (h *Host) backupKeyDigest(path string) (string, error) {
	full := h.path(path)
	fd, err := unix.Open(full, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return "", fs.ErrNotExist
	}
	if err != nil {
		return "", hostError(path, err)
	}
	f := os.NewFile(uintptr(fd), full)
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", hostError(path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fs.ErrNotExist
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, f); err != nil {
		return "", hostError(path, err)
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
