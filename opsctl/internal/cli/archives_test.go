package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
)

const (
	cleanupPrefix = "s3://backups.example/host/"
	cleanupStamp  = "2026-09-16T12:34:56Z"
	// cleanupOld is a second more than 30 days before cleanupStamp.
	cleanupOld  = "2026-08-17T12:34:55Z"
	cleanupKept = "2026-08-17T12:34:56Z"
)

func TestBackupAndSnapshotCleanUpWrittenServicesAfterReporting(t *testing.T) {
	// R-7GJD-G27S R-7HR9-TTYH R-7K72-LDFV R-7MMV-CWX9
	for command, below := range map[string]string{"backup": "", "snapshot": "snapshots/"} {
		folder := func(service string) string { return cleanupPrefix + below + service + "/" }
		list := func(service string) string { return "list " + folder(service) }
		remove := func(service string) string { return "delete " + folder(service) + cleanupOld + ".tar.zst" }
		row := func(service string) string {
			object := cleanupStamp + ".tar.zst"
			if command == "snapshot" {
				object = folder(service) + object
			}
			return service + ": ok (" + object + ", 1.5 MiB)\n"
		}
		zetaReason := "upload refused"
		if command == "backup" {
			zetaReason = "upload \"" + folder("zeta") + cleanupStamp + ".tar.zst\": upload refused"
		}
		rows := row("alpha") + row("crm") + row("crm-old")
		denied := errors.New("access denied")
		for _, test := range []struct {
			name       string
			service    string
			failPut    string
			empty      bool
			listErr    map[string]error
			deleteErr  map[string]error
			wantOut    string
			wantErr    string
			wantCode   int
			wantEvents []string
		}{
			{
				name: "a failed row is left alone", failPut: folder("zeta"),
				wantOut: rows + "zeta: failed: " + zetaReason + "\n", wantCode: 1,
				wantEvents: []string{list("alpha"), remove("alpha"), list("crm"), remove("crm"), list("crm-old"), remove("crm-old")},
			},
			{
				name: "every row", wantOut: rows + row("zeta"),
				wantEvents: []string{list("alpha"), remove("alpha"), list("crm"), remove("crm"), list("crm-old"), remove("crm-old"), list("zeta"), remove("zeta")},
			},
			{
				name: "nothing old", empty: true, wantOut: rows + row("zeta"),
				wantEvents: []string{list("alpha"), list("crm"), list("crm-old"), list("zeta")},
			},
			{
				name: "named service", service: "crm", wantOut: row("crm"),
				wantEvents: []string{list("crm"), remove("crm")},
			},
			{
				name:       "failed clean-ups",
				deleteErr:  map[string]error{folder("alpha") + cleanupOld + ".tar.zst": denied},
				listErr:    map[string]error{folder("crm"): errors.New("list refused")},
				wantOut:    rows + row("zeta"),
				wantErr:    "opsctl: alpha: old archives not removed: " + folder("alpha") + cleanupOld + ".tar.zst: access denied\nopsctl: crm: old archives not removed: " + folder("crm") + ": list refused\n",
				wantEvents: []string{list("alpha"), remove("alpha"), list("crm"), list("crm-old"), remove("crm-old"), list("zeta"), remove("zeta")},
			},
			{
				name: "failed clean-up beside a failed row", failPut: folder("zeta"),
				deleteErr:  map[string]error{folder("alpha") + cleanupOld + ".tar.zst": denied},
				wantOut:    rows + "zeta: failed: " + zetaReason + "\n",
				wantErr:    "opsctl: alpha: old archives not removed: " + folder("alpha") + cleanupOld + ".tar.zst: access denied\n",
				wantCode:   1,
				wantEvents: []string{list("alpha"), remove("alpha"), list("crm"), remove("crm"), list("crm-old"), remove("crm-old")},
			},
		} {
			t.Run(command+" "+test.name, func(t *testing.T) {
				root := configuredBackupRoot(t)
				client := newCleanupCloud()
				client.failPut, client.listErr, client.deleteErr = test.failPut, test.listErr, test.deleteErr
				for _, service := range []string{"zeta", "crm-old", "alpha", "crm"} {
					writeBackupServiceFile(t, root, service, service)
				}
				if !test.empty {
					client.seed(cleanupOld, cleanupKept)
				}
				before := slices.Collect(maps.Keys(client.objects))
				args := []string{command}
				if test.service != "" {
					args = append(args, test.service)
				}
				stdout, stderr, code := client.invoke(args, client.deps(root, successfulBackupExecute))
				if code != test.wantCode || stdout != test.wantOut || stderr != test.wantErr {
					t.Fatalf("exit %d stdout %q stderr %q, want exit %d stdout %q stderr %q", code, stdout, stderr, test.wantCode, test.wantOut, test.wantErr)
				}
				if !reflect.DeepEqual(client.events, test.wantEvents) {
					t.Fatalf("clean-up = %q, want %q", client.events, test.wantEvents)
				}
				if client.outAtFirst != test.wantOut {
					t.Fatalf("stdout at the first listing = %q, want every row", client.outAtFirst)
				}
				for _, uri := range before {
					_, kept := client.objects[uri]
					if wantDeleted := slices.Contains(test.wantEvents, "delete "+uri) && test.deleteErr[uri] == nil; kept == wantDeleted {
						t.Errorf("%s kept = %v", uri, kept)
					}
				}
			})
		}
	}
}

func TestBackupAndSnapshotCleanUpNothingAfterASeparateError(t *testing.T) {
	// R-7GJD-G27S
	for _, command := range []string{"backup", "snapshot"} {
		t.Run(command+" interrupted", func(t *testing.T) {
			root := configuredBackupRoot(t)
			writeBackupServiceFile(t, root, "alpha", "alpha")
			writeBackupServiceFile(t, root, "crm", "crm")
			client := newCleanupCloud()
			client.seed(cleanupOld)
			stdout, _, code := client.invoke([]string{command}, client.deps(root, interruptedCompression(2)))
			if code != 1 || !strings.HasPrefix(stdout, "alpha: ok (") || !strings.Contains(stdout, "\ncrm: failed: ") {
				t.Fatalf("exit %d stdout %q", code, stdout)
			}
			if len(client.events) != 0 {
				t.Fatalf("clean-up after an interruption = %q", client.events)
			}
		})
		t.Run(command+" rows not written", func(t *testing.T) {
			root := configuredBackupRoot(t)
			writeBackupServiceFile(t, root, "alpha", "alpha")
			client := newCleanupCloud()
			client.seed(cleanupOld)
			if code := Run([]string{command}, nil, refusingWriter{}, io.Discard, client.deps(root, successfulBackupExecute)); code != 1 {
				t.Fatalf("exit %d", code)
			}
			if len(client.events) != 0 {
				t.Fatalf("clean-up without a written report = %q", client.events)
			}
		})
	}
}

func TestCleanUpFailureIsOneLine(t *testing.T) {
	// R-7HR9-TTYH R-9961-PWIL
	for _, test := range []struct {
		args []string
		line string
	}{
		{[]string{"backup"}, "opsctl: crm: old archives not removed: " + cleanupPrefix + "crm/: refused"},
		{[]string{"snapshot"}, "opsctl: crm: old archives not removed: " + cleanupPrefix + "snapshots/crm/: refused"},
		{[]string{"host", "backup"}, "opsctl: host: old archives not removed: " + cleanupPrefix + "host/: refused"},
	} {
		root := configuredBackupRoot(t)
		writeBackupServiceFile(t, root, "crm", "crm")
		client := newCleanupCloud()
		client.listErr = map[string]error{}
		for _, folder := range []string{"crm/", "snapshots/crm/", "host/"} {
			client.listErr[cleanupPrefix+folder] = errors.New("refused\nrequest 7")
		}
		_, stderr, code := client.invoke(test.args, client.deps(root, successfulBackupExecute))
		if code != 0 || !strings.HasPrefix(stderr, test.line) || strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") {
			t.Errorf("%q = exit %d stderr %q", test.args, code, stderr)
		}
	}
}

func TestHostBackupCleansUpBothArchivesAfterReporting(t *testing.T) {
	// R-9961-PWIL R-97Y5-C4RW
	const folder = cleanupPrefix + "host/"
	const rows = "accounts: ok (" + cleanupStamp + ".accounts.tar.zst, 0.0 MiB)\nhost: ok (" + cleanupStamp + ".tar.zst, 2.0 KiB)\n"
	both := []string{"list " + folder, "delete " + folder + cleanupOld + ".accounts.tar.zst", "delete " + folder + cleanupOld + ".tar.zst"}
	for _, test := range []struct {
		name       string
		failPut    string
		execute    func(context.Context, host.Command) (host.Result, error)
		empty      bool
		listErr    error
		deleteErr  error
		wantOut    string
		wantErr    string
		wantCode   int
		wantEvents []string
	}{
		{name: "both rows", wantOut: rows, wantEvents: both},
		{name: "nothing old", empty: true, wantOut: rows, wantEvents: both[:1]},
		{
			name: "failed deletion", deleteErr: errors.New("access denied"), wantOut: rows, wantEvents: both[:2],
			wantErr: "opsctl: host: old archives not removed: " + folder + cleanupOld + ".accounts.tar.zst: access denied\n",
		},
		{
			name: "failed listing", listErr: errors.New("list refused"), wantOut: rows, wantEvents: both[:1],
			wantErr: "opsctl: host: old archives not removed: " + folder + ": list refused\n",
		},
		{
			name: "accounts row failed", failPut: ".accounts.tar.zst", wantCode: 1,
			wantOut: "accounts: failed: upload \"" + folder + cleanupStamp + ".accounts.tar.zst\": upload refused\nhost: failed: accounts not written\n",
			wantErr: "opsctl: host backup failed\n",
		},
		{
			name: "host row failed", failPut: "Z.tar.zst", wantCode: 1,
			wantOut: "accounts: ok (" + cleanupStamp + ".accounts.tar.zst, 0.0 MiB)\nhost: failed: upload \"" + folder + cleanupStamp + ".tar.zst\": upload refused\n",
			wantErr: "opsctl: host backup failed\n",
		},
		{
			name: "interrupted", execute: interruptedCompression(1), wantCode: 1,
			wantOut: "accounts: failed: compress \"accounts\" archive: context canceled\n",
			wantErr: "opsctl: host backup failed\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := configuredBackupRoot(t)
			client := newCleanupCloud()
			client.failPut = test.failPut
			client.listErr = map[string]error{folder: test.listErr}
			client.deleteErr = map[string]error{folder + cleanupOld + ".accounts.tar.zst": test.deleteErr}
			if !test.empty {
				client.seed(cleanupOld, cleanupKept)
			}
			execute := test.execute
			if execute == nil {
				execute = fixedSizeZstdExecute(2048)
			}
			stdout, stderr, code := client.invoke([]string{"host", "backup"}, client.deps(root, execute))
			if code != test.wantCode || stdout != test.wantOut || stderr != test.wantErr {
				t.Fatalf("exit %d stdout %q stderr %q, want exit %d stdout %q stderr %q", code, stdout, stderr, test.wantCode, test.wantOut, test.wantErr)
			}
			if !reflect.DeepEqual(client.events, test.wantEvents) {
				t.Fatalf("clean-up = %q, want %q", client.events, test.wantEvents)
			}
			if len(client.events) != 0 && client.outAtFirst != rows {
				t.Fatalf("stdout at the listing = %q, want both rows", client.outAtFirst)
			}
		})
	}
	t.Run("rows not written", func(t *testing.T) {
		client := newCleanupCloud()
		client.seed(cleanupOld)
		code := Run([]string{"host", "backup"}, nil, refusingWriter{}, io.Discard, client.deps(configuredBackupRoot(t), fixedSizeZstdExecute(2048)))
		if code != 1 || len(client.events) != 0 {
			t.Fatalf("exit %d, clean-up %q", code, client.events)
		}
	})
}

func TestSuccessfulCleanUpLeavesOnlyThePrescribedDiagnostic(t *testing.T) {
	// R-4PE3-GW8W
	for _, test := range []struct {
		args         []string
		label, below string
	}{
		{[]string{"backup"}, "crm", "crm/"},
		{[]string{"snapshot"}, "crm", "snapshots/crm/"},
		{[]string{"host", "backup"}, "host", "host/"},
	} {
		for _, refused := range []error{nil, errors.New("list refused")} {
			root := configuredBackupRoot(t)
			writeBackupServiceFile(t, root, "crm", "crm")
			client := newCleanupCloud()
			client.listErr = map[string]error{cleanupPrefix + test.below: refused}
			want := ""
			if refused != nil {
				want = "opsctl: " + test.label + ": old archives not removed: " + cleanupPrefix + test.below + ": list refused\n"
			}
			_, stderr, code := client.invoke(test.args, client.deps(root, successfulBackupExecute))
			if code != 0 || stderr != want {
				t.Errorf("%q = exit %d stderr %q, want exit 0 stderr %q", test.args, code, stderr, want)
			}
		}
	}
}

func TestRetireDeletesNoArchive(t *testing.T) {
	// R-7IZ6-7LP6
	root := configuredBackupRoot(t)
	writeBackupServiceFile(t, root, "crm", "crm")
	client := newCleanupCloud()
	client.seed(cleanupOld, "2001-01-01T00:00:00Z")
	before := maps.Clone(client.objects)
	execute := func(ctx context.Context, command host.Command) (host.Result, error) {
		if command.Name == "systemctl" {
			return host.Result{Stdout: []byte("LoadState=loaded\nActiveState=inactive\nUnitFileState=enabled\n")}, nil
		}
		return successfulBackupExecute(ctx, command)
	}
	stdout, stderr, code := client.invoke([]string{"retire"}, client.deps(root, execute))
	if code != 0 || stderr != "" || !strings.Contains(stdout, "\ncrm: ok (") || !strings.Contains(stdout, "\nhost: ok (") {
		t.Fatalf("retire = exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	client.requireUndeleted(t, before)
}

func TestActivateDeletesNoArchive(t *testing.T) {
	// R-7IZ6-7LP6
	for _, cutover := range []bool{false, true} {
		f := newTransitionFixture(t)
		if cutover {
			f.write("opt/crm/etc/manifest.toml", "app='crm'", 0o644)
			f.write("etc/opt/ikigenba/crm/env", "moved", 0o640)
			f.write("var/opt/ikigenba/crm/state/keep", "state", 0o600)
		}
		client := newCleanupCloud()
		for _, folder := range []string{"crm/", "snapshots/crm/", "dummy/", "snapshots/dummy/", "host/"} {
			client.objects["s3://bucket/host/"+folder+"2001-01-01T00:00:00Z.tar.zst"] = nil
		}
		before := maps.Clone(client.objects)
		client.secrets = f.cloud
		f.deps.Cloud.Open = func(context.Context, string) (cloud.Client, error) { return client, nil }
		code, out, err := f.run("activate", transitionSHA)
		if code != 0 || err != "" || strings.Contains(out, "snapshot: ok (1 service)\n") != cutover {
			t.Fatalf("cutover %v: exit %d stdout %q stderr %q", cutover, code, out, err)
		}
		if _, written := client.objects["s3://bucket/host/snapshots/crm/2026-01-02T03:04:05Z.tar.zst"]; written != cutover {
			t.Fatalf("cutover %v: snapshot written = %v", cutover, written)
		}
		client.requireUndeleted(t, before)
	}
}

// cleanupCloud records the listings and deletions of a clean-up in order.
type cleanupCloud struct {
	*hostCLICloud
	secrets    cloud.Client
	failPut    string
	listErr    map[string]error
	deleteErr  map[string]error
	events     []string
	stdout     bytes.Buffer
	outAtFirst string
}

func newCleanupCloud() *cleanupCloud {
	return &cleanupCloud{hostCLICloud: newHostCLICloud()}
}

// seed puts, for each stamp, an archive in every folder the commands write to.
func (client *cleanupCloud) seed(stamps ...string) {
	for _, stamp := range stamps {
		for _, folder := range []string{"alpha/", "crm/", "crm-old/", "zeta/", "unselected/"} {
			client.objects[cleanupPrefix+folder+stamp+".tar.zst"] = nil
			client.objects[cleanupPrefix+"snapshots/"+folder+stamp+".tar.zst"] = nil
		}
		client.objects[cleanupPrefix+"host/"+stamp+".tar.zst"] = nil
		client.objects[cleanupPrefix+"host/"+stamp+".accounts.tar.zst"] = nil
	}
}

func (client *cleanupCloud) deps(root string, execute func(context.Context, host.Command) (host.Result, error)) Deps {
	deps := hostCLIDeps(root, client.hostCLICloud, execute)
	deps.Cloud.Open = func(context.Context, string) (cloud.Client, error) { return client, nil }
	return deps
}

func (client *cleanupCloud) invoke(args []string, deps Deps) (string, string, int) {
	var stderr bytes.Buffer
	code := Run(args, nil, &client.stdout, &stderr, deps)
	return client.stdout.String(), stderr.String(), code
}

func (client *cleanupCloud) requireUndeleted(t *testing.T, before map[string][]byte) {
	t.Helper()
	for _, event := range client.events {
		if strings.HasPrefix(event, "delete ") {
			t.Errorf("unexpected %s", event)
		}
	}
	for uri := range before {
		if _, kept := client.objects[uri]; !kept {
			t.Errorf("%s is gone", path.Base(uri))
		}
	}
}

func (client *cleanupCloud) PutObject(ctx context.Context, uri string, body io.Reader) error {
	if client.failPut != "" && strings.Contains(uri, client.failPut) {
		if _, err := io.Copy(io.Discard, body); err != nil {
			return err
		}
		return errors.New("upload refused")
	}
	return client.hostCLICloud.PutObject(ctx, uri, body)
}

func (client *cleanupCloud) ListChildren(ctx context.Context, prefix string, visit func(cloud.Object) error) error {
	if len(client.events) == 0 {
		client.outAtFirst = client.stdout.String()
	}
	client.events = append(client.events, "list "+prefix)
	if err := client.listErr[prefix]; err != nil {
		return err
	}
	return client.hostCLICloud.ListChildren(ctx, prefix, visit)
}

func (client *cleanupCloud) DeleteObject(ctx context.Context, uri string) error {
	client.events = append(client.events, "delete "+uri)
	if err := client.deleteErr[uri]; err != nil {
		return err
	}
	return client.hostCLICloud.DeleteObject(ctx, uri)
}

func (client *cleanupCloud) ReadSecrets(ctx context.Context, name string) (map[string]string, error) {
	return client.secrets.ReadSecrets(ctx, name)
}

type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

// interruptedCompression cancels the nth archive and lets the earlier ones be.
func interruptedCompression(nth int) func(context.Context, host.Command) (host.Result, error) {
	return func(ctx context.Context, command host.Command) (host.Result, error) {
		if command.Name == "zstd" {
			nth--
			if nth == 0 {
				return host.Result{}, context.Canceled
			}
		}
		return successfulBackupExecute(ctx, command)
	}
}
