package linux_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const systemSkel = "/etc/skel/"

func shellCopy(f *hardeningFixture, filename string) string {
	return "runuser -u " + homeUser + " -- cp -T -- " + f.path(systemSkel+filename) + " " + f.path(homeDir+"/"+filename)
}

func shellChmod(f *hardeningFixture, filename string) string {
	return "runuser -u " + homeUser + " -- chmod 0644 " + f.path(homeDir+"/"+filename)
}

func TestApplyShellFilesFollowHomeTemplateAndGeminiLink(t *testing.T) {
	// R-703S-5LE5 R-WQAQ-8ZDE
	f, state := newHomeFixture(t)
	f.put(systemSkel+".bashrc", "system initialization", 0o644)
	f.template["home/.bashrc"] = "template initialization"
	f.template["home/.bash_profile"] = "template login initialization"
	f.observe = func(c linux.Command) {
		switch f.commands[len(f.commands)-1] {
		case homeUseradd(f, false):
			// The system useradd creates the home using the default skeleton.
			f.put(homeDir+"/.bashrc", "system initialization", 0o644)
		case geminiSymlink(f):
			f.put(systemSkel+".bash_logout", "system logout initialization", 0o644)
		case shellCopy(f, ".bash_logout"):
			assertHomeLink(t, f, geminiLink, homeFile)
			f.expectAbsent(homeDir + "/.bash_logout")
			if c.Stdin != nil {
				t.Fatal("cp received input from Apply")
			}
		}
	}
	f.apply(state)
	var fileCommands []string
	for _, call := range f.commands {
		if strings.HasPrefix(call, "runuser -u "+homeUser+" -- ") &&
			strings.Contains(call, "/.bash") {
			fileCommands = append(fileCommands, call)
		}
	}
	want := []string{
		"runuser -u daffy -- tee " + f.path(homeDir+"/.bash_profile"),
		shellChmod(f, ".bash_profile"),
		shellCopy(f, ".bash_logout"),
		shellChmod(f, ".bash_logout"),
	}
	if !slices.Equal(fileCommands, want) {
		t.Fatalf("shell startup commands = %q, want %q", fileCommands, want)
	}
	f.expectFile(homeDir+"/.bashrc", "system initialization", 0o644)
	f.expectFile(homeDir+"/.bash_profile", "template login initialization", 0o644)
	f.expectFile(homeDir+"/.bash_logout", "system logout initialization", 0o644)
}

func TestApplyFillsExistingShellHomesInOrder(t *testing.T) {
	// R-WQAQ-8ZDE R-WRIM-MR43
	for _, userState := range []string{protocol.UserActive, protocol.UserLocked} {
		t.Run(userState, func(t *testing.T) {
			f, state := newHomeFixture(t)
			state.Users[0].State = userState
			f.put("/etc/passwd", homeCreated, 0o644)
			f.put(homeDir+"/restored", "kept home", 0o600)
			files := []string{".bashrc", ".bash_profile", ".bash_logout"}
			for _, filename := range files {
				f.put(systemSkel+filename, filename+"\n", 0o600)
			}
			var got, want []string
			for _, filename := range files {
				want = append(want, shellCopy(f, filename), shellChmod(f, filename))
			}
			f.observe = func(c linux.Command) {
				if c.Name != "runuser" || c.Args[1] != homeUser {
					return
				}
				call := f.commands[len(f.commands)-1]
				got = append(got, call)
				if c.Args[3] == "cp" {
					f.expectAbsent(strings.TrimPrefix(c.Args[len(c.Args)-1], f.root))
				}
			}
			f.apply(state)
			if !slices.Equal(got, want) {
				t.Fatalf("restored home commands = %q, want %q", got, want)
			}
			for _, filename := range files {
				f.expectFile(homeDir+"/"+filename, filename+"\n", 0o644)
			}
			got = nil
			f.commands = nil
			f.apply(state)
			if len(got) != 0 {
				t.Fatalf("repeated Apply ran %q", got)
			}
			f.expectFile(homeDir+"/restored", "kept home", 0o600)
			f.forbidCalls("useradd ", "runuser -u "+linux.CloneUser+" ")
		})
	}
}

func TestApplySkipsShellFilesWhenUserNoLongerExists(t *testing.T) {
	// R-WQAQ-8ZDE
	f, state := newHomeFixture(t)
	f.put("/etc/passwd", homeCreated, 0o644)
	f.put(homeDir+"/retained", "existing home", 0o600)
	f.put(systemSkel+".bashrc", "regular source", 0o644)
	const membership = "usermod --append --groups shell,acme daffy"
	f.observe = func(_ linux.Command) {
		if f.commands[len(f.commands)-1] == membership {
			f.put("/etc/passwd", homeAccountEntry, 0o644)
		}
	}
	f.apply(state)
	if !slices.Contains(f.commands, membership) {
		t.Fatalf("Apply did not execute %q", membership)
	}
	f.expectFile(homeDir+"/retained", "existing home", 0o600)
	f.expectFile(systemSkel+".bashrc", "regular source", 0o644)
	f.expectAbsent(homeDir + "/.bashrc")
	assertNoHomeCommand(t, f, "cp", "chmod")
}

func TestApplySkipsOccupiedShellTargetsAndNonregularSources(t *testing.T) {
	// R-WQAQ-8ZDE
	t.Run("occupied targets", func(t *testing.T) {
		f, state := newHomeFixture(t)
		f.put("/etc/passwd", homeCreated, 0o644)
		for _, filename := range []string{".bashrc", ".bash_profile", ".bash_logout"} {
			f.put(systemSkel+filename, "from skeleton", 0o644)
		}
		f.put(homeDir+"/.bashrc", "keep file", 0o600)
		f.put(homeDir+"/.bash_profile/keep", "keep directory", 0o600)
		if err := os.Symlink("missing", f.path(homeDir+"/.bash_logout")); err != nil {
			t.Fatal(err)
		}
		f.apply(state)
		assertNoHomeCommand(t, f, "cp", "chmod")
		f.expectFile(homeDir+"/.bashrc", "keep file", 0o600)
		f.expectFile(homeDir+"/.bash_profile/keep", "keep directory", 0o600)
		assertHomeLink(t, f, homeDir+"/.bash_logout", "missing")
		f.expectAbsent(homeDir + "/missing")
	})
	t.Run("nonregular and missing sources", func(t *testing.T) {
		f, state := newHomeFixture(t)
		f.put("/etc/passwd", homeCreated, 0o644)
		f.put(homeDir+"/keep", "keep home", 0o600)
		f.put(systemSkel+".bash_profile/keep", "directory", 0o600)
		f.put(systemSkel+"other", "file reached through source link", 0o600)
		if err := os.Symlink("other", f.path(systemSkel+".bash_logout")); err != nil {
			t.Fatal(err)
		}
		f.apply(state)
		assertNoHomeCommand(t, f, "cp", "chmod")
		for _, filename := range []string{".bashrc", ".bash_profile", ".bash_logout"} {
			f.expectAbsent(homeDir + "/" + filename)
		}
	})
	t.Run("home symlink", func(t *testing.T) {
		f, state := newHomeFixture(t)
		f.put("/etc/passwd", homeCreated, 0o644)
		f.put(systemSkel+".bashrc", "regular source", 0o644)
		f.put("/home/other/keep", "keep home", 0o600)
		if err := os.Symlink("other", f.path(homeDir)); err != nil {
			t.Fatal(err)
		}
		err := f.host.Apply(t.Context(), state)
		if !errors.Is(err, fs.ErrInvalid) || !strings.Contains(err.Error(), homeDir) {
			t.Fatalf("Apply = %v, want the isolation failure for %s", err, homeDir)
		}
		assertNoHomeCommand(t, f, "cp", "chmod")
		f.expectAbsent("/home/other/.bashrc")
	})
}

func TestApplyShellFileCommandFailuresAreNonfatal(t *testing.T) {
	// R-WRIM-MR43 R-KBJX-61Y5
	const diag string = linux.DiagShellFile
	for _, program := range []string{"cp", "chmod"} {
		t.Run(program, func(t *testing.T) {
			f, state := newHomeFixture(t)
			state.Users = append(state.Users, protocol.User{Name: "donald", Account: homeAccount, UID: 20002, State: protocol.UserActive})
			f.put("/etc/passwd", homeCreated+"donald:x:20002:20002::/home/donald:/bin/bash\n", 0o644)
			f.put(homeDir+"/kept", "existing", 0o600)
			f.put("/home/donald/kept", "existing", 0o600)
			f.put(systemSkel+".bashrc", "init", 0o644)
			f.put(systemSkel+".bash_logout", "logout", 0o644)
			f.putPackageStamps(f.env.Now())
			fail := shellCopy(f, ".bashrc")
			cmdErr := &linux.CommandError{Label: "runuser", Result: linux.Result{ExitCode: 1}}
			if program == "chmod" {
				fail = shellChmod(f, ".bashrc")
				cmdErr.Result = linux.Result{}
				cmdErr.Err = errors.New("fixture failure\r\nmore details")
			}
			var stderr bytes.Buffer
			execute := f.env.Execute
			f.env.Stderr = &stderr
			f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
				if strings.Join(append([]string{c.Name}, c.Args...), " ") == fail {
					f.commands = append(f.commands, fail)
					return cmdErr.Result, cmdErr.Err
				}
				return execute(ctx, c)
			}
			f.host = linux.New(f.env)
			f.apply(state)
			want := fmt.Sprintf("accountsd: %s: %s .bashrc: %s\n", diag, homeUser,
				strings.NewReplacer("\r", " ", "\n", " ").Replace(cmdErr.Error()))
			if diag == "" || stderr.String() != want {
				t.Fatalf("stderr = %q, want %q", stderr.String(), want)
			}
			if program == "cp" {
				f.forbidCalls(shellChmod(f, ".bashrc"))
				f.expectAbsent(homeDir + "/.bashrc")
			} else {
				f.expectFile(homeDir+"/.bashrc", "init", 0o600)
			}
			f.expectFile(homeDir+"/.bash_logout", "logout", 0o644)
			f.expectFile("/home/donald/.bashrc", "init", 0o644)
			f.expectFile(linux.KeysDir+"/donald", "", 0o644)
			if !slices.Contains(f.commands, "rpm -q claude-code") {
				t.Fatal("Apply skipped the later package checks")
			}
		})
	}
}

func TestApplyStopsAtShellFileStatFailure(t *testing.T) {
	// R-WRIM-MR43
	for _, path := range []string{"/home", "/etc/skel"} {
		t.Run(path, func(t *testing.T) {
			f, state := newHomeFixture(t)
			f.put("/etc/passwd", homeCreated, 0o644)
			if path != "/home" {
				f.put(homeDir+"/kept", "existing", 0o600)
			}
			f.put(path, "not a directory", 0o600)
			err := f.host.Apply(t.Context(), state)
			if !errors.Is(err, syscall.ENOTDIR) || !strings.Contains(err.Error(), path) {
				t.Fatalf("Apply = %v, want a filesystem failure naming %s", err, path)
			}
			f.expectAbsent(homeKeys)
			assertNoHomeCommand(t, f, "cp", "chmod")
		})
	}
}
