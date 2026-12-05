package linux_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	geminiDir  = homeDir + "/" + linux.GeminiDir
	geminiLink = homeDir + "/" + linux.GeminiLink
)

func geminiMkdir(f *hardeningFixture) string {
	return "runuser -u " + homeUser + " -- mkdir -m 0700 " + f.path(geminiDir)
}

func geminiSymlink(f *hardeningFixture) string {
	return "runuser -u " + homeUser + " -- ln -s -T " + homeFile + " " + f.path(geminiLink)
}

func assertHomeLink(t *testing.T, f *hardeningFixture, link, target string) {
	t.Helper()
	got, err := os.Readlink(f.path(link))
	if err != nil || got != target {
		t.Fatalf("link %s = %q, %v, want %q", link, got, err, target)
	}
}

func assertReportedHomeCommit(t *testing.T, f *hardeningFixture, state protocol.DesiredState) {
	t.Helper()
	report, err := f.host.Inspect(t.Context(), state)
	want := []protocol.Home{{UID: state.Users[0].UID, Commit: fixtureCommit}}
	if err != nil || !slices.Equal(report.Homes, want) {
		t.Fatalf("homes = %v, %v, want %v", report.Homes, err, want)
	}
}

func assertGeminiCommands(t *testing.T, f *hardeningFixture, want ...string) {
	t.Helper()
	var got []string
	for _, call := range f.commands {
		args := strings.Fields(call)
		if slices.Contains(args, f.path(geminiDir)) && slices.Contains(args, "mkdir") && slices.Contains(args, "0700") ||
			slices.Contains(args, f.path(geminiLink)) && slices.Contains(args, "ln") {
			got = append(got, call)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Gemini commands = %q, want %q", got, want)
	}
}

func assertGeminiDirUnchanged(t *testing.T, f *hardeningFixture, before fs.FileInfo) {
	t.Helper()
	after, err := os.Lstat(f.path(geminiDir))
	if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
		t.Fatalf("Apply changed %s: %v, %v", geminiDir, after, err)
	}
	assertNoGeminiDirectoryMetadataCommands(t, f)
}

func assertNoGeminiDirectoryMetadataCommands(t *testing.T, f *hardeningFixture) {
	t.Helper()
	for _, call := range f.commands {
		args := strings.Fields(call)
		if slices.Contains(args, f.path(geminiDir)) && (slices.Contains(args, "chmod") || slices.Contains(args, "chown")) {
			t.Errorf("unexpected command for existing Gemini directory: %q", call)
		}
	}
}

func TestApplyUsesGeminiDirectoryFromHomeTemplate(t *testing.T) {
	// R-77F6-G7UB R-78N2-TZL0
	const keep = "<user> settings"
	for _, tc := range []struct {
		name          string
		homeFile      bool
		homeDirectory bool
		geminiFile    bool
	}{
		{name: "link in template directory", homeFile: true},
		{name: "preserve template instructions", homeFile: true, geminiFile: true},
		{name: "template directory without instructions"},
		{name: "template Gemini file without top-level instructions", geminiFile: true},
		{name: "top-level instructions path is a directory", homeDirectory: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, state := newHomeFixture(t)
			if !tc.homeFile {
				delete(f.template, "home/"+linux.HomeAgentsFile)
			}
			if tc.homeDirectory {
				f.template["home/"+linux.HomeAgentsFile+"/notes"] = "nested notes"
			}
			f.template["home/"+linux.GeminiDir+"/settings"] = keep
			f.template["home/z-notes"] = "last home file"
			if tc.geminiFile {
				f.template["home/"+linux.GeminiLink] = "<account> Gemini instructions"
			}
			link := geminiSymlink(f)
			lastHomeCommand := "runuser -u " + homeUser + " -- chmod 0644 " + f.path(homeDir+"/z-notes")
			f.observe = func(c linux.Command) {
				if c.Name+" "+strings.Join(c.Args, " ") != link {
					return
				}
				if !slices.Contains(f.commands, lastHomeCommand) {
					t.Fatal("Gemini link attempted before the last home template command")
				}
				f.expectAbsent(homeKeys)
			}
			f.apply(state)
			f.expectMode(geminiDir, 0o755)
			assertNoGeminiDirectoryMetadataCommands(t, f)
			f.expectFile(geminiDir+"/settings", homeUser+" settings", 0o644)
			if !slices.Contains(f.commands, "runuser -u "+homeUser+" -- mkdir -m 0755 "+f.path(geminiDir)) {
				t.Fatal("template directory was not made by the walk")
			}
			if tc.homeFile && !tc.geminiFile {
				assertGeminiCommands(t, f, link)
				assertHomeLink(t, f, geminiLink, homeFile)
			} else {
				assertGeminiCommands(t, f)
				if tc.geminiFile {
					f.expectFile(geminiLink, homeAccount+" Gemini instructions", 0o644)
				} else {
					f.expectAbsent(geminiLink)
				}
			}
		})
	}
}

func TestApplyUsesExistingGeminiDirectoryWithoutChangingIt(t *testing.T) {
	// R-77F6-G7UB
	for _, kind := range []string{"absent", "file", "directory", "symlink", "dangling symlink"} {
		t.Run(kind, func(t *testing.T) {
			f, state := newHomeFixture(t)
			var dirBefore, linkBefore fs.FileInfo
			f.observe = func(c linux.Command) {
				if c.Name != "useradd" || c.Args[len(c.Args)-1] != homeUser {
					return
				}
				f.put(geminiDir+"/keep", "keep", 0o600)
				f.setMode(geminiDir, 0o751)
				switch kind {
				case "file":
					f.put(geminiLink, "retained", 0o600)
				case "directory":
					f.put(geminiLink+"/keep", "retained", 0o600)
				case "symlink", "dangling symlink":
					target := "keep"
					if kind == "dangling symlink" {
						target = "missing"
					}
					if err := os.Symlink(target, f.path(geminiLink)); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				dirBefore = f.stat(geminiDir)
				linkBefore, err = os.Lstat(f.path(geminiLink))
				if err != nil && (kind != "absent" || !errors.Is(err, fs.ErrNotExist)) {
					t.Fatal(err)
				}
			}
			f.apply(state)
			assertGeminiDirUnchanged(t, f, dirBefore)
			f.expectFile(geminiDir+"/keep", "keep", 0o600)
			if kind == "absent" {
				assertGeminiCommands(t, f, geminiSymlink(f))
				assertHomeLink(t, f, geminiLink, homeFile)
				return
			}
			assertGeminiCommands(t, f)
			after, err := os.Lstat(f.path(geminiLink))
			if err != nil || !os.SameFile(linkBefore, after) || linkBefore.Mode() != after.Mode() {
				t.Fatalf("Apply changed the occupied Gemini link path: %v, %v", after, err)
			}
			switch kind {
			case "file":
				f.expectFile(geminiLink, "retained", 0o600)
			case "directory":
				f.expectFile(geminiLink+"/keep", "retained", 0o600)
			case "symlink":
				assertHomeLink(t, f, geminiLink, "keep")
			case "dangling symlink":
				assertHomeLink(t, f, geminiLink, "missing")
				f.expectAbsent(geminiDir + "/missing")
			}
		})
	}
}

func TestApplySkipsGeminiPathThatIsNotDirectory(t *testing.T) {
	// R-77F6-G7UB
	for _, kind := range []string{"file", "symlink to directory"} {
		t.Run(kind, func(t *testing.T) {
			f, state := newHomeFixture(t)
			const otherDir = homeDir + "/other"
			f.observe = func(c linux.Command) {
				if c.Name != "useradd" || c.Args[len(c.Args)-1] != homeUser {
					return
				}
				if kind == "file" {
					f.put(geminiDir, "retain", 0o640)
					return
				}
				f.put(otherDir+"/keep", "retain", 0o600)
				if err := os.Symlink("other", f.path(geminiDir)); err != nil {
					t.Fatal(err)
				}
			}
			f.apply(state)
			assertGeminiCommands(t, f)
			assertNoGeminiDirectoryMetadataCommands(t, f)
			if kind == "file" {
				f.expectFile(geminiDir, "retain", 0o640)
			} else {
				assertHomeLink(t, f, geminiDir, "other")
				f.expectAbsent(otherDir + "/" + linux.HomeAgentsFile)
			}
		})
	}
}

func TestApplyStopsOnGeminiFilesystemError(t *testing.T) {
	// R-77F6-G7UB R-79UZ-7RBP
	for _, path := range []string{geminiDir, geminiLink} {
		t.Run(path, func(t *testing.T) {
			f, state := newHomeFixture(t)
			last := "runuser -u " + homeUser + " -- chmod 0644 " + f.path(homeFile)
			blocked := homeDir
			if path == geminiLink {
				blocked = geminiDir
			}
			execute := f.env.Execute
			f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
				result, err := execute(ctx, c)
				if f.commands[len(f.commands)-1] == last {
					if path == geminiLink {
						f.put(geminiDir+"/keep", "retain", 0o600)
					}
					f.setMode(blocked, 0)
					t.Cleanup(func() { f.setMode(blocked, 0o700) })
				}
				return result, err
			}
			f.host = linux.New(f.env)
			err := f.host.Apply(t.Context(), state)
			if !errors.Is(err, syscall.EACCES) || !strings.HasPrefix(err.Error(), path+": ") {
				t.Fatalf("Apply = %v, want a filesystem failure naming %s", err, path)
			}
			if !slices.Contains(f.commands, last) || f.commands[len(f.commands)-1] != last {
				t.Fatalf("Apply did not stop after %s: %v", last, f.commands)
			}
			f.expectAbsent(homeKeys)
			assertNoGeminiDirectoryMetadataCommands(t, f)
			assertReportedHomeCommit(t, f, state)
		})
	}
}

func TestApplyDoesNotRetryGeminiAfterCommandFailure(t *testing.T) {
	// R-77F6-G7UB R-78N2-TZL0 R-79UZ-7RBP
	for _, label := range []string{"mkdir", "ln"} {
		t.Run(label, func(t *testing.T) {
			f, state := newHomeFixture(t)
			calls := []string{geminiMkdir(f)}
			if label == "ln" {
				calls = append(calls, geminiSymlink(f))
			}
			failed := calls[len(calls)-1]
			f.answer = func(call string) (linux.Result, bool) {
				return linux.Result{ExitCode: 7}, call == failed
			}
			f.applyFails(state, failed, "runuser")
			assertReportedHomeCommit(t, f, state)
			assertGeminiCommands(t, f, calls...)
			f.expectAbsent(homeKeys)
			f.expectAbsent(geminiLink)
			if label == "mkdir" {
				f.expectAbsent(geminiDir)
			} else {
				f.expectMode(geminiDir, 0o700)
			}

			f.put("/etc/passwd", homeCreated, 0o644)
			f.commands = nil
			f.answer = nil
			f.apply(state)
			assertGeminiCommands(t, f)
			f.expectAbsent(geminiLink)
		})
	}
}
