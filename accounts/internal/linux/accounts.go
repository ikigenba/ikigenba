package linux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	accountMode = fs.ModeSetgid | 0o770
	gitConfig   = "/etc/gitconfig"
)

type accountApply struct {
	clone                 templateClone
	refusedFolders        map[string]bool
	foreignRemovedFolders map[string]bool
	foreignProtected      map[string]bool
	accounts              []protocol.Account
	safeDirectories       map[string]bool
	deferredErrors        []error
}

func (a *accountApply) deferError(err error) {
	a.deferredErrors = append(a.deferredErrors, err)
}

func accountSafeDirectories(path string) [2]string {
	return [2]string{path, filepath.Join(path, "repos", "*")}
}

func (h *Host) readSafeDirectories(ctx context.Context, work *accountApply) error {
	if work.safeDirectories != nil {
		return nil
	}
	work.safeDirectories = make(map[string]bool, 2*len(work.accounts))
	var maxPath int
	for _, account := range work.accounts {
		for _, path := range accountSafeDirectories(filepath.Join("/srv", account.Slug)) {
			work.safeDirectories[path] = false
			maxPath = max(maxPath, len(path))
		}
	}
	out := lineWriter{line: make([]byte, 0, maxPath), limit: maxPath, emit: func(line []byte) {
		path := string(line)
		if _, needed := work.safeDirectories[path]; needed {
			work.safeDirectories[path] = true
		}
	}}
	_, err := h.query(ctx, Command{Name: "git", Args: []string{"config", "--file", h.path(gitConfig), "--get-all", "safe.directory"}, Stdout: &out}, 0, 1)
	if err != nil {
		return err
	}
	out.finish()
	return nil
}

func (h *Host) accounts(ctx context.Context, s protocol.DesiredState, work *accountApply) error {
	for _, account := range s.Accounts {
		if account.State != protocol.AccountActive {
			continue
		}
		path := filepath.Join("/srv", account.Slug)
		available, err := h.reconcileAccount(ctx, s, account, path, work)
		if err != nil {
			return err
		}
		if !available {
			continue
		}
		if err := h.readSafeDirectories(ctx, work); err != nil {
			return err
		}
		for _, directory := range accountSafeDirectories(path) {
			if work.safeDirectories[directory] {
				continue
			}
			if _, err := h.run(ctx, "git", "config", "--file", h.path(gitConfig), "--add", "safe.directory", directory); err != nil {
				return err
			}
			work.safeDirectories[directory] = true
		}
	}
	return nil
}

func (h *Host) reconcileAccount(ctx context.Context, s protocol.DesiredState, account protocol.Account, path string, work *accountApply) (bool, error) {
	local, err := h.identity(account.Slug, account.GID, account.Slug)
	if err != nil {
		return false, err
	}
	id := strconv.FormatInt(account.GID, 10)
	if !local.group {
		if _, err := h.run(ctx, "groupadd", "--system", "--gid", id, account.Slug); err != nil {
			return false, err
		}
	}
	if !local.account {
		if _, err := h.run(ctx, "useradd", "--system", "--uid", id, "--gid", account.Slug, "--home-dir", path, "--no-create-home", "--shell", "/usr/sbin/nologin", account.Slug); err != nil {
			return false, err
		}
	}
	staging := filepath.Join("/srv", "."+account.Slug+".seed")
	if err := os.RemoveAll(h.path(staging)); err != nil {
		return false, hostError(staging, err)
	}
	info, owned, err := h.accountFolder(path, account.GID)
	if err != nil {
		return false, err
	}
	clone := &work.clone
	switch {
	case info == nil:
		ready, err := clone.ensure(ctx, h)
		if !ready || err != nil {
			return false, err
		}
		if err := h.stageAccountFolder(ctx, account, staging, path); err != nil {
			return false, err
		}
	case !owned:
		work.refusedFolders[account.Slug] = true
		if stat, ok := info.Sys().(*syscall.Stat_t); info.IsDir() && ok {
			work.deferError(fmt.Errorf("%s: %w (uid %d, gid %d)", path, machine.ErrFolderTaken, stat.Uid, stat.Gid))
		} else {
			work.deferError(fmt.Errorf("%s: %w", path, machine.ErrFolderTaken))
		}
		return false, nil
	default:
		if err := h.initAccountGit(ctx, account.Slug, path); err != nil {
			return false, err
		}
	}
	return true, h.seedAccountFolder(ctx, s, account, path, clone)
}

func (h *Host) accountFolder(path string, gid int64) (fs.FileInfo, bool, error) {
	info, err := os.Lstat(h.path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, hostError(path, err)
	}
	return info, info.IsDir() && ownerIs(info, gid, gid), nil
}

func (h *Host) initAccountGit(ctx context.Context, slug, path string) error {
	full := h.path(path)
	_, err := os.Lstat(filepath.Join(full, ".git"))
	if errors.Is(err, fs.ErrNotExist) {
		_, err = h.run(ctx, "runuser", "-u", slug, "--", "git", "init", "--shared=group", full)
		return err
	}
	if err != nil {
		return hostError(filepath.Join(path, ".git"), err)
	}
	return nil
}

func (h *Host) accountFolderPermissions(ctx context.Context, slug, path string) error {
	full := h.path(path)
	if _, err := h.run(ctx, "chown", slug+":"+slug, full); err != nil {
		return err
	}
	if err := h.mode(path, accountMode); err != nil {
		return err
	}
	_, err := h.run(ctx, "setfacl", "-d", "-m", "g::rwx,o::-", full)
	return err
}

func ownerIs(info fs.FileInfo, uid, gid int64) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(stat.Uid) == uid && int64(stat.Gid) == gid
}

// visitChildren keeps just one directory batch at each depth and does not follow links.
func (h *Host) visitChildren(path string, visit func(fs.DirEntry) error) error {
	d, err := os.Open(h.path(path))
	if err != nil {
		return hostError(path, err)
	}
	defer func() { _ = d.Close() }()
	for {
		entries, err := d.ReadDir(32)
		for _, entry := range entries {
			if visitErr := visit(entry); visitErr != nil {
				return visitErr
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

func (h *Host) reassignFiles(ctx context.Context, uid int64, accounts map[string]protocol.Account, work *accountApply) error {
	owners := make(map[string]bool, len(accounts))
	if err := h.passwd(func(user string, _, _ int64, home string) {
		if _, found := accounts[user]; found && home == filepath.Join("/srv", user) {
			owners[user] = true
		}
	}); err != nil {
		return err
	}
	return h.visitChildren("/srv", func(top fs.DirEntry) error {
		name := top.Name()
		if work.refusedFolders[name] || work.foreignRemovedFolders[name] {
			return nil
		}
		base := filepath.Join("/srv", name)
		owner := "root"
		if top.IsDir() && owners[name] {
			owner = name
		}
		batch := make([]string, 0, ChownBatch)
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			args := append([]string{"--no-dereference", owner, "--"}, batch...)
			_, err := h.run(ctx, "chown", args...)
			batch = batch[:0]
			return err
		}
		var walk func(string, fs.DirEntry) error
		walk = func(path string, entry fs.DirEntry) error {
			if filepath.Dir(path) == ProtectedRoot && work.foreignProtected[entry.Name()] {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return hostError(path, err)
			}
			if stat, ok := info.Sys().(*syscall.Stat_t); ok && int64(stat.Uid) == uid {
				batch = append(batch, h.path(path))
				if len(batch) == ChownBatch {
					if err := flush(); err != nil {
						return err
					}
				}
			}
			if entry.IsDir() {
				return h.visitChildren(path, func(child fs.DirEntry) error {
					return walk(filepath.Join(path, child.Name()), child)
				})
			}
			return nil
		}
		if err := walk(base, top); err != nil {
			return err
		}
		return flush()
	})
}

func (h *Host) secure(ctx context.Context, path string) error {
	info, err := os.Lstat(h.path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return hostError(path, err)
	}
	if err := h.chownRoot(ctx, path, info); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil
	}
	mask := fs.FileMode(0o022)
	if path == HostKeyDir || path == filepath.Join(HostKeyDir, "ssh_host_ed25519_key") {
		mask = 0o077
	}
	return h.mode(path, (info.Mode()&permissionBits)&^mask)
}

func (h *Host) chownRoot(ctx context.Context, path string, info fs.FileInfo) error {
	if ownerIs(info, 0, 0) {
		return nil
	}
	_, err := h.run(ctx, "chown", "--no-dereference", "root:root", h.path(path))
	return err
}

func (h *Host) isolation(ctx context.Context, s protocol.DesiredState, work *accountApply) error {
	skippedUsers := work.clone.skippedUsers
	for _, path := range []string{DaemonPath, "/etc/accountsd.env", SessionHelper, HostKeyDir, filepath.Join(HostKeyDir, "ssh_host_ed25519_key"), filepath.Join(HostKeyDir, "ssh_host_ed25519_key.pub"), KeysDir} {
		if err := h.secure(ctx, path); err != nil {
			return err
		}
	}
	for _, path := range []string{ZramScript, unitDirectory + ZramUnit} {
		if err := h.secure(ctx, path); err != nil {
			return err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(h.written)) {
		if err := h.secure(ctx, path); err != nil {
			return err
		}
	}
	if err := h.visitChildren(KeysDir, func(entry fs.DirEntry) error {
		if entry.IsDir() || skippedUsers[entry.Name()] {
			return nil
		}
		path := filepath.Join(KeysDir, entry.Name())
		if _, tracked := h.written[path]; tracked || slices.Contains(h.backups, h.path(path)) {
			return nil
		}
		return h.secure(ctx, path)
	}); err != nil {
		return err
	}
	for _, a := range s.Accounts {
		if a.State == protocol.AccountActive && !work.refusedFolders[a.Slug] {
			path := filepath.Join("/srv", a.Slug)
			info, err := os.Lstat(h.path(path))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return hostError(path, err)
			}
			if info != nil && info.IsDir() {
				if err := h.mode(path, accountMode); err != nil {
					return err
				}
			}
		}
	}
	for _, u := range s.Users {
		if !skippedUsers[u.Name] && (u.State == protocol.UserActive || u.State == protocol.UserLocked) {
			exists, err := h.hasAccount(u.Name)
			if err != nil {
				return err
			}
			if exists {
				if err := h.optionalMode(filepath.Join("/home", u.Name), 0o700); err != nil {
					return err
				}
			}
		}
	}
	return h.removeOtherGroups(ctx, s, skippedUsers)
}

func (h *Host) removeOtherGroups(ctx context.Context, state protocol.DesiredState, skippedUsers map[string]bool) error {
	allowed := machine.ProtectedAllowed(state.Accounts)
	accounts := make(map[string]protocol.Account, len(state.Accounts))
	for _, account := range state.Accounts {
		accounts[account.Slug] = account
	}
	namedUsers := make(map[string]bool, len(state.Users))
	for _, user := range state.Users {
		namedUsers[user.Name] = true
	}
	var commandErr error
	err := h.groups(func(group string, _ int64, members []string) {
		if group == ShellGroup || commandErr != nil {
			return
		}
		if !allowed && !namedUsers[group] && slices.ContainsFunc(state.Accounts, func(account protocol.Account) bool {
			return groupOfSlug(group, account.Slug)
		}) {
			return // The guarded host leaves existing account groups alone.
		}
		for _, user := range state.Users {
			if skippedUsers[user.Name] || group == user.Account || group == user.Name {
				continue
			}
			account, found := accounts[user.Account]
			if (found && (!allowed || account.ProtectedUID == 0) && groupOfSlug(group, user.Account) && !namedUsers[group]) ||
				slices.ContainsFunc(account.Groups, func(entry protocol.Group) bool {
					return entry.Name == group && slices.Contains(entry.Members, user.Name)
				}) {
				continue
			}
			for _, member := range members {
				if member == user.Name {
					_, commandErr = h.run(ctx, "gpasswd", "--delete", user.Name, group)
					if commandErr != nil {
						return
					}
					break
				}
			}
		}
	})
	if commandErr != nil {
		return commandErr
	}
	return err
}
