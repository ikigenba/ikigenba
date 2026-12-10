package linux_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	codexAarch64Asset = "codex-package-aarch64-unknown-linux-musl.tar.gz"
	codexX86Asset     = "codex-package-x86_64-unknown-linux-musl.tar.gz"
	codexSumsURL      = linux.CodexReleaseURL + linux.CodexSumsAsset
	codexAarch64URL   = linux.CodexReleaseURL + codexAarch64Asset
	codexRM           = "rm -r -f --one-file-system -- "
)

var codexTestLimits = linux.CodexLimits{Archive: 1 << 20, Unpacked: 1 << 20, Entries: 100}

// codexFixture is a package fixture whose Fetch answers the Codex release from memory.
type codexFixture struct {
	*packageFixture
	timeline []string
	bodies   map[string]func() io.ReadCloser
	failures map[string]error
}

func newCodexFixture(t *testing.T, arch string) *codexFixture {
	t.Helper()
	f := &codexFixture{packageFixture: newPackageFixture(t), bodies: map[string]func() io.ReadCloser{},
		failures: map[string]error{}}
	f.observe = func(c linux.Command) {
		f.timeline = append(f.timeline, strings.Join(append([]string{c.Name}, c.Args...), " "))
	}
	f.env.Fetch = func(ctx context.Context, url string) (io.ReadCloser, error) {
		f.fetches = append(f.fetches, url)
		f.timeline = append(f.timeline, "fetch "+url)
		bound := linux.InstallTimeout
		if !strings.HasPrefix(url, linux.CodexReleaseURL) || url == codexSumsURL {
			bound = linux.FetchTimeout
		}
		checkPackageDeadline(ctx, t, bound)
		if err, ok := f.failures[url]; ok {
			return nil, err
		}
		if body, ok := f.bodies[url]; ok {
			return body(), nil
		}
		if !strings.HasPrefix(url, linux.CodexReleaseURL) {
			return io.NopCloser(strings.NewReader("fixture key")), nil
		}
		return nil, errors.New("fixture has no body for the URL")
	}
	if arch != "" {
		f.put(linux.CodexArchFile, arch, 0o644)
	}
	f.removeCodex()
	f.host = linux.New(f.env)
	return f
}

// removeCodex takes away every Codex path putPackageStamps made.
func (f *codexFixture) removeCodex() {
	f.t.Helper()
	for _, path := range append(quietCodexPaths()[:3], linux.CodexDir, linux.CodexDigest, linux.CodexStamp) {
		if err := os.RemoveAll(f.path(path)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *codexFixture) reset() {
	f.resetCycle()
	f.timeline = nil
}

func (f *codexFixture) applyCycle() {
	f.t.Helper()
	f.reset()
	f.apply(protocol.DesiredState{DataVolume: "vol-12345678"})
}

func (f *codexFixture) serveBytes(url string, body []byte) {
	f.bodies[url] = func() io.ReadCloser { return io.NopCloser(bytes.NewReader(body)) }
}

// serve answers the SUMS file listing archive for aarch64 and the asset with archive.
func (f *codexFixture) serve(archive []byte) string {
	digest := codexDigestOf(archive)
	f.serveBytes(codexSumsURL, []byte(codexSums(digest)))
	f.serveBytes(codexAarch64URL, archive)
	return digest
}

func (f *codexFixture) install(lim linux.CodexLimits) error {
	f.t.Helper()
	return linux.InstallCodex(f.t.Context(), f.env, lim)
}

func (f *codexFixture) expectNoLeftovers() {
	f.t.Helper()
	f.expectAbsent(linux.CodexStaging)
	f.expectAbsent(linux.CodexArchive)
}

// putTree puts a hand-made tree at CodexDir.
func (f *codexFixture) putTree() {
	f.t.Helper()
	f.put(linux.CodexDir+"/bin/codex", "\x7fELF old", 0o755)
	f.put(linux.CodexDir+"/by-hand/notes", "kept by hand", 0o644)
}

// codexSums lists digest for the aarch64 asset beside a line for another asset.
func codexSums(digest string) string {
	return strings.TrimPrefix(digest, "sha256:") + "  " + codexAarch64Asset + "\n" +
		strings.Repeat("ab", 32) + "  " + codexX86Asset + "\n"
}

func codexDigestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

type codexEntry struct {
	name string
	kind byte
	mode int64
	body string
	link string
}

func codexFile(name, body string, mode int64) codexEntry {
	return codexEntry{name: name, kind: tar.TypeReg, mode: mode, body: body}
}

func codexDirectory(name string) codexEntry {
	return codexEntry{name: name, kind: tar.TypeDir, mode: 0o755}
}

// codexEntries is a package shaped like a Codex release.
func codexEntries() []codexEntry {
	return []codexEntry{
		codexDirectory("bin/"),
		codexFile("bin/codex", "\x7fELF codex", 0o755),
		codexFile("bin/codex-code-mode-host", "\x7fELF host", 0o755),
		codexFile("bin/codex-exec-server", "\x7fELF server", 0o755),
		codexFile("codex-package.json", "{}\n", 0o644),
		codexDirectory("codex-path/"),
		codexFile("codex-path/rg", "\x7fELF rg", 0o755),
		codexFile("codex-resources/bwrap", "\x7fELF bwrap", 0o755),
	}
}

func codexArchive(t *testing.T, entries ...codexEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Typeflag: entry.kind, Mode: entry.mode, Linkname: entry.link,
			Size: int64(len(entry.body)), ModTime: time.Unix(1, 0)}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, entry.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// codexDeclaring is an archive whose only header declares a file of size bytes it never holds.
func codexDeclaring(t *testing.T, size int64) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "huge", Typeflag: tar.TypeReg, Mode: 0o644, Size: size}); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// codexTree lists a tree's entries: kind, permission bits and, for a file, its bytes.
func codexTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := filepath.WalkDir(dir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if full == dir {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(dir, full)
		switch {
		case info.IsDir():
			tree[name] = fmt.Sprintf("dir %o", info.Mode()&fs.ModePerm|info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky))
		case info.Mode().IsRegular():
			data, err := root.ReadFile(name)
			if err != nil {
				return err
			}
			tree[name] = fmt.Sprintf("file %o %s", info.Mode()&fs.ModePerm|info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky), data)
		default:
			tree[name] = "other " + info.Mode().String()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return tree
}

// wantCodexTree is the tree the entries unpack to: directories 0755, files with their bits masked by 0755.
func wantCodexTree(entries []codexEntry) map[string]string {
	tree := map[string]string{}
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.name, "/")
		for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
			tree[dir] = "dir 755"
		}
		if entry.kind == tar.TypeDir {
			tree[name] = "dir 755"
		} else {
			tree[name] = fmt.Sprintf("file %o %s", entry.mode&0o755, entry.body)
		}
	}
	return tree
}

func expectTree(t *testing.T, got, want map[string]string) {
	t.Helper()
	for name, entry := range want {
		if got[name] != entry {
			t.Errorf("%s = %q, want %q", name, got[name], entry)
		}
	}
	for name, entry := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected entry %s (%s)", name, entry)
		}
	}
}

func TestCodexConstants(t *testing.T) {
	// R-NZU6-3KEI R-O122-HC57
	const releaseURL, sums, arch, dir, staging string = linux.CodexReleaseURL, linux.CodexSumsAsset, linux.CodexArchFile,
		linux.CodexDir, linux.CodexStaging
	const archive, digest, stamp, linkDir string = linux.CodexArchive, linux.CodexDigest, linux.CodexStamp, linux.CodexLinkDir
	if releaseURL != "https://github.com/openai/codex/releases/latest/download/" || sums != "codex-package_SHA256SUMS" ||
		arch != "/proc/sys/kernel/arch" || dir != "/opt/codex" || staging != "/opt/.codex.new" ||
		archive != "/var/lib/accountsd/codex.tar.gz" || digest != "/var/lib/accountsd/codex.digest" ||
		stamp != "/var/lib/accountsd/codex-upgraded" || linkDir != "/usr/local/bin" {
		t.Fatal("unexpected Codex paths")
	}
	programs := linux.CodexPrograms()
	if !slices.Equal(programs, []string{"codex", "codex-code-mode-host", "codex-exec-server"}) {
		t.Fatalf("CodexPrograms() = %v", programs)
	}
	programs[0] = "changed"
	if again := linux.CodexPrograms(); again[0] != "codex" || &again[0] == &programs[0] {
		t.Fatal("CodexPrograms shares its slice between calls")
	}
	// Untyped constants: each takes the type of the variable it is assigned to, int as well as int64.
	var archiveBytes, unpacked int64 = linux.MaxCodexBytes, linux.MaxCodexUnpackedBytes
	var entries, sumsBytes int64 = linux.MaxCodexEntries, linux.MaxSumsBytes
	asInt := func(n int) int { return n }
	archiveInt, unpackedInt := asInt(linux.MaxCodexBytes), asInt(linux.MaxCodexUnpackedBytes)
	entriesInt, sumsInt := asInt(linux.MaxCodexEntries), asInt(linux.MaxSumsBytes)
	if archiveBytes != 1<<30 || unpacked != 4<<30 || entries != 10000 || sumsBytes != 64<<10 ||
		archiveInt != 1<<30 || unpackedInt != 4<<30 || entriesInt != 10000 || sumsInt != 64<<10 {
		t.Fatal("unexpected Codex bounds")
	}
}

// codexInstaller is InstallCodex's signature; converting to it proves the signature.
type codexInstaller func(context.Context, linux.Env, linux.CodexLimits) error

func TestCodexCopy(t *testing.T) {
	// R-O3HV-8VML R-5KZU-ZRO6
	const diag string = linux.DiagCodex
	if diag == "" || strings.ContainsAny(diag, "\r\n") ||
		slices.Contains([]string{linux.DiagClaudeCode, linux.DiagNode, linux.DiagBrowser, linux.DiagRex, linux.DiagZram}, diag) {
		t.Fatalf("DiagCodex %q is empty, spans lines or matches another diagnostic", diag)
	}
	others := []error{
		nil, linux.ErrClaudeKey, linux.ErrNodeKey, linux.ErrBrowserKey, linux.ErrRexKey, linux.ErrTemplate,
		machine.ErrNoDataVolume, machine.ErrDigestMismatch, machine.ErrNotExecutable, machine.ErrTooLarge,
		machine.ErrIdentity, machine.ErrInvalidState, machine.ErrNotSynced, machine.ErrNoSnapshot,
		machine.ErrFolderTaken, machine.ErrRemovalPending,
	}
	codex := []error{linux.ErrCodexArch, linux.ErrCodexSums, linux.ErrCodexEntry}
	for i, err := range codex {
		if slices.Contains(others, err) || slices.Contains(codex[i+1:], err) {
			t.Fatalf("Codex error %v is nil or matches another error", err)
		}
		for _, other := range others[1:] {
			if errors.Is(err, other) || errors.Is(other, err) {
				t.Fatalf("Codex error %v matches %v", err, other)
			}
		}
	}
	install := codexInstaller(linux.InstallCodex)
	var archive, unpacked int64
	var entries int
	limits := linux.CodexLimits{Archive: archive, Unpacked: unpacked, Entries: entries}
	if install == nil || limits != (linux.CodexLimits{}) {
		t.Fatal("unexpected InstallCodex or CodexLimits")
	}
}

func TestInstallCodexInstalls(t *testing.T) {
	// R-5KZU-ZRO6 R-XKS7-T8WR R-XN80-KSE5 R-XPNT-CBVJ R-XQVP-Q3M8 R-OD92-B1K5 R-OEGY-OTAU R-XOFW-YK4U R-VS5J-JELY R-VOHU-E3DV
	for _, arch := range []string{"aarch64\n", " \taarch64\r\n", "x86_64\n"} {
		t.Run(strings.TrimSpace(arch), func(t *testing.T) {
			f := newCodexFixture(t, arch)
			entries := codexEntries()
			archive := codexArchive(t, entries...)
			asset := codexAarch64Asset
			if strings.Contains(arch, "x86_64") {
				asset = codexX86Asset
			}
			digest := codexDigestOf(archive)
			other := codexX86Asset
			if asset == codexX86Asset {
				other = codexAarch64Asset
			}
			f.serveBytes(codexSumsURL, []byte(strings.Repeat("cd", 32)+"  "+other+"\n"+
				strings.TrimPrefix(digest, "sha256:")+"  "+asset+"\n"))
			f.serveBytes(linux.CodexReleaseURL+other, []byte("the other asset"))
			var during []string
			f.bodies[linux.CodexReleaseURL+asset] = func() io.ReadCloser {
				return io.NopCloser(&watchedReader{data: archive, watch: func() {
					// The archive is written in place, mode 0600, and nothing is unpacked before it is checked.
					if info, err := os.Lstat(f.path(linux.CodexArchive)); err != nil || info.Mode().Perm() != 0o600 {
						during = append(during, fmt.Sprintf("archive while fetching: %v %v", info, err))
					}
					if _, err := os.Lstat(f.path(linux.CodexStaging)); !errors.Is(err, fs.ErrNotExist) {
						during = append(during, "staging made before the digest matched")
					}
				}})
			}
			if err := f.install(codexTestLimits); err != nil {
				t.Fatal(err)
			}
			if len(during) != 0 {
				t.Fatal(during)
			}
			f.expectFetches(codexSumsURL, linux.CodexReleaseURL+asset)
			expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(entries))
			f.expectMode(linux.CodexDir, 0o755)
			f.expectFile(linux.CodexDigest, digest+"\n", 0o644)
			f.expectNoLeftovers()
			if len(f.commands) != 0 {
				t.Fatalf("a fresh install ran %v", f.commands)
			}
			for _, dir := range []string{"/opt", "/var/lib/accountsd"} {
				names, err := os.ReadDir(f.path(dir))
				if err != nil {
					t.Fatal(err)
				}
				for _, name := range names {
					if strings.HasPrefix(name.Name(), ".accountsd-") {
						t.Fatalf("temporary file %s left in %s", name.Name(), dir)
					}
				}
			}

			before := snapshotApplyHost(t, f.root)
			f.reset()
			if err := f.install(codexTestLimits); err != nil {
				t.Fatal(err)
			}
			f.expectFetches(codexSumsURL)
			assertHostChanges(t, before, snapshotApplyHost(t, f.root), nil)
			if len(f.commands) != 0 {
				t.Fatalf("a current install ran %v", f.commands)
			}
		})
	}
}

// watchedReader calls watch before each read after the first.
type watchedReader struct {
	data  []byte
	reads int
	watch func()
	fail  error
}

func (r *watchedReader) Read(p []byte) (int, error) {
	if r.reads > 0 && r.watch != nil {
		r.watch()
	}
	r.reads++
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p[:min(len(p), max(1, len(r.data)/2))], r.data)
	r.data = r.data[n:]
	if r.fail != nil && r.reads > 1 {
		return n, r.fail
	}
	return n, nil
}

func TestInstallCodexArchitecture(t *testing.T) {
	// R-XKS7-T8WR
	for name, contents := range map[string]*string{
		"riscv64": ptr("riscv64\n"), "absent": nil, "empty": ptr(""), "aarch64 inside": ptr("aarch64 x\n"),
		"longer than MaxCapture": ptr("aarch64" + strings.Repeat(" ", linux.MaxCapture)),
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t, "")
			if contents != nil {
				f.put(linux.CodexArchFile, *contents, 0o644)
			}
			f.serve(codexArchive(t, codexEntries()...))
			f.putTree()
			f.put(linux.CodexStaging+"/left", "left by an earlier call", 0o644)
			before := snapshotApplyHost(t, f.root)
			err := f.install(codexTestLimits)
			if !errors.Is(err, linux.ErrCodexArch) {
				t.Fatalf("InstallCodex = %v, want ErrCodexArch", err)
			}
			f.expectFetches()
			if len(f.commands) != 0 {
				t.Fatalf("ran %v", f.commands)
			}
			assertHostChanges(t, before, snapshotApplyHost(t, f.root), nil)
		})
	}
}

func ptr(s string) *string { return &s }

func TestInstallCodexClearsLeftovers(t *testing.T) {
	// R-O75K-E6UO
	t.Run("removed", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.put(linux.CodexStaging+"/bin/codex", "half a tree", 0o644)
		f.put(linux.CodexArchive, "half an archive", 0o600)
		f.serve(codexArchive(t, codexEntries()...))
		var seen []string
		f.observe = func(c linux.Command) {
			call := strings.Join(append([]string{c.Name}, c.Args...), " ")
			seen = append(seen, fmt.Sprintf("%s after %d fetches", call, len(f.fetches)))
		}
		if err := f.install(codexTestLimits); err != nil {
			t.Fatal(err)
		}
		if want := []string{codexRM + f.path(linux.CodexStaging) + " after 0 fetches"}; !slices.Equal(seen, want) {
			t.Fatalf("commands = %v, want %v", seen, want)
		}
		f.expectNoLeftovers()
		expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(codexEntries()))
	})
	t.Run("rm fails", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.put(linux.CodexStaging+"/bin/codex", "half a tree", 0o644)
		f.serve(codexArchive(t, codexEntries()...))
		f.answer = func(call string) (linux.Result, bool) {
			return linux.Result{ExitCode: 1, Stderr: []byte("busy")}, strings.HasPrefix(call, "rm ")
		}
		err := f.install(codexTestLimits)
		var commandErr *linux.CommandError
		if !errors.As(err, &commandErr) || commandErr.Label != "rm" || commandErr.Result.ExitCode != 1 ||
			string(commandErr.Result.Stderr) != "busy" {
			t.Fatalf("InstallCodex = %v, want the rm failure", err)
		}
		f.expectFetches()
	})
	t.Run("rm leaves the tree", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.put(linux.CodexStaging+"/bin/codex", "half a tree", 0o644)
		f.serve(codexArchive(t, codexEntries()...))
		f.answer = func(call string) (linux.Result, bool) { return linux.Result{}, strings.HasPrefix(call, "rm ") }
		err := f.install(codexTestLimits)
		var commandErr *linux.CommandError
		if err == nil || errors.As(err, &commandErr) || !strings.Contains(err.Error(), linux.CodexStaging) {
			t.Fatalf("InstallCodex = %v, want a filesystem failure naming the staging tree", err)
		}
		f.expectFetches()
	})
	t.Run("archive cannot be removed", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.put(linux.CodexArchive+"/inside", "a directory in the archive's place", 0o644)
		f.serve(codexArchive(t, codexEntries()...))
		err := f.install(codexTestLimits)
		if err == nil || !strings.Contains(err.Error(), linux.CodexArchive) {
			t.Fatalf("InstallCodex = %v, want a filesystem failure naming the archive", err)
		}
		f.expectFetches()
	})
}

func TestInstallCodexSums(t *testing.T) {
	// R-XN80-KSE5
	archive := codexArchive(t, codexEntries()...)
	digest := strings.TrimPrefix(codexDigestOf(archive), "sha256:")
	other := strings.Repeat("0123456789abcdef", 4)
	t.Run("takes the host's line", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.serveBytes(codexAarch64URL, archive)
		closed := 0
		body := other + "  " + codexX86Asset + "\n" + other + "  codex-package_SHA256SUMS.sig\n" +
			other + "  x" + codexAarch64Asset + "\n" + other + "  " + codexAarch64Asset + ".sigstore\n" +
			digest + "  " + codexAarch64Asset
		f.bodies[codexSumsURL] = func() io.ReadCloser {
			return closeCounter{Reader: strings.NewReader(body), closed: &closed}
		}
		if err := f.install(codexTestLimits); err != nil {
			t.Fatal(err)
		}
		f.expectFetches(codexSumsURL, codexAarch64URL)
		if closed != 1 {
			t.Fatalf("SUMS body closed %d times", closed)
		}
	})
	line := func(hexDigits string) string { return hexDigits + "  " + codexAarch64Asset + "\n" }
	t.Run("a body of exactly MaxSumsBytes", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.serveBytes(codexAarch64URL, archive)
		f.serveBytes(codexSumsURL, []byte(line(digest)+strings.Repeat("#", linux.MaxSumsBytes-len(line(digest)))))
		if err := f.install(codexTestLimits); err != nil {
			t.Fatal(err)
		}
		f.expectFetches(codexSumsURL, codexAarch64URL)
	})
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"listed twice":      {body: line(digest) + line(digest), want: linux.ErrCodexSums},
		"not listed":        {body: other + "  " + codexX86Asset + "\n", want: linux.ErrCodexSums},
		"63 digits":         {body: line(digest[:63]), want: linux.ErrCodexSums},
		"uppercase digits":  {body: line(strings.ToUpper(digest)), want: linux.ErrCodexSums},
		"space in digest":   {body: "x " + line(digest), want: linux.ErrCodexSums},
		"CR in the line":    {body: digest + "  " + codexAarch64Asset + "\r\n", want: linux.ErrCodexSums},
		"too large":         {body: line(digest) + strings.Repeat("#", linux.MaxSumsBytes), want: machine.ErrTooLarge},
		"empty":             {body: "", want: linux.ErrCodexSums},
		"fetch fails":       {},
		"body cannot read":  {body: line(digest)},
		"listed after junk": {body: strings.Repeat("x", 100) + "\n" + line(digest) + line(digest), want: linux.ErrCodexSums},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t, "aarch64\n")
			f.serveBytes(codexAarch64URL, archive)
			switch name {
			case "fetch fails":
			case "body cannot read":
				f.bodies[codexSumsURL] = func() io.ReadCloser {
					return io.NopCloser(&watchedReader{data: []byte(tc.body), fail: errors.New("connection reset")})
				}
			default:
				f.serveBytes(codexSumsURL, []byte(tc.body))
			}
			before := snapshotApplyHost(t, f.root)
			err := f.install(codexTestLimits)
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("InstallCodex = %v, want %v", err, tc.want)
			}
			f.expectFetches(codexSumsURL)
			assertHostChanges(t, before, snapshotApplyHost(t, f.root), nil)
		})
	}
}

type closeCounter struct {
	io.Reader
	closed *int
}

func (c closeCounter) Close() error {
	*c.closed++
	return nil
}

func TestInstallCodexArchiveChecks(t *testing.T) {
	// R-XPNT-CBVJ R-XS3M-3VCX
	t.Run("too large", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		body := bytes.Repeat([]byte("x"), 1025)
		f.serve(body)
		err := f.install(linux.CodexLimits{Archive: 1024, Unpacked: 1 << 20, Entries: 100})
		if !errors.Is(err, machine.ErrTooLarge) {
			t.Fatalf("InstallCodex = %v, want ErrTooLarge", err)
		}
		f.expectNoLeftovers()
	})
	t.Run("at the bound", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		archive := codexArchive(t, codexEntries()...)
		f.serve(archive)
		if err := f.install(linux.CodexLimits{Archive: int64(len(archive)), Unpacked: 1 << 20, Entries: 100}); err != nil {
			t.Fatal(err)
		}
	})
	for _, name := range []string{"digest differs", "body fails half-way", "fetch fails", "link entry"} {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t, "aarch64\n")
			f.putTree()
			f.put(linux.CodexDigest, quietCodexDigest+"\n", 0o644)
			entries := codexEntries()
			switch name {
			case "digest differs":
				entries = append(entries, codexEntry{name: "bin/x", kind: tar.TypeSymlink, link: "/etc/passwd", mode: 0o777})
				archive := codexArchive(t, entries...)
				f.serve(archive)
				listed := []byte(strings.TrimPrefix(codexDigestOf(archive), "sha256:"))
				// One hex digit off.
				if listed[63] == '0' {
					listed[63] = '1'
				} else {
					listed[63] = '0'
				}
				f.serveBytes(codexSumsURL, []byte(string(listed)+"  "+codexAarch64Asset+"\n"))
			case "body fails half-way":
				archive := codexArchive(t, entries...)
				f.serve(archive)
				f.bodies[codexAarch64URL] = func() io.ReadCloser {
					return io.NopCloser(&watchedReader{data: archive, fail: errors.New("connection reset")})
				}
			case "fetch fails":
				f.serve(codexArchive(t, entries...))
				delete(f.bodies, codexAarch64URL)
			case "link entry":
				entries = append(entries, codexEntry{name: "bin/x", kind: tar.TypeSymlink, link: "/etc/passwd", mode: 0o777})
				f.serve(codexArchive(t, entries...))
			}
			before := snapshotApplyHost(t, f.root)
			err := f.install(codexTestLimits)
			switch {
			case name == "digest differs" && (!errors.Is(err, machine.ErrDigestMismatch) || errors.Is(err, linux.ErrCodexEntry)):
				t.Fatalf("InstallCodex = %v, want ErrDigestMismatch alone", err)
			case name == "link entry" && !errors.Is(err, linux.ErrCodexEntry):
				t.Fatalf("InstallCodex = %v, want ErrCodexEntry", err)
			case err == nil:
				t.Fatal("InstallCodex succeeded")
			}
			if name != "link entry" && len(f.commands) != 0 {
				t.Fatalf("ran %v before the digest matched", f.commands)
			}
			f.expectFetches(codexSumsURL, codexAarch64URL)
			f.expectNoLeftovers()
			assertHostChanges(t, before, snapshotApplyHost(t, f.root), nil)
		})
	}
}

func TestInstallCodexUnpacks(t *testing.T) {
	// R-XQVP-Q3M8 R-OD92-B1K5 R-OEGY-OTAU
	// The process umask is process-wide, so this test does not run in parallel.
	previous := syscall.Umask(0o077)
	defer syscall.Umask(previous)
	f := newCodexFixture(t, "aarch64\n")
	entries := []codexEntry{
		{name: "./", kind: tar.TypeDir, mode: 0o700},
		codexFile("bin/codex", "\x7fELF codex", 0o4777),
		codexFile("bin/codex-exec-server", "\x7fELF server", 0o600),
		codexFile("bin/codex-code-mode-host", "\x7fELF host", 0o2775),
		{name: "share/", kind: tar.TypeDir, mode: 0o1777},
		codexFile("share/../notes", "cleaned name", 0o640),
	}
	f.serve(codexArchive(t, entries...))
	if err := f.install(codexTestLimits); err != nil {
		t.Fatal(err)
	}
	expectTree(t, codexTree(t, f.path(linux.CodexDir)), map[string]string{
		"bin": "dir 755", "share": "dir 755", "notes": "file 640 cleaned name",
		"bin/codex":                "file 755 \x7fELF codex",
		"bin/codex-exec-server":    "file 600 \x7fELF server",
		"bin/codex-code-mode-host": "file 755 \x7fELF host",
	})
	f.expectMode(linux.CodexDir, 0o755)
	f.expectNoLeftovers()
}

func TestInstallCodexRefusesEntries(t *testing.T) {
	// R-XQVP-Q3M8 R-XS3M-3VCX
	small := linux.CodexLimits{Archive: 1 << 20, Unpacked: 100, Entries: 3}
	programs := codexEntries()[1:4]
	for name, tc := range map[string]struct {
		entries []codexEntry
		archive func(*testing.T) []byte
		lim     linux.CodexLimits
		want    error
	}{
		"climbs out":          {entries: append(slices.Clone(programs), codexFile("bin/../../etc/passwd", "root", 0o644)), want: linux.ErrCodexEntry},
		"absolute":            {entries: append(slices.Clone(programs), codexFile("/etc/passwd", "root", 0o644)), want: linux.ErrCodexEntry},
		"parent":              {entries: []codexEntry{codexDirectory("../")}, want: linux.ErrCodexEntry},
		"symbolic link":       {entries: append(slices.Clone(programs), codexEntry{name: "bin/x", kind: tar.TypeSymlink, link: "codex"}), want: linux.ErrCodexEntry},
		"hard link":           {entries: append(slices.Clone(programs), codexEntry{name: "bin/x", kind: tar.TypeLink, link: "bin/codex"}), want: linux.ErrCodexEntry},
		"fifo":                {entries: []codexEntry{{name: "pipe", kind: tar.TypeFifo, mode: 0o644}}, want: linux.ErrCodexEntry},
		"device":              {entries: []codexEntry{{name: "null", kind: tar.TypeChar, mode: 0o644}}, want: linux.ErrCodexEntry},
		"file named dot":      {entries: []codexEntry{codexFile(".", "", 0o644)}, want: linux.ErrCodexEntry},
		"file twice":          {entries: append(slices.Clone(programs), codexFile("bin/codex", "\x7fELF again", 0o755)), want: linux.ErrCodexEntry},
		"directory on a file": {entries: append(slices.Clone(programs), codexDirectory("bin/codex/")), want: linux.ErrCodexEntry},
		"file under a file":   {entries: append(slices.Clone(programs), codexFile("bin/codex/x", "", 0o644)), want: linux.ErrCodexEntry},
		"declared too large":  {entries: []codexEntry{codexFile("big", strings.Repeat("x", 101), 0o644)}, lim: small, want: machine.ErrTooLarge},
		"sizes add up":        {entries: []codexEntry{codexFile("a", strings.Repeat("x", 60), 0o644), codexFile("b", strings.Repeat("x", 41), 0o644)}, lim: small, want: machine.ErrTooLarge},
		"fourth entry":        {entries: []codexEntry{codexFile("a", "", 0o644), codexFile("b", "", 0o644), codexFile("c", "", 0o644), codexFile("d", "", 0o644)}, lim: small, want: machine.ErrTooLarge},
		"made on the way":     {entries: []codexEntry{codexFile("a", "", 0o644), codexFile("a2/b/c", "", 0o644)}, lim: small, want: machine.ErrTooLarge},
		"not gzip":            {archive: func(*testing.T) []byte { return []byte("plain bytes, not a gzip stream") }},
		"gzip but not tar": {archive: func(t *testing.T) []byte {
			var buffer bytes.Buffer
			gz := gzip.NewWriter(&buffer)
			_, err := gz.Write(bytes.Repeat([]byte("not a tar header "), 64))
			if err := errors.Join(err, gz.Close()); err != nil {
				t.Fatal(err)
			}
			return buffer.Bytes()
		}},
		"missing program": {entries: codexEntries()[:3], want: machine.ErrNotExecutable},
		"script program": {entries: append([]codexEntry{codexFile("bin/codex", "#!/bin/sh\n", 0o755)}, codexEntries()[2:4]...),
			want: machine.ErrNotExecutable},
		"program is a directory": {entries: append([]codexEntry{codexDirectory("bin/codex/")}, codexEntries()[2:4]...),
			want: machine.ErrNotExecutable},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t, "aarch64\n")
			f.putTree()
			f.put(linux.CodexDigest, quietCodexDigest+"\n", 0o644)
			lim := tc.lim
			if lim == (linux.CodexLimits{}) {
				lim = codexTestLimits
			}
			var archive []byte
			if tc.archive != nil {
				archive = tc.archive(t)
			} else {
				archive = codexArchive(t, tc.entries...)
			}
			f.serve(archive)
			before := snapshotApplyHost(t, f.root)
			err := f.install(lim)
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("InstallCodex = %v, want %v", err, tc.want)
			}
			f.expectNoLeftovers()
			assertHostChanges(t, before, snapshotApplyHost(t, f.root), nil)
		})
	}
}

func TestInstallCodexBoundsTheTreeAsItUnpacks(t *testing.T) {
	// R-XQVP-Q3M8
	f := newCodexFixture(t, "aarch64\n")
	f.serve(codexArchive(t, codexFile("a", "", 0o644), codexFile("b/c", "", 0o644), codexFile("d", "data", 0o644)))
	var seen []string
	f.answer = func(call string) (linux.Result, bool) {
		if strings.HasPrefix(call, codexRM) {
			// The staging tree when the bound is passed, before the entry's bytes are written.
			for name, entry := range codexTree(t, f.path(linux.CodexStaging)) {
				seen = append(seen, name+" "+entry)
			}
		}
		return linux.Result{}, false
	}
	err := f.install(linux.CodexLimits{Archive: 1 << 20, Unpacked: 100, Entries: 3})
	if !errors.Is(err, machine.ErrTooLarge) {
		t.Fatalf("InstallCodex = %v, want ErrTooLarge", err)
	}
	slices.Sort(seen)
	if want := []string{"a file 644 ", "b dir 755", "b/c file 644 "}; !slices.Equal(seen, want) {
		t.Fatalf("staging tree at the bound = %q, want %q", seen, want)
	}
	f.expectNoLeftovers()
}

func TestInstallCodexDeclaredSizeCheckedBeforeBytes(t *testing.T) {
	// R-XQVP-Q3M8
	f := newCodexFixture(t, "aarch64\n")
	f.serve(codexDeclaring(t, 1<<40))
	if err := f.install(codexTestLimits); !errors.Is(err, machine.ErrTooLarge) {
		t.Fatalf("InstallCodex = %v, want ErrTooLarge", err)
	}
	f.expectNoLeftovers()
}

func TestInstallCodexSwaps(t *testing.T) {
	// R-OEGY-OTAU R-XS3M-3VCX
	t.Run("exchanges a tree", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putTree()
		digest := f.serve(codexArchive(t, codexEntries()...))
		if err := f.install(codexTestLimits); err != nil {
			t.Fatal(err)
		}
		expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(codexEntries()))
		f.expectFile(linux.CodexDigest, digest+"\n", 0o644)
		f.expectNoLeftovers()
		f.expectCalls(codexRM + f.path(linux.CodexStaging))
	})
	for _, kind := range []string{"symbolic link", "regular file"} {
		t.Run(kind, func(t *testing.T) {
			f := newCodexFixture(t, "aarch64\n")
			if kind == "symbolic link" {
				f.put("/opt/elsewhere/bin/codex", "\x7fELF elsewhere", 0o755)
				f.link(linux.CodexDir, "elsewhere")
			} else {
				f.put(linux.CodexDir, "a file", 0o644)
			}
			f.serve(codexArchive(t, codexEntries()...))
			before := snapshotApplyHost(t, f.root)
			err := f.install(codexTestLimits)
			if err == nil || !strings.Contains(err.Error(), linux.CodexDir) {
				t.Fatalf("InstallCodex = %v, want a filesystem failure naming CodexDir", err)
			}
			f.expectNoLeftovers()
			assertHostChanges(t, before, snapshotApplyHost(t, f.root), nil)
		})
	}
	t.Run("digest cannot be written", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putTree()
		f.put(linux.CodexDigest+"/inside", "a directory in the digest's place", 0o644)
		f.serve(codexArchive(t, codexEntries()...))
		if err := f.install(codexTestLimits); err == nil {
			t.Fatal("InstallCodex succeeded without its digest")
		}
		expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(codexEntries()))
		f.expectFile(linux.CodexDigest+"/inside", "a directory in the digest's place", 0o644)
	})
}
