package linux_test

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
)

const rexMask = "systemctl mask --now rex.service rex.socket rex-login-server.service rex-login-server.socket"

func TestRexPackagePins(t *testing.T) {
	// R-ICKV-ENLG
	const keyURL, fingerprint string = linux.RexKeyURL, linux.RexKeyFingerprint
	const keyFile, stamp string = linux.RexKeyFile, linux.RexStamp
	if keyURL != "https://pkgs.superlogical.com/rex/keys/rex.asc" ||
		fingerprint != "E28636AC71905C6DDE40C1EDFAA6B80F641307A7" ||
		keyFile != "/var/lib/accountsd/rex.asc" || stamp != "/var/lib/accountsd/rex-upgraded" {
		t.Fatal("unexpected Rex package pins")
	}
}

func TestRexDiagnostics(t *testing.T) {
	// R-IDSR-SFC5
	const diag string = linux.DiagRex
	if diag == "" || strings.ContainsAny(diag, "\r\n") ||
		slices.Contains([]string{linux.DiagClaudeCode, linux.DiagNode, linux.DiagBrowser, linux.DiagZram}, diag) {
		t.Fatalf("DiagRex %q is empty, spans lines or matches another diagnostic", diag)
	}
	reserved := []error{
		nil, linux.ErrClaudeKey, linux.ErrNodeKey, linux.ErrBrowserKey,
		machine.ErrNoDataVolume, machine.ErrDigestMismatch, machine.ErrNotExecutable, machine.ErrTooLarge,
		machine.ErrIdentity, machine.ErrInvalidState, machine.ErrNotSynced, machine.ErrNoSnapshot,
		machine.ErrFolderTaken, machine.ErrRemovalPending,
	}
	if slices.Contains(reserved, linux.ErrRexKey) {
		t.Fatalf("ErrRexKey %v is nil or matches another error", linux.ErrRexKey)
	}
}

func TestRexKeyFileHeldThroughDNF(t *testing.T) {
	// R-XEOP-WE7A R-VN9Y-0BN6
	rex := clientPackages[2]
	const fetched = "rex key as fetched"
	for _, verb := range []string{"install", "upgrade"} {
		for _, exit := range []int{0, 1} {
			t.Run(fmt.Sprintf("%s exit %d", verb, exit), func(t *testing.T) {
				f := newPackageFixture(t)
				if verb == "upgrade" {
					f.put(rex.stamp, "upgrade due\n", 0o644)
				}
				f.body = func(url string) (io.ReadCloser, error) {
					if url == linux.RexKeyURL {
						return io.NopCloser(strings.NewReader(fetched)), nil
					}
					return io.NopCloser(strings.NewReader("fixture key")), nil
				}
				seen := false
				f.answer = func(call string) (linux.Result, bool) {
					switch call {
					case rex.packageQuery():
						if verb == "install" {
							return linux.Result{ExitCode: 1}, true
						}
					case rex.dnf(verb):
						data, err := os.ReadFile(f.path(linux.RexKeyFile))
						if err != nil || string(data) != fetched {
							t.Fatalf("Rex key file during dnf = %q, %v", data, err)
						}
						seen = true
						return linux.Result{ExitCode: exit}, true
					}
					return f.installAnswers(call)
				}
				f.cycle()
				if !seen {
					t.Fatalf("Rex dnf %s did not run: %v", verb, f.commands)
				}
				f.expectAbsent(linux.RexKeyFile)
				// dnf reads the gpgkey option as a URL, so it names the host path.
				var setopt string
				for _, call := range f.dnfCalls {
					if call[len(call)-1] == rex.name {
						setopt = call[3]
					}
				}
				if setopt != "--setopt=rex.gpgkey=file://"+linux.RexKeyFile || strings.Contains(setopt, f.root) {
					t.Fatalf("Rex dnf gpgkey option = %q", setopt)
				}
			})
		}
	}
}

func TestRexUnitsMasked(t *testing.T) {
	// R-XFWM-A5XZ
	rex := clientPackages[2]
	// newRex makes the Rex part due for an upgrade with every unit masked.
	newRex := func(t *testing.T) *packageFixture {
		f := newPackageFixture(t)
		f.put(rex.stamp, "upgrade due\n", 0o644)
		f.answer = f.installAnswers
		return f
	}
	countMask := func(f *packageFixture) int {
		count := 0
		for _, call := range f.commands {
			if strings.HasPrefix(call, "systemctl ") && strings.Contains(call, "rex") {
				if call != rexMask {
					f.t.Fatalf("unexpected Rex systemctl command %q", call)
				}
				count++
			}
		}
		return count
	}
	expectMasked := func(f *packageFixture, path string) {
		f.t.Helper()
		if target, err := os.Readlink(f.path(path)); err != nil || target != "/dev/null" {
			f.t.Fatalf("%s = %q, %v; want a link to /dev/null", path, target, err)
		}
	}
	for i, path := range rexUnitPaths {
		unit := path[strings.LastIndex(path, "/")+1:]
		for _, kind := range []string{"regular file", "vendor link"} {
			t.Run(unit+"/"+kind, func(t *testing.T) {
				f := newRex(t)
				if kind == "regular file" {
					if err := os.Remove(f.path(path)); err != nil {
						t.Fatal(err)
					}
					f.put(path, "[Unit]\n", 0o644)
				} else {
					f.link(path, "/usr/lib/systemd/system/"+unit)
				}
				maskedBeforeFetch := false
				f.body = func(url string) (io.ReadCloser, error) {
					if url == linux.RexKeyURL {
						maskedBeforeFetch = slices.Contains(f.commands, rexMask)
					}
					return io.NopCloser(strings.NewReader("fixture key")), nil
				}
				f.cycle()
				f.expectAbsent(path)
				for j, other := range rexUnitPaths {
					if j != i {
						expectMasked(f, other)
					}
				}
				if got := countMask(f); got != 1 || !maskedBeforeFetch {
					t.Fatalf("systemctl mask ran %d times, before the key fetch %t", got, maskedBeforeFetch)
				}
				expectPackageOrder(t, f.commands, rex.keyQuery(), rex.packageQuery(), rexMask, f.gpg(rex), rex.dnf("upgrade"))
			})
		}
	}

	t.Run("all masked", func(t *testing.T) {
		f := newRex(t)
		f.cycle()
		if got := countMask(f); got != 0 {
			t.Fatalf("systemctl mask ran %d times", got)
		}
		f.expectWork(rex, rex.keyQuery(), rex.packageQuery(), f.gpg(rex), rex.erase(), f.importKey(rex), rex.dnf("upgrade"))
		for _, path := range rexUnitPaths {
			expectMasked(f, path)
		}
	})

	t.Run("directory", func(t *testing.T) {
		f := newRex(t)
		dir := "/etc/systemd/system/rex-login-server.service"
		if err := os.Remove(f.path(dir)); err != nil {
			t.Fatal(err)
		}
		f.put(dir+"/override.conf", "kept\n", 0o644)
		f.cycle()
		f.expectFile(dir+"/override.conf", "kept\n", 0o644)
		for _, path := range rexUnitPaths {
			if path != dir {
				expectMasked(f, path)
			}
		}
		if got := countMask(f); got != 0 {
			t.Fatalf("systemctl mask ran %d times", got)
		}
		f.expectWork(rex, rex.keyQuery(), rex.packageQuery())
		f.expectFetches()
		if got := f.stderr.String(); !strings.HasPrefix(got, "accountsd: "+linux.DiagRex+": ") ||
			!strings.Contains(got, dir) || strings.Count(got, "\n") != 1 {
			t.Fatalf("directory diagnostic = %q", got)
		}
	})

	for _, exit := range []int{0, 1} {
		t.Run(fmt.Sprintf("missing package install exit %d", exit), func(t *testing.T) {
			f := newRex(t)
			for _, path := range rexUnitPaths {
				if err := os.Remove(f.path(path)); err != nil {
					t.Fatal(err)
				}
			}
			f.answer = func(call string) (linux.Result, bool) {
				switch call {
				case rex.packageQuery():
					return linux.Result{ExitCode: 1}, true
				case rex.dnf("install"):
					return linux.Result{ExitCode: exit}, true
				}
				return f.installAnswers(call)
			}
			f.cycle()
			want := 1
			if exit != 0 {
				want = 0
			}
			if got := countMask(f); got != want {
				t.Fatalf("systemctl mask ran %d times, want %d", got, want)
			}
			if want == 1 {
				expectPackageOrder(t, f.commands, rex.dnf("install"), rexMask)
			}
			for _, path := range rexUnitPaths {
				f.expectAbsent(path)
			}
		})
	}
}
