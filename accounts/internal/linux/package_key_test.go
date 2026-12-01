package linux_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
)

func TestPackageKeyAcceptance(t *testing.T) {
	// R-FZ0X-53FY R-3B01-919D R-3DFU-0KQR
	for _, p := range clientPackages {
		t.Run(p.name, func(t *testing.T) {
			valid := p.listing()
			for _, tc := range []struct {
				name, listing, verb string
				imported, valid     bool
			}{
				{"absent key with current package", valid, "", false, true},
				{"imported key with upgrade due", valid, "upgrade", true, true},
				{"first fingerprint is pinned", valid + "fpr:::::::::UNRELATED:\n", "upgrade", true, true},
				{"fingerprint before primary ignored", "fpr:::::::::UNRELATED:\n" + valid, "upgrade", true, true},
				{"wrong primary", strings.Replace(valid, p.fingerprint, "UNRELATED", 1), "upgrade", true, false},
				{"fingerprint missing", "pub:fixture\n", "upgrade", true, false},
				{"primary missing", "fpr:::::::::" + p.fingerprint + ":\n", "upgrade", true, false},
				{"fingerprint before primary only", "fpr:::::::::" + p.fingerprint + ":\npub:fixture\n", "upgrade", true, false},
				{"wrong first fingerprint", "pub:fixture\nfpr:::::::::UNRELATED:\nfpr:::::::::" + p.fingerprint + ":\n", "upgrade", true, false},
				{"wrong field", "pub:fixture\nfpr::::::::::" + p.fingerprint + ":\n", "upgrade", true, false},
				{"two primaries", valid + "pub:second\n", "upgrade", true, false},
				{"below capture bound", valid + strings.Repeat("x", linux.MaxCapture-len(valid)-1), "upgrade", true, true},
				{"at capture bound", valid + strings.Repeat("x", linux.MaxCapture-len(valid)), "upgrade", true, false},
				{"over capture bound", valid + strings.Repeat("x", linux.MaxCapture-len(valid)+1), "upgrade", true, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f := newPackageFixture(t)
					f.put(p.key, "stale download", 0o600)
					if tc.verb != "" {
						f.put(p.stamp, "upgrade due\n", 0o644)
					}
					if tc.imported {
						if err := os.MkdirAll(f.path(linux.GnupgHome), 0o750); err != nil {
							t.Fatal(err)
						}
					}
					f.body = func(string) (io.ReadCloser, error) {
						f.expectMode(linux.GnupgHome, 0o700)
						return io.NopCloser(strings.NewReader("pinned key download")), nil
					}
					f.answer = func(call string) (linux.Result, bool) {
						switch call {
						case p.keyQuery():
							if !tc.imported {
								return linux.Result{ExitCode: 1}, true
							}
						case f.gpg(p):
							f.expectFile(p.key, "pinned key download", 0o600)
							return hostAnswer(tc.listing), true
						case f.importKey(p):
							f.expectAbsent(p.repo)
							f.expectFile(p.key, "pinned key download", 0o600)
						case p.dnf(tc.verb):
							f.expectFile(p.repo, p.repoBody, 0o644)
						}
						return linux.Result{}, false
					}
					f.cycle()
					f.expectFetches(p.url)
					f.expectAbsent(p.key)
					want := []string{p.keyQuery(), p.packageQuery(), f.gpg(p)}
					if tc.valid {
						if tc.imported {
							want = append(want, p.erase())
						}
						want = append(want, f.importKey(p))
						if tc.verb != "" {
							want = append(want, p.dnf(tc.verb))
						}
						f.expectFile(p.repo, p.repoBody, 0o644)
						if f.stderr.Len() != 0 {
							t.Fatalf("accepted key diagnostic = %q", f.stderr.String())
						}
					} else {
						f.expectAbsent(p.repo)
						if got, want := f.stderr.String(), p.diag(p.keyError); got != want {
							t.Fatalf("rejected key diagnostic = %q, want %q", got, want)
						}
					}
					f.expectWork(p, want...)
				})
			}
		})
	}
}

type streamedPackageKey struct {
	reader            *strings.Reader
	t                 *testing.T
	dir               string
	first             *byte
	bytesRead, closes int
	observedWrite     bool
}

func (b *streamedPackageKey) Read(p []byte) (int, error) {
	if len(p) > 0 {
		if b.first == nil {
			b.first = &p[0]
		} else if b.first != &p[0] {
			b.t.Fatal("key download did not reuse one read buffer")
		}
	}
	if b.bytesRead > 0 && b.reader.Len() > 0 && !b.observedWrite {
		entries, err := os.ReadDir(b.dir)
		if err != nil {
			b.t.Fatal(err)
		}
		for _, ent := range entries {
			switch ent.Name() {
			case filepath.Base(linux.ClaudeStamp), filepath.Base(linux.NodeStamp), filepath.Base(linux.ChromeStamp):
				continue
			}
			info, err := ent.Info()
			if err != nil {
				b.t.Fatal(err)
			}
			if info.Mode().IsRegular() && info.Size() > 0 {
				b.observedWrite = true
				break
			}
		}
	}
	n, err := b.reader.Read(p)
	b.bytesRead += n
	return n, err
}

func (b *streamedPackageKey) Close() error {
	b.closes++
	return nil
}

func TestPackageKeyStreamsToDisk(t *testing.T) {
	// R-G08T-IV6N
	for _, p := range clientPackages {
		t.Run(p.name, func(t *testing.T) {
			f := newPackageFixture(t)
			payload := strings.Repeat("x", linux.MaxKeyBytes)
			body := &streamedPackageKey{
				reader: strings.NewReader(payload), t: t, dir: f.path(filepath.Dir(p.key)),
			}
			f.body = func(string) (io.ReadCloser, error) { return body, nil }
			f.answer = func(call string) (linux.Result, bool) {
				switch call {
				case p.keyQuery():
					return linux.Result{ExitCode: 1}, true
				case f.gpg(p):
					f.expectFile(p.key, payload, 0o600)
					return hostAnswer(p.listing()), true
				}
				return linux.Result{}, false
			}
			f.cycle()
			f.expectFetches(p.url)
			if body.bytesRead != len(payload) || body.closes != 1 || !body.observedWrite {
				t.Fatalf("stream read %d bytes, closed %d times, wrote before EOF: %t",
					body.bytesRead, body.closes, body.observedWrite)
			}
			f.expectAbsent(p.key)
		})
	}
}

func TestPackageKeyDownloadFailure(t *testing.T) {
	// R-G08T-IV6N R-3DFU-0KQR
	readError := errors.New("failed\r\nto read key")
	fetchError := errors.New("failed\nto fetch key")
	for _, p := range clientPackages {
		t.Run(p.name, func(t *testing.T) {
			for _, tc := range []struct {
				name     string
				reader   io.Reader
				err      error
				fetchErr error
				read     int
			}{
				{"oversize", strings.NewReader(strings.Repeat("x", linux.MaxKeyBytes+100)), machine.ErrTooLarge, nil, linux.MaxKeyBytes + 1},
				{"read failure", io.MultiReader(strings.NewReader("partial"), failingKeyReader{readError}), readError, nil, len("partial")},
				{"fetch failure", nil, fetchError, fetchError, 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f := newPackageFixture(t)
					f.put(p.key, "stale download", 0o600)
					body := &keyBody{Reader: tc.reader}
					f.body = func(string) (io.ReadCloser, error) {
						if tc.fetchErr != nil {
							return nil, tc.fetchErr
						}
						return body, nil
					}
					f.answer = func(call string) (linux.Result, bool) {
						return linux.Result{ExitCode: 1}, call == p.keyQuery()
					}
					f.cycle()
					f.expectFetches(p.url)
					f.expectWork(p, p.keyQuery(), p.packageQuery())
					f.expectAbsent(p.key)
					f.expectAbsent(p.repo)
					f.expectFile(p.stamp, stampText(f.now), 0o644)
					wantCloses := 1
					if tc.fetchErr != nil {
						wantCloses = 0
					}
					if body.bytesRead != tc.read || body.closes != wantCloses {
						t.Fatalf("read %d bytes, closed %d times, want %d bytes and %d closes",
							body.bytesRead, body.closes, tc.read, wantCloses)
					}
					got := f.stderr.String()
					cause := strings.NewReplacer("\r", " ", "\n", " ").Replace(tc.err.Error())
					if !strings.HasPrefix(got, "accountsd: "+p.diagnostic+": ") || !strings.HasSuffix(got, cause+"\n") ||
						strings.Count(got, "\n") != 1 || strings.ContainsRune(got, '\r') {
						t.Fatalf("diagnostic = %q, want one %s line ending with %q", got, p.diagnostic, cause)
					}
				})
			}
		})
	}
}

func TestPackageKeyCommandsStopOnUnexpectedStatus(t *testing.T) {
	// R-FZ0X-53FY R-3DFU-0KQR
	for _, p := range clientPackages {
		t.Run(p.name, func(t *testing.T) {
			for _, stage := range []string{"package query", "gpg", "rpm erase", "rpmkeys"} {
				t.Run(stage, func(t *testing.T) {
					f := newPackageFixture(t)
					f.put(p.stamp, "upgrade due\n", 0o644)
					f.put(p.repo, "prior repo\n", 0o644)
					f.put(p.key, "stale key\n", 0o600)
					trace := []string{p.keyQuery(), p.packageQuery(), f.gpg(p), p.erase(), f.importKey(p)}
					last := map[string]int{"package query": 1, "gpg": 2, "rpm erase": 3, "rpmkeys": 4}[stage]
					fail := linux.Result{ExitCode: 7, Stdout: []byte(p.listing())}
					f.answer = func(call string) (linux.Result, bool) {
						if call == trace[last] {
							return fail, true
						}
						return f.installAnswers(call)
					}
					f.cycle()
					f.expectWork(p, trace[:last+1]...)
					f.expectAbsent(p.key)
					f.expectFile(p.repo, "prior repo\n", 0o644)
					f.expectFile(p.stamp, "upgrade due\n", 0o644)
					if last > 1 {
						f.expectFetches(p.url)
					} else {
						f.expectFetches()
					}
					label, _, _ := strings.Cut(trace[last], " ")
					if got, want := f.stderr.String(), p.diag(&linux.CommandError{Label: label, Result: fail}); got != want {
						t.Fatalf("diagnostic = %q, want %q", got, want)
					}
				})
			}
		})
	}
}
