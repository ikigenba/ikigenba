package linux

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
)

// The Codex CLI's release, architecture and host paths.
const (
	CodexReleaseURL = "https://github.com/openai/codex/releases/latest/download/"
	CodexSumsAsset  = "codex-package_SHA256SUMS"
	CodexArchFile   = "/proc/sys/kernel/arch"
	CodexDir        = "/opt/codex"
	CodexStaging    = "/opt/.codex.new"
	CodexArchive    = "/var/lib/accountsd/codex.tar.gz"
	CodexDigest     = "/var/lib/accountsd/codex.digest"
	CodexStamp      = "/var/lib/accountsd/codex-upgraded"
	CodexLinkDir    = "/usr/local/bin"
)

// Bounds on the Codex archive, its unpacked tree and the release's SUMS file.
const (
	MaxCodexBytes         = 1 << 30
	MaxCodexUnpackedBytes = 4 << 30
	MaxCodexEntries       = 10000
	MaxSumsBytes          = 64 << 10
)

// DiagCodex introduces a failure of the Codex part.
const DiagCodex = "cannot install or update Codex"

type codexError string

func (e codexError) Error() string { return string(e) }

// ErrCodexArch, ErrCodexSums and ErrCodexEntry identify a release the host cannot take.
var (
	ErrCodexArch  error = codexError("Codex has no package for this architecture")
	ErrCodexSums  error = codexError("the Codex release does not list one digest for this host's package")
	ErrCodexEntry error = codexError("the Codex package holds an entry that is not a plain file or directory inside it")
)

// CodexPrograms names the programs the Codex package carries in bin/.
func CodexPrograms() []string {
	return []string{"codex", "codex-code-mode-host", "codex-exec-server"}
}

// CodexLimits bounds one Codex install.
type CodexLimits struct {
	Archive, Unpacked int64
	Entries           int
}

var codexAssets = map[string]string{
	"aarch64": "codex-package-aarch64-unknown-linux-musl.tar.gz",
	"x86_64":  "codex-package-x86_64-unknown-linux-musl.tar.gz",
}

const elfMagic = "\x7fELF"

// InstallCodex installs the newest Codex release for the host's architecture as CodexDir.
func InstallCodex(ctx context.Context, env Env, lim CodexLimits) error {
	h := &Host{env: env, written: make(map[string]struct{})}
	asset, err := h.codexAsset()
	if err != nil {
		return err
	}
	if err := h.clearCodexLeftovers(ctx); err != nil {
		return err
	}
	swapped, err := h.installCodex(ctx, lim, asset)
	if err != nil && !swapped {
		// Leave CodexDir, its links and its digest as they were.
		_ = h.clearCodexLeftovers(ctx)
	}
	return err
}

func (h *Host) codexAsset() (string, error) {
	f, err := os.Open(h.path(CodexArchFile))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrCodexArch, hostError(CodexArchFile, err))
	}
	defer func() { _ = f.Close() }()
	text, err := io.ReadAll(io.LimitReader(f, MaxCapture+1))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrCodexArch, hostError(CodexArchFile, err))
	}
	if len(text) > MaxCapture {
		return "", fmt.Errorf("%w: %w", ErrCodexArch, hostError(CodexArchFile, machine.ErrTooLarge))
	}
	asset, ok := codexAssets[strings.Trim(string(text), " \t\r\n")]
	if !ok {
		return "", ErrCodexArch
	}
	return asset, nil
}

// clearCodexLeftovers removes the staging tree and temporary archive an earlier call left.
func (h *Host) clearCodexLeftovers(ctx context.Context) error {
	if err := h.removeCodexStaging(ctx); err != nil {
		return err
	}
	if _, err := os.Lstat(h.path(CodexArchive)); err == nil {
		if _, err := h.remove(CodexArchive); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return hostError(CodexArchive, err)
	}
	return nil
}

func (h *Host) removeCodexStaging(ctx context.Context) error {
	staging := h.path(CodexStaging)
	if _, err := os.Lstat(staging); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return hostError(CodexStaging, err)
	}
	if _, err := h.run(ctx, "rm", "-r", "-f", "--one-file-system", "--", staging); err != nil {
		return err
	}
	_, err := os.Lstat(staging)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return hostError(CodexStaging, cmp.Or(err, fs.ErrExist))
}

// installCodex reports whether CodexDir was replaced, after which no cleanup restores it.
func (h *Host) installCodex(ctx context.Context, lim CodexLimits, asset string) (bool, error) {
	if h.env.Fetch == nil {
		return false, errors.New(claudeFetchUnavailable)
	}
	digest, err := h.codexListedDigest(ctx, asset)
	if err != nil {
		return false, err
	}
	if installed, current := h.codexInstalled(); installed && current == digest {
		return false, nil
	}
	if err := h.downloadCodex(ctx, lim, asset, digest); err != nil {
		return false, err
	}
	if err := h.unpackCodex(lim); err != nil {
		return false, err
	}
	for _, program := range CodexPrograms() {
		if err := h.checkCodexProgram(filepath.Join(CodexStaging, "bin", program)); err != nil {
			return false, err
		}
	}
	exchanged, err := h.swapCodex()
	if err != nil {
		return false, err
	}
	if _, err := h.writeAtomic(CodexDigest, []byte(digest+"\n"), 0o644); err != nil {
		return true, err
	}
	if exchanged {
		return true, h.removeCodexStaging(ctx)
	}
	return true, nil
}

// codexInstalled reports whether Codex is installed under Root and its installed digest.
func (h *Host) codexInstalled() (bool, string) {
	info, err := os.Lstat(h.path(filepath.Join(CodexDir, "bin", "codex")))
	if err != nil || !info.Mode().IsRegular() {
		return false, ""
	}
	text, err := h.readBounded(CodexDigest)
	if err != nil {
		return false, ""
	}
	digest, ok := strings.CutSuffix(string(text), "\n")
	hexDigits, prefixed := strings.CutPrefix(digest, "sha256:")
	if !ok || !prefixed || !lowerHexDigest(hexDigits) {
		return false, ""
	}
	return true, digest
}

func lowerHexDigest(text string) bool {
	if len(text) != 2*sha256.Size {
		return false
	}
	for _, c := range []byte(text) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// splitLF splits at each LF, keeping every other byte of a line.
func splitLF(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (h *Host) codexListedDigest(ctx context.Context, asset string) (_ string, err error) {
	fetchCtx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	body, err := h.env.Fetch(fetchCtx, CodexReleaseURL+CodexSumsAsset)
	if err != nil {
		if body != nil {
			_ = body.Close()
		}
		return "", err
	}
	defer func() {
		if closeErr := body.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	counted := &countingReader{r: io.LimitReader(body, MaxSumsBytes+1)}
	lines := bufio.NewScanner(counted)
	lines.Buffer(make([]byte, 0, 4096), MaxSumsBytes+2)
	lines.Split(splitLF)
	suffix := "  " + asset
	listed, found := "", 0
	for lines.Scan() {
		line := lines.Bytes()
		if !bytes.HasSuffix(line, []byte(suffix)) {
			continue
		}
		listedHex := line[:len(line)-len(suffix)]
		if bytes.IndexByte(listedHex, ' ') >= 0 {
			continue
		}
		found++
		listed = string(listedHex)
	}
	if err := lines.Err(); err != nil {
		return "", err
	}
	if counted.n > MaxSumsBytes {
		return "", machine.ErrTooLarge
	}
	if found != 1 || !lowerHexDigest(listed) {
		return "", ErrCodexSums
	}
	return "sha256:" + listed, nil
}

func (h *Host) downloadCodex(ctx context.Context, lim CodexLimits, asset, digest string) (err error) {
	fetchCtx, cancel := context.WithTimeout(ctx, InstallTimeout)
	defer cancel()
	body, err := h.env.Fetch(fetchCtx, CodexReleaseURL+asset)
	if err != nil {
		if body != nil {
			_ = body.Close()
		}
		return err
	}
	defer func() {
		if closeErr := body.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	if err := h.ensureCodexParent(filepath.Dir(CodexArchive)); err != nil {
		return err
	}
	// The archive is written in place: it is read and removed, never published.
	f, err := os.OpenFile(h.path(CodexArchive), os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return hostError(CodexArchive, err)
	}
	hash := sha256.New()
	var buffer [32 << 10]byte
	n, err := io.CopyBuffer(io.MultiWriter(f, hash), io.LimitReader(body, lim.Archive+1), buffer[:])
	err = errors.Join(err, f.Chmod(0o600), f.Close())
	switch {
	case err != nil:
		return hostError(CodexArchive, err)
	case n > lim.Archive:
		return machine.ErrTooLarge
	case "sha256:"+hex.EncodeToString(hash.Sum(nil)) != digest:
		return machine.ErrDigestMismatch
	}
	return nil
}

// ensureCodexParent makes the missing directories of a host path with mode 0755.
func (h *Host) ensureCodexParent(hostPath string) error {
	info, err := os.Lstat(h.path(hostPath))
	if err == nil {
		if !info.IsDir() {
			return hostError(hostPath, fs.ErrInvalid)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(hostPath) == hostPath {
		return hostError(hostPath, err)
	}
	if err := h.ensureCodexParent(filepath.Dir(hostPath)); err != nil {
		return err
	}
	if err := os.Mkdir(h.path(hostPath), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return hostError(hostPath, err)
	}
	return h.mode(hostPath, 0o755)
}

func (h *Host) unpackCodex(lim CodexLimits) (err error) {
	archive, err := os.Open(h.path(CodexArchive))
	if err != nil {
		return hostError(CodexArchive, err)
	}
	defer func() {
		_ = archive.Close()
		if _, removeErr := h.remove(CodexArchive); err == nil {
			err = removeErr
		}
	}()
	if err := h.ensureCodexParent(filepath.Dir(CodexStaging)); err != nil {
		return err
	}
	if err := os.Mkdir(h.path(CodexStaging), 0o700); err != nil {
		return hostError(CodexStaging, err)
	}
	if err := h.mode(CodexStaging, 0o755); err != nil {
		return err
	}
	staging, err := os.OpenRoot(h.path(CodexStaging))
	if err != nil {
		return hostError(CodexStaging, err)
	}
	defer func() { _ = staging.Close() }()
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return hostError(CodexArchive, err)
	}
	defer func() { _ = gz.Close() }()
	u := codexUnpack{root: staging, lim: lim}
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return hostError(CodexArchive, err)
		}
		if err := u.entry(header, tr); err != nil {
			return err
		}
	}
}

type codexUnpack struct {
	root     *os.Root
	lim      CodexLimits
	entries  int
	unpacked int64
	buffer   [32 << 10]byte
}

func (u *codexUnpack) count() error {
	u.entries++
	if u.entries > u.lim.Entries {
		return machine.ErrTooLarge
	}
	return nil
}

func (u *codexUnpack) entry(header *tar.Header, body io.Reader) error {
	if err := u.count(); err != nil {
		return err
	}
	name := path.Clean(header.Name)
	if strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") {
		return ErrCodexEntry
	}
	switch header.Typeflag {
	case tar.TypeDir:
		if name == "." {
			return nil
		}
		return u.directory(name, false)
	case tar.TypeReg:
		if name == "." {
			return ErrCodexEntry
		}
		u.unpacked += header.Size
		if header.Size < 0 || u.unpacked > u.lim.Unpacked {
			return machine.ErrTooLarge
		}
		if err := u.parents(name); err != nil {
			return err
		}
		return u.file(name, header.FileInfo().Mode().Perm()&0o755, body)
	default:
		return ErrCodexEntry
	}
}

// parents makes each missing directory on the way to name, counting each made.
func (u *codexUnpack) parents(name string) error {
	dir := path.Dir(name)
	if dir == "." {
		return nil
	}
	return u.directory(dir, true)
}

func (u *codexUnpack) directory(name string, counted bool) error {
	if err := u.parents(name); err != nil {
		return err
	}
	info, err := u.root.Lstat(name)
	switch {
	case err == nil && info.IsDir():
		return nil
	case err == nil:
		return ErrCodexEntry
	case !errors.Is(err, fs.ErrNotExist):
		return hostError(filepath.Join(CodexStaging, name), err)
	}
	if counted {
		if err := u.count(); err != nil {
			return err
		}
	}
	if err := u.root.Mkdir(name, 0o700); err != nil {
		return hostError(filepath.Join(CodexStaging, name), err)
	}
	if err := u.root.Chmod(name, 0o755); err != nil {
		return hostError(filepath.Join(CodexStaging, name), err)
	}
	return nil
}

func (u *codexUnpack) file(name string, mode fs.FileMode, body io.Reader) error {
	if _, err := u.root.Lstat(name); err == nil {
		return ErrCodexEntry
	} else if !errors.Is(err, fs.ErrNotExist) {
		return hostError(filepath.Join(CodexStaging, name), err)
	}
	f, err := u.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return hostError(filepath.Join(CodexStaging, name), err)
	}
	_, err = io.CopyBuffer(struct{ io.Writer }{f}, body, u.buffer[:])
	if err == nil {
		err = errors.Join(f.Chmod(mode), f.Sync())
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return hostError(filepath.Join(CodexStaging, name), err)
	}
	return nil
}

func (h *Host) checkCodexProgram(hostPath string) error {
	info, err := os.Lstat(h.path(hostPath))
	if err != nil || !info.Mode().IsRegular() {
		return hostError(hostPath, machine.ErrNotExecutable)
	}
	f, err := os.Open(h.path(hostPath))
	if err != nil {
		return hostError(hostPath, err)
	}
	defer func() { _ = f.Close() }()
	var magic [len(elfMagic)]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil || string(magic[:]) != elfMagic {
		return hostError(hostPath, machine.ErrNotExecutable)
	}
	return nil
}

// swapCodex moves the staging tree to CodexDir, reporting whether it exchanged an old tree.
func (h *Host) swapCodex() (bool, error) {
	dir, staging := h.path(CodexDir), h.path(CodexStaging)
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Rename(staging, dir); err != nil {
			return false, hostError(CodexDir, err)
		}
		return false, nil
	case err != nil:
		return false, hostError(CodexDir, err)
	case !info.IsDir():
		return false, hostError(CodexDir, fs.ErrInvalid)
	}
	if err := unix.Renameat2(unix.AT_FDCWD, staging, unix.AT_FDCWD, dir, unix.RENAME_EXCHANGE); err != nil {
		return false, hostError(CodexDir, err)
	}
	return true, nil
}

func (h *Host) applyCodex(ctx context.Context) {
	err := h.reconcileCodex(ctx)
	if ownErr := h.ownCodex(ctx); err == nil {
		err = ownErr
	}
	if err == nil {
		return
	}
	h.codexFailure = packageFailure{at: h.env.Now(), seen: true}
	if h.env.Stderr != nil {
		line := strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error())
		_, _ = fmt.Fprintf(h.env.Stderr, "accountsd: %s: %s\n", DiagCodex, line)
	}
}

func (h *Host) reconcileCodex(ctx context.Context) error {
	now := h.env.Now()
	failure := h.codexFailure
	if failure.seen && !now.Before(failure.at) && now.Before(failure.at.Add(PackageRetry)) {
		return nil
	}
	h.codexFailure = packageFailure{}
	installed, _ := h.codexInstalled()
	stamp, stampErr := h.readBounded(CodexStamp)
	if !installed || stampErr != nil || stampUpgradeDue(string(stamp), h.env.Now, PackageUpgradeInterval) {
		err := InstallCodex(ctx, h.env, CodexLimits{Archive: MaxCodexBytes, Unpacked: MaxCodexUnpackedBytes, Entries: MaxCodexEntries})
		if err == nil || installed {
			text := h.env.Now().UTC().Truncate(time.Second).Format(time.RFC3339) + "\n"
			if _, stampErr := h.writeAtomic(CodexStamp, []byte(text), 0o644); err == nil {
				err = stampErr
			}
		}
		if err != nil {
			return err
		}
	}
	for _, program := range CodexPrograms() {
		link := filepath.Join(CodexLinkDir, program)
		if err := h.replaceLink(link, filepath.Join(CodexDir, "bin", program)); err != nil {
			return err
		}
		if err := h.ownPackagePath(ctx, link); err != nil {
			return err
		}
	}
	return nil
}

// ownCodex applies the isolation rule to Codex's state files and, when installed, its tree.
func (h *Host) ownCodex(ctx context.Context) error {
	for _, path := range []string{CodexDigest, CodexStamp} {
		if err := h.secure(ctx, path); err != nil {
			return err
		}
	}
	if installed, _ := h.codexInstalled(); !installed {
		return nil
	}
	if err := h.secure(ctx, CodexDir); err != nil {
		return err
	}
	visited := 0
	return h.ownCodexTree(ctx, CodexDir, &visited)
}

func (h *Host) ownCodexTree(ctx context.Context, dir string, visited *int) error {
	d, err := os.Open(h.path(dir))
	if err != nil {
		return hostError(dir, err)
	}
	defer func() { _ = d.Close() }()
	for {
		// Every name held, here and in the directories above, was read and counted, and each
		// is dropped once visited; reading no more than one past the bound in all keeps the
		// names held within MaxCodexEntries but for the one read that finds the tree too large.
		entries, err := d.ReadDir(min(ReadBatch, MaxCodexEntries-*visited+1))
		*visited += len(entries)
		if *visited > MaxCodexEntries {
			return hostError(CodexDir, machine.ErrTooLarge)
		}
		for i, entry := range entries {
			entries[i] = nil
			child := filepath.Join(dir, entry.Name())
			if err := h.secure(ctx, child); err != nil {
				return err
			}
			if entry.IsDir() {
				if err := h.ownCodexTree(ctx, child, visited); err != nil {
					return err
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return hostError(dir, err)
		}
	}
}
