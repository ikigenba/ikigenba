package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// NodeSource's release line, pinned repository key and state paths.
const (
	NodeLine           = 26
	NodeKeyURL         = "https://rpm.nodesource.com/gpgkey/ns-operations-public.key"
	NodeKeyFingerprint = "242B813831AF09562B6C46F76B88DA4E3AF28A14"
	NodeKeyFile        = "/var/lib/accountsd/nodesource.asc"
	NodeStamp          = "/var/lib/accountsd/nodejs-upgraded"
)

// Chrome's pinned repository key, state paths and stable executable path.
const (
	ChromeKeyURL         = "https://dl.google.com/linux/linux_signing_key.pub"
	ChromeKeyFingerprint = "EB4C1BFD4F042F6DDDCCEC917721F63BD38B4796"
	ChromeKeyFile        = "/var/lib/accountsd/google-chrome.asc"
	ChromeStamp          = "/var/lib/accountsd/google-chrome-upgraded"
	ChromiumPath         = "/usr/local/bin/chromium"
	ChromeBinary         = "/usr/bin/google-chrome"
)

// Superlogical's pinned Rex repository key and state paths.
const (
	RexKeyURL         = "https://pkgs.superlogical.com/rex/keys/rex.asc"
	RexKeyFingerprint = "E28636AC71905C6DDE40C1EDFAA6B80F641307A7"
	RexKeyFile        = "/var/lib/accountsd/rex.asc"
	RexStamp          = "/var/lib/accountsd/rex-upgraded"
)

// PackageUpgradeInterval paces upgrades. PackageRetry paces failed attempts.
const (
	PackageUpgradeInterval = 24 * time.Hour
	PackageRetry           = time.Hour
)

// DiagNode, DiagBrowser and DiagRex introduce a failure of their respective package part.
const (
	DiagNode    = "cannot install or update Node"
	DiagBrowser = "cannot install or update the headless browser"
	DiagRex     = "cannot install or update Rex"
)

// ErrNodeKey, ErrBrowserKey and ErrRexKey identify a download without the pinned key.
var (
	ErrNodeKey    = errors.New("the NodeSource signing key is not the pinned key")
	ErrBrowserKey = errors.New("the Google signing key is not the pinned key")
	ErrRexKey     = errors.New("the Superlogical signing key is not the pinned key")
)

const chromeDefaults = "/etc/default/google-chrome"
const chromeDefaultsText = "repo_add_once=\"false\"\n"

type packagePart struct {
	name, repoID, repoPath, repoText string
	keyURL, fingerprint, keyFile     string
	stamp, diagnostic                string
	keyError                         error
	// gpgKey is the repository gpgkey handed to dnf, a host URL never under Root.
	gpgKey string
	// browser keeps Chrome's defaults file and stable path; rex keeps the
	// key file through dnf and the package's system units masked.
	browser, rex bool
}

var packageNode = packagePart{
	name: "nodejs", repoID: "nodesource-nodejs", repoPath: "/etc/yum.repos.d/nodesource-nodejs.repo",
	repoText: "[nodesource-nodejs]\nname=Node.js\nbaseurl=https://rpm.nodesource.com/pub_" + strconv.Itoa(NodeLine) +
		".x/nodistro/nodejs/$basearch\npriority=9\nenabled=1\ngpgcheck=1\ngpgkey=" + NodeKeyURL + "\n",
	keyURL: NodeKeyURL, fingerprint: NodeKeyFingerprint, keyFile: NodeKeyFile, stamp: NodeStamp,
	diagnostic: DiagNode, keyError: ErrNodeKey,
}

var packageBrowser = packagePart{
	name: "google-chrome-stable", repoID: "google-chrome", repoPath: "/etc/yum.repos.d/google-chrome.repo",
	repoText: "[google-chrome]\nname=google-chrome\nbaseurl=https://dl.google.com/linux/chrome/rpm/stable/$basearch\n" +
		"enabled=1\ngpgcheck=1\ngpgkey=" + ChromeKeyURL + "\n",
	keyURL: ChromeKeyURL, fingerprint: ChromeKeyFingerprint, keyFile: ChromeKeyFile, stamp: ChromeStamp,
	diagnostic: DiagBrowser, keyError: ErrBrowserKey, browser: true,
}

var packageRex = packagePart{
	name: "rex", repoID: "rex", repoPath: "/etc/yum.repos.d/rex.repo",
	repoText: "[rex]\nname=Rex (stable)\nbaseurl=https://pkgs.superlogical.com/rex/rpm/stable/$basearch\n" +
		"enabled=1\ngpgcheck=1\nrepo_gpgcheck=1\ngpgkey=" + RexKeyURL + "\n",
	keyURL: RexKeyURL, fingerprint: RexKeyFingerprint, keyFile: RexKeyFile, stamp: RexStamp,
	diagnostic: DiagRex, keyError: ErrRexKey, gpgKey: "file://" + RexKeyFile, rex: true,
}

// rexUnits are the system units the rex package ships, kept masked.
var rexUnits = []string{"rex.service", "rex.socket", "rex-login-server.service", "rex-login-server.socket"}

const rexUnitDir = "/etc/systemd/system/"

type packageFailure struct {
	at   time.Time
	seen bool
}

func (h *Host) applyPackage(ctx context.Context, part packagePart, failure *packageFailure) {
	if err := h.reconcilePackage(ctx, part, failure); err != nil {
		*failure = packageFailure{at: h.env.Now(), seen: true}
		if h.env.Stderr != nil {
			line := strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error())
			_, _ = fmt.Fprintf(h.env.Stderr, "accountsd: %s: %s\n", part.diagnostic, line)
		}
	}
}

func (h *Host) reconcilePackage(ctx context.Context, part packagePart, failure *packageFailure) (err error) {
	remaining := []string{part.repoPath, part.stamp, GnupgHome}
	if part.browser {
		remaining = append(remaining, chromeDefaults)
	}
	// Correct files needed by commands before using them. At exit, correct
	// the other files even if the part was paced or a command failed.
	own := func(path string) error {
		remaining = slices.DeleteFunc(remaining, func(candidate string) bool { return candidate == path })
		return h.ownPackagePath(ctx, path)
	}
	attempted := false
	defer func() {
		if _, removeErr := h.remove(part.keyFile); err == nil {
			err = removeErr
		}
		for _, path := range remaining {
			if attempted && err == nil {
				err = h.secure(ctx, path)
			} else {
				if ownErr := h.ownPackagePath(ctx, path); err == nil {
					err = ownErr
				}
			}
		}
	}()
	if part.browser {
		if _, err := h.writeAtomic(chromeDefaults, []byte(chromeDefaultsText), 0o644); err != nil {
			return err
		}
		if err := own(chromeDefaults); err != nil {
			return err
		}
	}
	now := h.env.Now()
	if failure.seen && !now.Before(failure.at) && now.Before(failure.at.Add(PackageRetry)) {
		return nil
	}
	*failure = packageFailure{}
	attempted = true
	return h.runPackageCommands(ctx, part, own)
}

func (h *Host) ownPackagePath(ctx context.Context, path string) error {
	info, err := os.Lstat(h.path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return hostError(path, err)
	}
	return h.chownRoot(ctx, path, info)
}

func (h *Host) runPackageCommands(ctx context.Context, part packagePart, own func(string) error) error {
	keyPackage := "gpg-pubkey-" + strings.ToLower(part.fingerprint[len(part.fingerprint)-8:])
	key, err := h.query(ctx, Command{Name: "rpm", Args: []string{"-q", keyPackage}}, 0, 1)
	if err != nil {
		return err
	}
	pkg, err := h.query(ctx, Command{Name: "rpm", Args: []string{"-q", part.name}}, 0, 1)
	if err != nil {
		return err
	}
	stamp, _ := h.readBounded(part.stamp)
	if part.rex && pkg.ExitCode == 0 {
		if err := h.maskRexUnits(ctx); err != nil {
			return err
		}
	}
	verb := ""
	switch {
	case pkg.ExitCode == 1:
		verb = "install"
	case stampUpgradeDue(string(stamp), h.env.Now, PackageUpgradeInterval):
		verb = "upgrade"
	}
	if key.ExitCode == 1 || verb != "" {
		if _, err := h.dir(GnupgHome, 0o700); err != nil {
			return err
		}
		if err := own(GnupgHome); err != nil {
			return err
		}
		if err := h.ensurePackageKey(ctx, part, keyPackage, key.ExitCode == 0); err != nil {
			return err
		}
	}
	if _, err := h.writeAtomic(part.repoPath, []byte(part.repoText), 0o644); err != nil {
		return err
	}
	if err := own(part.repoPath); err != nil {
		return err
	}
	if verb != "" {
		if err := h.runPackageDNF(ctx, part, verb); err != nil {
			return err
		}
		if part.rex && verb == "install" {
			if err := h.maskRexUnits(ctx); err != nil {
				return err
			}
		}
	}
	if part.browser {
		if err := h.replaceLink(ChromiumPath, ChromeBinary); err != nil {
			return err
		}
		return h.ownPackagePath(ctx, ChromiumPath)
	}
	return nil
}

func (h *Host) ensurePackageKey(ctx context.Context, part packagePart, keyPackage string, imported bool) (err error) {
	defer func() {
		// dnf reads Rex's checked key file; reconcilePackage removes it when the part ends.
		if part.rex && err == nil {
			return
		}
		if _, removeErr := h.remove(part.keyFile); err == nil {
			err = removeErr
		}
	}()
	if err := h.downloadSigningKey(ctx, part.keyURL, part.keyFile); err != nil {
		return err
	}
	path := h.path(part.keyFile)
	listing, err := h.run(ctx, "gpg", "--homedir", h.path(GnupgHome), "--batch", "--show-keys", "--with-colons", path)
	if err != nil {
		return err
	}
	if !pinnedSigningKey(listing.Stdout, part.fingerprint) {
		return part.keyError
	}
	if imported {
		if _, err := h.run(ctx, "rpm", "-e", "--allmatches", keyPackage); err != nil {
			return err
		}
	}
	_, err = h.run(ctx, "rpmkeys", "--import", path)
	return err
}

func (h *Host) runPackageDNF(ctx context.Context, part packagePart, verb string) error {
	args := []string{verb, "-y", "--setopt=" + part.repoID + ".gpgkey=" + part.gpgKey}
	if part.browser {
		args = append(args, "--setopt=install_weak_deps=False")
	}
	_, err := h.run(ctx, "dnf", append(args, part.name)...)
	if verb == "install" && err != nil {
		return err
	}
	stamp := h.env.Now().UTC().Truncate(time.Second).Format(time.RFC3339) + "\n"
	_, stampErr := h.writeAtomic(part.stamp, []byte(stamp), 0o644)
	if err != nil {
		return err
	}
	return stampErr
}

// maskRexUnits keeps the rex package's system units linked to /dev/null.
func (h *Host) maskRexUnits(ctx context.Context) error {
	masked := true
	var stale []string
	for _, unit := range rexUnits {
		path := rexUnitDir + unit
		info, err := os.Lstat(h.path(path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			masked = false
		case err != nil:
			return hostError(path, err)
		case info.IsDir():
			return hostError(path, syscall.EISDIR)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(h.path(path))
			if err != nil {
				return hostError(path, err)
			}
			if target != "/dev/null" {
				masked = false
				stale = append(stale, path)
			}
		case info.Mode().IsRegular():
			masked = false
			stale = append(stale, path)
		default:
			masked = false
		}
	}
	if masked {
		return nil
	}
	// systemctl mask refuses to replace a file or a link to anything else.
	for _, path := range stale {
		if err := os.Remove(h.path(path)); err != nil {
			return hostError(path, err)
		}
	}
	_, err := h.run(ctx, "systemctl", append([]string{"mask", "--now"}, rexUnits...)...)
	return err
}
