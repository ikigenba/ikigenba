package linux

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

const (
	legacyProtectedRoot    = "/srv/protected"
	legacyProtectedProfile = "/etc/profile.d/accountsd-path.sh"
)

// DiagProtected identifies a protected identity or cleanup failure.
const DiagProtected = "protected programs"

func (h *Host) protectedDiagnostic(slug string, err error) {
	if err == nil || h.env.Stderr == nil {
		return
	}
	scope := ""
	if slug != "" {
		scope = slug + ": "
	}
	line := strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error())
	_, _ = fmt.Fprintf(h.env.Stderr, "accountsd: %s: %s%s\n", DiagProtected, scope, line)
}

func (h *Host) applyProtected(ctx context.Context, s protocol.DesiredState, refusedFolders map[string]bool) {
	accounts := slices.SortedFunc(slices.Values(s.Accounts), func(a, b protocol.Account) int {
		return cmp.Compare(a.Slug, b.Slug)
	})
	for _, account := range accounts {
		if account.State == protocol.AccountActive && account.ProtectedUID != 0 {
			h.protectedDiagnostic(account.Slug, h.ensureProtectedIdentity(ctx, account, refusedFolders[account.Slug]))
		}
	}
	h.protectedDiagnostic("", h.removeLegacyProtectedProfile())
	if !slices.ContainsFunc(accounts, func(a protocol.Account) bool { return a.Slug == "protected" }) {
		h.protectedDiagnostic("", h.removeLegacyProtectedRoot(ctx))
	}
}

func (h *Host) ensureProtectedIdentity(ctx context.Context, a protocol.Account, refusedFolder bool) error {
	name := "_" + a.Slug
	if a.ProtectedUID < 1000 {
		return fmt.Errorf("%s: %w", name, machine.ErrIdentity)
	}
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
	if !local.account && !refusedFolder {
		_, err := h.run(ctx, "useradd", "--system", "--uid", id, "--gid", name, "--home-dir",
			"/srv/"+a.Slug, "--no-create-home", "--shell", "/usr/sbin/nologin", name)
		return err
	}
	return nil
}

func (h *Host) removeLegacyProtectedProfile() error {
	info, err := os.Lstat(h.path(legacyProtectedProfile))
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.IsDir()) {
		return nil
	}
	if err != nil {
		return hostError(legacyProtectedProfile, err)
	}
	_, err = h.remove(legacyProtectedProfile)
	return err
}

func (h *Host) removeLegacyProtectedRoot(ctx context.Context) error {
	path := h.path(legacyProtectedRoot)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return nil
	}
	if err != nil {
		return hostError(legacyProtectedRoot, err)
	}
	result, err := h.run(ctx, "stat", "--printf=%u:%g", "--", path)
	if err != nil || string(result.Stdout) != "0:0" {
		return err
	}
	_, err = h.run(ctx, "rm", "-r", "-f", "--one-file-system", "--", path)
	return err
}

const openProtectDirectory = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC

// Protect gives the account's protected identity ownership of one program.
func (h *Host) Protect(_ context.Context, a protocol.Account, name string) string {
	if !machine.ValidAccountSlug(a.Slug) || valid.FileName(name) != nil || a.GID < 1000 || a.ProtectedUID < 1000 {
		return protocol.ProtectFailed
	}
	root, err := syscall.Open(h.env.Root, openProtectDirectory, 0)
	if err != nil {
		return protocol.ProtectFailed
	}
	defer func() { _ = syscall.Close(root) }()
	srv, err := syscall.Openat(root, "srv", openProtectDirectory, 0)
	if err != nil {
		return protocol.ProtectFailed
	}
	defer func() { _ = syscall.Close(srv) }()
	account, err := syscall.Openat(srv, a.Slug, openProtectDirectory, 0)
	if err != nil {
		return protocol.ProtectFailed
	}
	defer func() { _ = syscall.Close(account) }()
	bin, err := syscall.Openat(account, "bin", openProtectDirectory, 0)
	if err == syscall.ENOENT {
		return protocol.ProtectNoFile
	}
	if err != nil {
		return protocol.ProtectFailed
	}
	defer func() { _ = syscall.Close(bin) }()
	file, err := syscall.Openat(bin, name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	switch err {
	case syscall.ENOENT:
		return protocol.ProtectNoFile
	case syscall.ELOOP, syscall.ENXIO:
		return protocol.ProtectNotRegular
	case nil:
	default:
		return protocol.ProtectFailed
	}
	defer func() { _ = syscall.Close(file) }()
	var info syscall.Stat_t
	if err := syscall.Fstat(file, &info); err != nil {
		return protocol.ProtectFailed
	}
	if info.Mode&syscall.S_IFMT != syscall.S_IFREG {
		return protocol.ProtectNotRegular
	}
	if info.Nlink != 1 {
		return protocol.ProtectHardLinked
	}
	if err := h.env.Fchown(file, int(a.ProtectedUID), int(a.GID)); err != nil {
		return protocol.ProtectFailed
	}
	if err := syscall.Fchmod(file, 0o4750); err != nil {
		return protocol.ProtectFailed
	}
	return protocol.ProtectDone
}
