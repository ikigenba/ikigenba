package linux

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// Paths and the I/O block size used for protected programs.
const (
	ProtectedRoot = "/srv/protected"
	ProfilePath   = "/etc/profile.d/accountsd-path.sh"
	ProtectedDir  = "/var/lib/accountsd/protected"
	ProgramBlock  = 65536
)

// DiagProtected identifies a protected account or program failure.
const DiagProtected = "protected programs"

const protectedProfile = `if [ ! -w /srv/protected ]; then
  for _accountsd_bin in /srv/protected/*/bin; do
    if [ -x "$_accountsd_bin" ]; then
      _accountsd_account=${_accountsd_bin#/srv/protected/}
      _accountsd_account=${_accountsd_account%/bin}
      case ":${PATH-}:" in
        *":$_accountsd_bin:"*) ;;
        *) PATH="$_accountsd_bin:/srv/$_accountsd_account/bin${PATH:+:$PATH}" ;;
      esac
      break
    fi
  done
  unset _accountsd_bin _accountsd_account
fi
`

func hasProtectedPrograms(a protocol.Account) bool {
	return a.State == protocol.AccountActive && a.ProtectedUID != 0
}

func (h *Host) protectedDiagnostic(slug, name string, err error) {
	if h.env.Stderr == nil {
		return
	}
	scope := ""
	if slug != "" {
		scope = slug + ": "
	}
	if name != "" {
		scope += name + ": "
	}
	line := strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error())
	_, _ = fmt.Fprintf(h.env.Stderr, "accountsd: %s: %s%s\n", DiagProtected, scope, line)
}

func (h *Host) applyProtected(ctx context.Context, s protocol.DesiredState) {
	if err := h.writeProtectedFile(ctx, ProfilePath, []byte(protectedProfile), 0o644); err != nil {
		h.protectedDiagnostic("", "", err)
	}
	rootErr := h.ensureProtectedRoot(ctx, s.Accounts)
	reasons := make(map[string]string)
	accounts := slices.SortedFunc(slices.Values(s.Accounts), func(a, b protocol.Account) int {
		return cmp.Compare(a.Slug, b.Slug)
	})
	for _, account := range accounts {
		if !hasProtectedPrograms(account) {
			continue
		}
		err := rootErr
		if err == nil {
			err = h.applyProtectedAccount(ctx, s, account)
		}
		if err != nil {
			h.protectedDiagnostic(account.Slug, "", err)
			reasons[account.Slug] = protocol.ReasonFailed
		}
	}
	if rootErr != nil && len(reasons) == 0 {
		h.protectedDiagnostic("", "", rootErr)
	}
	h.protectedReasons.Store(&reasons)
}

func (h *Host) writeProtectedFile(ctx context.Context, name string, value []byte, mode fs.FileMode) error {
	if _, err := h.writeAtomic(name, value, mode); err != nil {
		return err
	}
	info, err := os.Lstat(h.path(name))
	if err != nil {
		return hostError(name, err)
	}
	return h.chownRoot(ctx, name, info)
}

func (h *Host) ensureProtectedRoot(ctx context.Context, accounts []protocol.Account) error {
	info, err := h.protectedEntry(ProtectedRoot)
	if err != nil {
		return err
	}
	if info == nil {
		_, err := h.dir(ProtectedRoot, 0o755)
		return err
	}
	if !info.IsDir() || protectedRootReserved(accounts) {
		return hostError(ProtectedRoot, fs.ErrInvalid)
	}
	if err := h.mode(ProtectedRoot, 0o755); err != nil {
		return err
	}
	return h.chownRoot(ctx, ProtectedRoot, info)
}

func protectedRootReserved(accounts []protocol.Account) bool {
	return slices.ContainsFunc(accounts, func(account protocol.Account) bool {
		return account.Slug == filepath.Base(ProtectedRoot)
	})
}

func checkProtectedIDs(s protocol.DesiredState, a protocol.Account) error {
	failure := fmt.Errorf("%s: %w", a.Slug, machine.ErrIdentity)
	if a.ProtectedUID < 1000 || len(a.Slug)+1 > 32 || len(a.Groups) > protocol.MaxGroups || len(a.Programs) > protocol.MaxPrograms {
		return failure
	}
	userID := func(id int64) bool {
		return slices.ContainsFunc(s.Users, func(user protocol.User) bool { return user.UID == id })
	}
	if userID(a.ProtectedUID) {
		return failure
	}
	for _, other := range s.Accounts {
		if (other.Slug != a.Slug && other.GID == a.ProtectedUID) ||
			slices.ContainsFunc(other.Groups, func(group protocol.Group) bool { return group.GID == a.ProtectedUID }) {
			return failure
		}
	}
	names := make(map[string]bool, len(a.Groups))
	gids := make(map[int64]bool, len(a.Groups))
	for _, group := range a.Groups {
		short, ok := strings.CutPrefix(group.Name, a.Slug+"_")
		name, err := valid.GroupName(a.Slug, short)
		if !ok || err != nil || name != group.Name || names[name] || gids[group.GID] ||
			group.GID < 1000 || userID(group.GID) {
			return failure
		}
		names[name], gids[group.GID] = true, true
		for _, other := range s.Accounts {
			if other.GID == group.GID || (other.Slug != a.Slug &&
				slices.ContainsFunc(other.Groups, func(entry protocol.Group) bool { return entry.GID == group.GID })) {
				return failure
			}
		}
	}
	return nil
}

func (h *Host) applyProtectedAccount(ctx context.Context, s protocol.DesiredState, a protocol.Account) error {
	if err := checkProtectedIDs(s, a); err != nil {
		return err
	}
	name := "_" + a.Slug
	path := filepath.Join(ProtectedRoot, a.Slug)
	local, err := h.identity(name, a.ProtectedUID, "")
	if err != nil {
		return err
	}
	id := strconv.FormatInt(a.ProtectedUID, 10)
	if !local.group {
		if _, err := h.run(ctx, "groupadd", "--system", "--gid", id, name); err != nil {
			return err
		}
	}
	if !local.account {
		if _, err := h.run(ctx, "useradd", "--system", "--uid", id, "--gid", name, "--home-dir",
			path, "--no-create-home", "--shell", "/usr/sbin/nologin", name); err != nil {
			return err
		}
	}
	if err := h.ensureProtectedFolder(ctx, a, path); err != nil {
		return err
	}
	if err := h.ensureProtectedGroups(ctx, a.Groups); err != nil {
		return err
	}
	for _, group := range a.Groups {
		if err := h.reconcileProtectedGroup(ctx, group, a.Slug, s.Users); err != nil {
			return err
		}
	}
	if err := h.dropStaleGroups(ctx, a.Slug, s); err != nil {
		return err
	}
	return h.reconcilePrograms(ctx, s, a, path)
}

func (h *Host) protectedEntry(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(h.path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, hostError(path, err)
	}
	return info, nil
}

func protectedFolderOwned(info fs.FileInfo, gid int64) bool {
	if info == nil || !info.IsDir() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(stat.Gid) == gid
}

func (h *Host) ensureProtectedFolder(ctx context.Context, a protocol.Account, path string) error {
	stage := filepath.Join(ProtectedRoot, "."+a.Slug+".new")
	if err := h.removeProtectedTree(ctx, stage); err != nil {
		return err
	}
	info, err := h.protectedEntry(path)
	if err != nil {
		return err
	}
	if info == nil {
		return h.stageProtectedFolder(ctx, a.Slug, stage, path)
	}
	if !protectedFolderOwned(info, a.GID) {
		return hostError(path, machine.ErrFolderTaken)
	}
	if err := h.protectDirectory(ctx, path, info, "root:"+a.Slug, 0, a.GID, 0o750); err != nil {
		return err
	}
	bin, data := filepath.Join(path, "bin"), filepath.Join(path, "data")
	if err := h.protectChildDirectory(ctx, bin, "root:"+a.Slug, 0, a.GID, 0o750, true); err != nil {
		return err
	}
	if err := h.protectChildDirectory(ctx, data, "root:root", 0, 0, 0o711, true); err != nil {
		return err
	}
	name := "_" + a.Slug
	for _, program := range a.Programs {
		if program.State != protocol.ProgramInstalled {
			continue
		}
		if valid.ProgramName(program.Data) == nil {
			if err := h.protectChildDirectory(ctx, filepath.Join(data, program.Data), name+":"+name, a.ProtectedUID, a.ProtectedUID, 0o700, false); err != nil {
				return err
			}
		}
		if valid.ProgramName(program.Name) == nil {
			if err := h.protectProgram(ctx, filepath.Join(bin, program.Name), name, a.ProtectedUID, program.Group); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Host) removeProtectedTree(ctx context.Context, path string) error {
	info, err := h.protectedEntry(path)
	if err != nil || info == nil {
		return err
	}
	_, err = h.run(ctx, "rm", "-r", "-f", "--one-file-system", "--", h.path(path))
	return err
}

func (h *Host) stageProtectedFolder(ctx context.Context, slug, stage, path string) error {
	paths := []string{stage, filepath.Join(stage, "bin"), filepath.Join(stage, "data")}
	for _, dir := range paths {
		if err := os.Mkdir(h.path(dir), 0o700); err != nil {
			return hostError(dir, err)
		}
	}
	for i, owner := range []string{"root:" + slug, "root:" + slug, "root:root"} {
		if _, err := h.run(ctx, "chown", "--no-dereference", owner, h.path(paths[i])); err != nil {
			return err
		}
	}
	for i, mode := range []fs.FileMode{0o750, 0o750, 0o711} {
		if err := h.mode(paths[i], mode); err != nil {
			return err
		}
	}
	if err := os.Rename(h.path(stage), h.path(path)); err != nil {
		return hostError(path, err)
	}
	return nil
}

func (h *Host) protectChildDirectory(ctx context.Context, path, owner string, uid, gid int64, mode fs.FileMode, create bool) error {
	info, err := h.protectedEntry(path)
	if err != nil {
		return err
	}
	if info == nil && create {
		if err := os.Mkdir(h.path(path), mode); err != nil {
			return hostError(path, err)
		}
		info, err = h.protectedEntry(path)
		if err != nil {
			return err
		}
	}
	if !create && (info == nil || !info.IsDir()) {
		return nil
	}
	return h.protectDirectory(ctx, path, info, owner, uid, gid, mode)
}

func (h *Host) protectDirectory(ctx context.Context, path string, info fs.FileInfo, owner string, uid, gid int64, mode fs.FileMode) error {
	if info == nil || !info.IsDir() {
		return hostError(path, fs.ErrInvalid)
	}
	if !ownerIs(info, uid, gid) {
		if _, err := h.run(ctx, "chown", "--no-dereference", owner, h.path(path)); err != nil {
			return err
		}
	}
	return h.mode(path, mode)
}

func (h *Host) protectProgram(ctx context.Context, path, owner string, uid int64, group string) error {
	info, err := h.protectedEntry(path)
	if err != nil || info == nil || !info.Mode().IsRegular() {
		return err
	}
	gid, found, err := h.protectedGroupID(group)
	if err != nil || !found {
		return err
	}
	changed := !ownerIs(info, uid, gid)
	if !changed && info.Mode()&permissionBits == fs.ModeSetuid|0o750 {
		return nil
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink > 1 {
		// These commands modify the inode, including any other path linked to it.
		return hostError(path, fs.ErrInvalid)
	}
	if changed {
		if _, err := h.run(ctx, "chown", "--no-dereference", owner+":"+group, h.path(path)); err != nil {
			return err
		}
	}
	_, err = h.run(ctx, "chmod", "04750", h.path(path))
	return err
}

func (h *Host) protectedGroupID(name string) (int64, bool, error) {
	var gid int64
	var found bool
	err := h.groups(func(group string, id int64, _ []string) {
		if group == name {
			gid, found = id, true
		}
	})
	return gid, found, err
}
