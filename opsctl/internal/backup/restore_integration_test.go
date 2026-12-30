package backup_test

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/backup"
	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
	"github.com/ikigenba/ikigenba/opsctl/internal/release"
)

// R-FTMA-1XJY
var _ func(context.Context, host.Env, cloud.Env, config.Store, string, *time.Time, string, *release.Release, backup.NginxRegenerator) (backup.RestoreReport, error) = backup.Restore

func TestRestoreAtControlsArchiveAndDatabaseTogether(t *testing.T) {
	// R-FTMA-1XJY R-FD65-SYZ1
	const (
		older  = "2026-09-16T10:00:00Z"
		cutoff = "2026-09-16T10:30:00Z"
		newer  = "2026-09-16T11:00:00Z"
	)
	for _, test := range []struct {
		name        string
		at          *time.Time
		wantArchive string
		wantValue   string
		wantDB      string
	}{
		{name: "instant", at: restoreIntegrationTime(t, cutoff), wantArchive: older, wantValue: "older files", wantDB: "/var/opt/ikigenba/notes/state/app.db, at " + cutoff},
		{name: "newest", wantArchive: newer, wantValue: "newer files", wantDB: "/var/opt/ikigenba/notes/state/app.db, newest 2026-09-16T12:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			restoreInstalled(t, root, true)
			if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
				t.Fatal(err)
			}
			store := restoreConfiguredStore(t, root)
			olderBody := restoreIntegrationDatabaseArchive(t, "older files")
			newerBody := restoreIntegrationDatabaseArchive(t, "newer files")
			olderURI := "s3://bucket/host/notes/" + older + ".tar.zst"
			newerURI := "s3://bucket/host/notes/" + newer + ".tar.zst"
			client := &restoreCloud{
				objects: []cloud.Object{{URI: olderURI}, {URI: newerURI}},
				bodies:  map[string][]byte{olderURI: olderBody, newerURI: newerBody},
			}
			executor := &restoreIntegrationExecutor{t: t, root: root, ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T10:00:00Z"},{"level":0,"min_txid":"0000000000000002","max_txid":"0000000000000002","size":412,"timestamp":"2026-09-16T12:00:00Z"}]`}
			report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: client.open}, store, "notes", test.at, "", &release.Release{SHA: strings.Repeat("a", 40), Label: "ignored"}, func(context.Context) error {
				executor.events = append(executor.events, "nginx")
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			selectedBody := newerBody
			if test.wantArchive == older {
				selectedBody = olderBody
			}
			wantReport := []backup.RestoreStep{
				{Name: "source", Detail: fmt.Sprintf("notes/%s.tar.zst, %.1f MiB", test.wantArchive, float64(len(selectedBody))/1048576)},
				{Name: "secrets", Detail: "0 keys"},
				{Name: "stop", Detail: "litestream.service; ikigenba-notes.socket, ikigenba-notes.service already inactive"},
				{Name: "files", Detail: "/etc/opt/ikigenba/notes/env, /var/opt/ikigenba/notes/state, 1 files"},
				{Name: "db", Detail: test.wantDB},
				{Name: "litestream", Detail: "state/app.db"},
				{Name: "start", Detail: "litestream.service; ikigenba-notes.socket, ikigenba-notes.service left inactive"},
			}
			if !reflect.DeepEqual(report.Steps, wantReport) {
				t.Fatalf("report = %+v, want %+v", report.Steps, wantReport)
			}
			if got := string(readHostRestoreFile(t, root, "var/opt/ikigenba/notes/state/value")); got != test.wantValue {
				t.Fatalf("restored archive value = %q, want %q", got, test.wantValue)
			}
			database := filepath.Join(root, "var/opt/ikigenba/notes/state/app.db")
			restoreCommand := "litestream restore -o " + database + " s3://bucket/host/notes/?region=us-east-2"
			if test.at != nil {
				restoreCommand = "litestream restore -config <file> -timestamp " + cutoff + " -o " + database + " " + database
			}
			if !containsString(executor.events, restoreCommand) {
				t.Fatalf("events = %v, want %q", executor.events, restoreCommand)
			}
		})
	}
}

func TestRestoreValidArchiveIgnoresArchivedDatabaseAndOtherServices(t *testing.T) {
	// R-0RN4-UC7N R-D97F-184Q R-FO59-8WNA R-GGSD-BKN5
	root := t.TempDir()
	restoreInstalled(t, root, false)
	if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
		t.Fatal(err)
	}
	store := restoreConfiguredStore(t, root)
	writeFile(t, root, "opt/notes/etc/manifest.toml", "app = \"notes\"\n", 0o600)
	writeFile(t, root, "opt/notes/bin/app", "keep binary", 0o700)
	writeFile(t, root, "opt/notes/share/asset", "keep asset", 0o600)
	writeFile(t, root, "opt/other/etc/manifest.toml", "app = \"other\"\n", 0o600)
	writeFile(t, root, "var/opt/ikigenba/other/state/private", "unrelated secret", 0o600)
	body := hostRestoreArchive(t,
		restoreMember{name: "etc", typeflag: tar.TypeDir, mode: 0o750},
		restoreMember{name: "etc/env", data: []byte("TOKEN=restored\n"), mode: 0o640},
		restoreMember{name: "etc/manifest.toml", data: []byte("app = \"other\"\n[database]\nengine = \"sqlite\"\npath = \"state/archived.db\"\n")},
		restoreMember{name: "state", typeflag: tar.TypeDir, mode: 0o710},
		restoreMember{name: "state/value", data: []byte("restored"), mode: 0o620},
		restoreMember{name: "state/current", typeflag: tar.TypeSymlink, linkname: "value"},
	)
	client := restoreClientFor(t, body)
	executor := &restoreIntegrationExecutor{t: t, root: root, installed: true}
	report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: client.open}, store, "notes", nil, "", nil, func(context.Context) error {
		executor.events = append(executor.events, "nginx")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantReport := []backup.RestoreStep{
		{Name: "source", Detail: fmt.Sprintf("notes/2026-09-16T00:00:00Z.tar.zst, %.1f MiB", float64(len(body))/1048576)},
		{Name: "secrets", Detail: "0 keys"},
		{Name: "stop", Detail: "ikigenba-notes.socket, ikigenba-notes.service already inactive"},
		{Name: "files", Detail: "/etc/opt/ikigenba/notes/env, /var/opt/ikigenba/notes/state, 2 files"},
		{Name: "start", Detail: "ikigenba-notes.socket, ikigenba-notes.service left inactive"},
	}
	if !reflect.DeepEqual(report.Steps, wantReport) {
		t.Fatalf("report = %+v, want %+v", report.Steps, wantReport)
	}
	wantEvents := []string{
		"zstd --quiet --decompress --stdout",
		"systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
		"systemctl stop ikigenba-notes.socket", "systemctl stop ikigenba-notes.service",
		"id --user ikigenba", "id --group --name ikigenba", "getent passwd ikigenba",
		"nginx",
	}
	if !reflect.DeepEqual(executor.events, wantEvents) {
		t.Fatalf("events = %v, want %v", executor.events, wantEvents)
	}
	for name, want := range map[string]string{
		"opt/notes/etc/manifest.toml": "app = \"notes\"\n", "var/opt/ikigenba/notes/state/value": "restored",
		"opt/notes/bin/app": "keep binary", "opt/notes/share/asset": "keep asset",
		"opt/other/etc/manifest.toml": "app = \"other\"\n", "var/opt/ikigenba/other/state/private": "unrelated secret",
	} {
		if got := string(readHostRestoreFile(t, root, name)); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	if info, err := os.Stat(filepath.Join(root, "opt/notes/etc")); err != nil || info.Mode().Perm() != 0o750 {
		t.Fatalf("etc directory = %v, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(root, "var/opt/ikigenba/notes/state/value")); err != nil || info.Mode().Perm() != 0o620 {
		t.Fatalf("state value = %v, %v", info, err)
	}
	if target, err := os.Readlink(filepath.Join(root, "var/opt/ikigenba/notes/state/current")); err != nil || target != "value" {
		t.Fatalf("state symlink = %q, %v", target, err)
	}
	if client.puts != 0 {
		t.Fatalf("restore wrote %d cloud objects", client.puts)
	}
}

func TestRestoreDatabaseRetryUsesDurableActivationIntent(t *testing.T) {
	// R-D4R8-7TVQ R-G4LD-HV87 R-G7FZ-2AO2 R-FD65-SYZ1
	root := t.TempDir()
	restoreInstalled(t, root, true)
	if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
		t.Fatal(err)
	}
	store := restoreConfiguredStore(t, root)
	body := restoreIntegrationDatabaseArchive(t, "published before database failure")
	client := restoreClientFor(t, body)
	executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true, ltx: `[]`}
	report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: client.open}, store, "notes", nil, "", nil, func(context.Context) error {
		executor.events = append(executor.events, "unexpected nginx")
		return nil
	})
	var failure *backup.RestoreError
	if err == nil || !errors.As(err, &failure) || failure.Stage != "litestream restore" || !reflect.DeepEqual(failure.Stopped, []string{"ikigenba-notes.socket", "ikigenba-notes.service", "litestream.service"}) {
		t.Fatalf("first Restore() error = %#v", err)
	}
	if len(report.Steps) != 5 || report.Steps[4].Name != "db" || report.Steps[4].Detail != "" || report.Steps[4].Err == nil || containsEventFragment(executor.events, "systemctl start") || containsString(executor.events, "unexpected nginx") {
		t.Fatalf("first report/events = %+v / %v", report.Steps, executor.events)
	}
	if got := string(readHostRestoreFile(t, root, "var/opt/ikigenba/notes/state/value")); got != "published before database failure" {
		t.Fatalf("failed restore rolled files back: %q", got)
	}
	assertRestoreMarker(t, root)

	if changed, regenerateErr := backup.Regenerate(context.Background(), host.Env{Root: root}, store); regenerateErr != nil || !changed {
		t.Fatalf("seed Regenerate() = %v, %v", changed, regenerateErr)
	}
	executor.events = nil
	executor.ltx = `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`
	report, err = backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: client.open}, store, "notes", nil, "", nil, func(context.Context) error {
		executor.events = append(executor.events, "nginx")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"source", "secrets", "stop", "files", "db", "litestream", "start"}
	for index, name := range wantNames {
		if report.Steps[index].Name != name || report.Steps[index].Err != nil {
			t.Fatalf("retry report = %+v", report.Steps)
		}
	}
	if report.Steps[2].Detail != "litestream.service; ikigenba-notes.socket, ikigenba-notes.service already inactive" || report.Steps[5].Detail != "unchanged" || report.Steps[6].Detail != "litestream.service, ikigenba-notes.socket, ikigenba-notes.service" {
		t.Fatalf("retry report details = %+v", report.Steps)
	}
	wantTail := []string{"nginx", "systemctl start litestream.service", "systemctl start ikigenba-notes.socket", "systemctl start ikigenba-notes.service"}
	if len(executor.events) < len(wantTail) || !reflect.DeepEqual(executor.events[len(executor.events)-len(wantTail):], wantTail) {
		t.Fatalf("retry events = %v, want tail %v", executor.events, wantTail)
	}
	if !executor.active {
		t.Fatal("retry did not restart app")
	}
	if _, statErr := os.Stat(filepath.Join(root, "run/opsctl/restore/notes.active")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("successful retry retained marker: %v", statErr)
	}
}

func TestRestoreNoDatabaseRetryUsesMarkerWithoutLitestream(t *testing.T) {
	// R-D4R8-7TVQ R-FO59-8WNA
	root := t.TempDir()
	restoreInstalled(t, root, false)
	if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
		t.Fatal(err)
	}
	store := restoreConfiguredStore(t, root)
	body := hostRestoreArchive(t, restoreMember{name: "state/value", data: []byte("restored")})
	client := restoreClientFor(t, body)
	executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true}
	cause := errors.New("nginx failed")
	report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: client.open}, store, "notes", nil, "", nil, func(context.Context) error { return cause })
	var failure *backup.RestoreError
	if !errors.Is(err, cause) || !errors.As(err, &failure) || failure.Stage != "nginx regeneration" || !reflect.DeepEqual(failure.Stopped, []string{"ikigenba-notes.socket", "ikigenba-notes.service"}) || len(report.Steps) != 4 {
		t.Fatalf("first Restore() = %+v, %#v", report.Steps, err)
	}
	assertRestoreMarker(t, root)
	executor.events = nil
	report, err = backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: client.open}, store, "notes", nil, "", nil, func(context.Context) error {
		executor.events = append(executor.events, "nginx")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []backup.RestoreStep{
		{Name: "source", Detail: fmt.Sprintf("notes/2026-09-16T00:00:00Z.tar.zst, %.1f MiB", float64(len(body))/1048576)},
		{Name: "secrets", Detail: "0 keys"},
		{Name: "stop", Detail: "ikigenba-notes.socket, ikigenba-notes.service already inactive"},
		{Name: "files", Detail: "/etc/opt/ikigenba/notes/env, /var/opt/ikigenba/notes/state, 1 files"},
		{Name: "start", Detail: "ikigenba-notes.socket, ikigenba-notes.service"},
	}
	if !reflect.DeepEqual(report.Steps, want) || !reflect.DeepEqual(executor.events, []string{
		"zstd --quiet --decompress --stdout",
		"systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
		"systemctl stop ikigenba-notes.socket", "systemctl stop ikigenba-notes.service",
		"id --user ikigenba", "id --group --name ikigenba", "getent passwd ikigenba",
		"nginx",
		"systemctl start ikigenba-notes.socket", "systemctl start ikigenba-notes.service",
	}) {
		t.Fatalf("retry = %+v, events %v", report.Steps, executor.events)
	}
	if _, statErr := os.Stat(filepath.Join(root, "run/opsctl/restore/notes.active")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("successful retry retained marker: %v", statErr)
	}
}

func TestRestoreWithoutDatabaseHonorsEveryUnitState(t *testing.T) {
	// R-RHQU-PDKL R-FO59-8WNA
	for _, test := range []struct {
		name         string
		service      string
		installed    bool
		active       bool
		loadState    string
		wantStop     string
		wantStart    string
		wantCommands []string
	}{
		{
			name: "active app", service: "notes", installed: true, active: true,
			wantStop: "ikigenba-notes.socket, ikigenba-notes.service", wantStart: "ikigenba-notes.socket, ikigenba-notes.service",
			wantCommands: []string{"zstd --quiet --decompress --stdout", "systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket", "systemctl stop ikigenba-notes.socket", "systemctl stop ikigenba-notes.service", "id --user ikigenba", "id --group --name ikigenba", "getent passwd ikigenba",
				"nginx", "systemctl start ikigenba-notes.socket", "systemctl start ikigenba-notes.service"},
		},
		{
			name: "absent app", service: "notes", wantStop: "ikigenba-notes.socket, ikigenba-notes.service already inactive", wantStart: "ikigenba-notes.socket, ikigenba-notes.service left inactive",
			wantCommands: []string{"zstd --quiet --decompress --stdout", "systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
				"systemctl stop ikigenba-notes.socket", "systemctl stop ikigenba-notes.service", "id --user ikigenba", "id --group --name ikigenba", "getent passwd ikigenba",
				"nginx"},
		},
		{
			name: "masked active socket", service: "notes", loadState: "masked", active: true,
			wantStop: "ikigenba-notes.socket, ikigenba-notes.service", wantStart: "ikigenba-notes.socket, ikigenba-notes.service",
			wantCommands: []string{"zstd --quiet --decompress --stdout", "systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
				"systemctl stop ikigenba-notes.socket", "systemctl stop ikigenba-notes.service", "id --user ikigenba", "id --group --name ikigenba", "getent passwd ikigenba",
				"nginx"},
		}} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			restoreInstalled(t, root, false)
			if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba", test.service), 0o750); err != nil {
				t.Fatal(err)
			}
			store := restoreConfiguredStore(t, root)
			body := hostRestoreArchive(t, restoreMember{name: "state/value", data: []byte("restored")})
			executor := &restoreIntegrationExecutor{t: t, root: root, installed: test.installed, active: test.active, socketLoadState: test.loadState}
			report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientForService(t, body, test.service).open}, store, test.service, nil, "", nil, func(context.Context) error {
				executor.events = append(executor.events, "nginx")
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for i, command := range test.wantCommands {
				test.wantCommands[i] = strings.ReplaceAll(command, "<root>", root)
			}
			if test.active && !containsString(test.wantCommands, "systemctl start ikigenba-notes.socket") {
				test.wantCommands = append(test.wantCommands, "systemctl start ikigenba-notes.socket", "systemctl start ikigenba-notes.service")
			}
			if len(report.Steps) != 5 || report.Steps[2] != (backup.RestoreStep{Name: "stop", Detail: test.wantStop}) || report.Steps[4] != (backup.RestoreStep{Name: "start", Detail: test.wantStart}) || !reflect.DeepEqual(executor.events, test.wantCommands) {
				t.Fatalf("Restore() = %+v, events %v", report.Steps, executor.events)
			}
			if containsEventFragment(executor.events, "litestream") {
				t.Fatalf("database-free restore used Litestream: %v", executor.events)
			}
			if _, statErr := os.Stat(filepath.Join(root, "run/opsctl/restore", test.service+".active")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("successful restore retained marker: %v", statErr)
			}
		})
	}
}

func TestRestoreStartFailuresRetainOnlyUnitsStillStopped(t *testing.T) {
	// R-G4LD-HV87 R-G7FZ-2AO2 R-FD65-SYZ1
	for _, test := range []struct {
		name        string
		failCommand string
		wantStopped []string
		forbid      string
	}{
		{name: "litestream start", failCommand: "systemctl start litestream.service", wantStopped: []string{"ikigenba-notes.socket", "ikigenba-notes.service", "litestream.service"}, forbid: "systemctl start ikigenba-notes.socket"},
		{name: "app start after litestream", failCommand: "systemctl start ikigenba-notes.socket", wantStopped: []string{"ikigenba-notes.socket", "ikigenba-notes.service"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			restoreInstalled(t, root, true)
			if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
				t.Fatal(err)
			}
			store := restoreConfiguredStore(t, root)
			body := restoreIntegrationDatabaseArchive(t, "restored before restart failure")
			executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true, ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`, failCommand: test.failCommand}
			report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientFor(t, body).open}, store, "notes", nil, "", nil, func(context.Context) error {
				executor.events = append(executor.events, "nginx")
				return nil
			})
			var failure *backup.RestoreError
			var commandErr *host.CommandError
			if err == nil || !errors.As(err, &failure) || !errors.As(err, &commandErr) || failure.Stage != "start" || !reflect.DeepEqual(failure.Stopped, test.wantStopped) {
				t.Fatalf("Restore() error = %#v", err)
			}
			last := report.Steps[len(report.Steps)-1]
			if len(report.Steps) != 7 || last.Name != "start" || last.Detail != "" || last.Err == nil {
				t.Fatalf("report = %+v", report.Steps)
			}
			if test.forbid != "" && containsString(executor.events, test.forbid) {
				t.Fatalf("later action %q ran: %v", test.forbid, executor.events)
			}
			if got := string(readHostRestoreFile(t, root, "var/opt/ikigenba/notes/state/value")); got != "restored before restart failure" {
				t.Fatalf("restart failure rolled back files: %q", got)
			}
			assertRestoreMarker(t, root)
		})
	}
}

func TestRestoreCloudAndCancellationFailuresStopTheirStages(t *testing.T) {
	// R-G7FZ-2AO2 R-FD65-SYZ1
	t.Run("cloud open is failed source", func(t *testing.T) {
		root := t.TempDir()
		restoreInstalled(t, root, false)
		if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
			t.Fatal(err)
		}
		cause := errors.New("cloud credentials unavailable")
		used := false
		report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: func(context.Context, host.Command) (host.Result, error) {
			used = true
			return host.Result{}, nil
		}}, cloud.Env{Open: func(context.Context, string) (cloud.Client, error) { return nil, cause }}, restoreConfiguredStore(t, root), "notes", nil, "", nil, func(context.Context) error {
			used = true
			return nil
		})
		if !errors.Is(err, cause) || len(report.Steps) != 1 || report.Steps[0].Name != "source" || report.Steps[0].Detail != "" || report.Steps[0].Err == nil || used {
			t.Fatalf("Restore() = %+v, %#v; later boundary used %v", report.Steps, err, used)
		}
	})

	t.Run("cloud list is failed source", func(t *testing.T) {
		root := t.TempDir()
		restoreInstalled(t, root, false)
		if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
			t.Fatal(err)
		}
		cause := errors.New("list unavailable")
		client := &restoreCloud{listErr: cause}
		used := false
		report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: func(context.Context, host.Command) (host.Result, error) {
			used = true
			return host.Result{}, nil
		}}, cloud.Env{Open: client.open}, restoreConfiguredStore(t, root), "notes", nil, "", nil, func(context.Context) error {
			used = true
			return nil
		})
		if !errors.Is(err, cause) || len(report.Steps) != 1 || report.Steps[0].Name != "source" || report.Steps[0].Detail != "" || report.Steps[0].Err == nil || used {
			t.Fatalf("Restore() = %+v, %#v; later boundary used %v", report.Steps, err, used)
		}
	})

	t.Run("cancellation during database retains completed effects", func(t *testing.T) {
		root := t.TempDir()
		restoreInstalled(t, root, true)
		if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
			t.Fatal(err)
		}
		store := restoreConfiguredStore(t, root)
		body := restoreIntegrationDatabaseArchive(t, "published before cancellation")
		executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true, ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`}
		ctx, cancel := context.WithCancel(context.Background())
		execute := func(commandContext context.Context, command host.Command) (host.Result, error) {
			if command.Name == "litestream" && command.Args[0] == "restore" {
				text := strings.Join(append([]string{command.Name}, command.Args...), " ")
				executor.events = append(executor.events, text)
				cancel()
				return host.Result{}, commandContext.Err()
			}
			return executor.execute(commandContext, command)
		}
		report, err := backup.Restore(ctx, host.Env{Root: root, Execute: execute}, cloud.Env{Open: restoreClientFor(t, body).open}, store, "notes", nil, "", nil, func(context.Context) error {
			executor.events = append(executor.events, "unexpected nginx")
			return nil
		})
		var failure *backup.RestoreError
		if !errors.Is(err, context.Canceled) || !errors.As(err, &failure) || failure.Stage != "litestream restore" || !reflect.DeepEqual(failure.Stopped, []string{"ikigenba-notes.socket", "ikigenba-notes.service", "litestream.service"}) {
			t.Fatalf("Restore() error = %#v", err)
		}
		if len(report.Steps) != 5 || report.Steps[4].Name != "db" || report.Steps[4].Detail != "" || report.Steps[4].Err == nil || containsEventFragment(executor.events, "systemctl start") || containsString(executor.events, "unexpected nginx") {
			t.Fatalf("report/events = %+v / %v", report.Steps, executor.events)
		}
		if got := string(readHostRestoreFile(t, root, "var/opt/ikigenba/notes/state/value")); got != "published before cancellation" {
			t.Fatalf("cancellation rolled back files: %q", got)
		}
		assertRestoreMarker(t, root)
	})
}

func TestRestoreActivationMarkerFailuresPreserveIntentWithoutReportRows(t *testing.T) {
	// R-D4R8-7TVQ R-G7FZ-2AO2 R-FD65-SYZ1
	body := hostRestoreArchive(t, restoreMember{name: "state/value", data: []byte("restored")})

	t.Run("lookup", func(t *testing.T) {
		root := t.TempDir()
		restoreInstalled(t, root, true)
		if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(root, "run/opsctl/restore/notes.active")
		if err := os.MkdirAll(marker, 0o700); err != nil {
			t.Fatal(err)
		}
		executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, ltx: `[]`}
		report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientFor(t, body).open}, restoreConfiguredStore(t, root), "notes", nil, "", nil, func(context.Context) error {
			executor.events = append(executor.events, "unexpected nginx")
			return nil
		})
		assertActivationMarkerFailure(t, report, err, nil)
		if len(report.Steps) != 2 {
			t.Fatalf("report = %+v", report.Steps)
		}
		if !reflect.DeepEqual(executor.events, []string{
			"litestream ltx -level all -json s3://bucket/host/notes/?region=us-east-2",
			"zstd --quiet --decompress --stdout",
			"systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
		}) {
			t.Fatalf("events = %v", executor.events)
		}
		if info, statErr := os.Stat(marker); statErr != nil || !info.IsDir() {
			t.Fatalf("failed lookup changed marker = %v, %v", info, statErr)
		}
	})

	t.Run("publication", func(t *testing.T) {
		root := t.TempDir()
		restoreInstalled(t, root, true)
		if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(root, "run/opsctl/restore/notes.active")
		if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, nil, 0o400); err != nil {
			t.Fatal(err)
		}
		executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true, ltx: `[]`}
		report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientFor(t, body).open}, restoreConfiguredStore(t, root), "notes", nil, "", nil, func(context.Context) error {
			executor.events = append(executor.events, "unexpected nginx")
			return nil
		})
		assertActivationMarkerFailure(t, report, err, nil)
		if len(report.Steps) != 2 {
			t.Fatalf("report = %+v", report.Steps)
		}
		if !executor.active {
			t.Fatal("publication failure stopped the active app")
		}
		if !reflect.DeepEqual(executor.events, []string{
			"litestream ltx -level all -json s3://bucket/host/notes/?region=us-east-2",
			"zstd --quiet --decompress --stdout",
			"systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
		}) {
			t.Fatalf("events = %v", executor.events)
		}
		if info, statErr := os.Stat(marker); statErr != nil || info.Mode().Perm() != 0o400 {
			t.Fatalf("failed publication changed marker = %v, %v", info, statErr)
		}
	})

	t.Run("removal", func(t *testing.T) {
		root := t.TempDir()
		restoreInstalled(t, root, true)
		if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
			t.Fatal(err)
		}
		store := restoreConfiguredStore(t, root)
		databaseBody := restoreIntegrationDatabaseArchive(t, "restored before marker removal")
		executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true, ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`}
		markerDirectory := filepath.Join(root, "run/opsctl/restore")
		rootFS, openErr := os.OpenRoot(root)
		if openErr != nil {
			t.Fatal(openErr)
		}
		execute := func(ctx context.Context, command host.Command) (host.Result, error) {
			result, err := executor.execute(ctx, command)
			if err == nil && command.Name == "systemctl" && reflect.DeepEqual(command.Args, []string{"start", "ikigenba-notes.service"}) {
				if chmodErr := rootFS.Chmod("run/opsctl/restore", 0o500); chmodErr != nil {
					t.Fatal(chmodErr)
				}
			}
			return result, err
		}
		t.Cleanup(func() {
			_ = rootFS.Chmod("run/opsctl/restore", 0o700)
			_ = rootFS.Close()
		})
		report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: execute}, cloud.Env{Open: restoreClientFor(t, databaseBody).open}, store, "notes", nil, "", nil, func(context.Context) error {
			executor.events = append(executor.events, "nginx")
			return nil
		})
		assertActivationMarkerFailure(t, report, err, nil)
		if len(report.Steps) != 7 || report.Steps[6] != (backup.RestoreStep{Name: "start", Detail: "litestream.service, ikigenba-notes.socket, ikigenba-notes.service"}) {
			t.Fatalf("report = %+v", report.Steps)
		}
		if !executor.active || !reflect.DeepEqual(executor.events[len(executor.events)-4:], []string{
			"nginx", "systemctl start litestream.service", "systemctl start ikigenba-notes.socket", "systemctl start ikigenba-notes.service",
		}) {
			t.Fatalf("active = %v, events = %v", executor.active, executor.events)
		}
		if info, statErr := os.Stat(filepath.Join(markerDirectory, "notes.active")); statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			t.Fatalf("failed removal lost activation intent: %v, %v", info, statErr)
		}
	})
}

func TestRestoreDatabaseLeavesInitiallyInactiveAppInactive(t *testing.T) {
	// R-G4LD-HV87
	root := t.TempDir()
	restoreInstalled(t, root, true)
	if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
		t.Fatal(err)
	}
	body := restoreIntegrationDatabaseArchive(t, "restored while inactive")
	executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`}
	report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientFor(t, body).open}, restoreConfiguredStore(t, root), "notes", nil, "", nil, func(context.Context) error {
		executor.events = append(executor.events, "nginx")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Steps) != 7 || report.Steps[6] != (backup.RestoreStep{Name: "start", Detail: "litestream.service; ikigenba-notes.socket, ikigenba-notes.service left inactive"}) {
		t.Fatalf("report = %+v", report.Steps)
	}
	wantEvents := []string{
		"litestream ltx -level all -json s3://bucket/host/notes/?region=us-east-2",
		"zstd --quiet --decompress --stdout",
		"systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
		"systemctl stop ikigenba-notes.socket", "systemctl stop ikigenba-notes.service",
		"systemctl show --property=LoadState --property=ActiveState litestream.service", "systemctl stop litestream.service",
		"litestream ltx -level all -json s3://bucket/host/notes/?region=us-east-2",
		"id --user ikigenba", "id --group --name ikigenba", "getent passwd ikigenba",
		"litestream restore -o " + filepath.Join(root, "var/opt/ikigenba/notes/state/app.db") + " s3://bucket/host/notes/?region=us-east-2",
		"nginx",
		"systemctl start litestream.service",
	}
	if executor.active || !reflect.DeepEqual(executor.events, wantEvents) {
		t.Fatalf("active = %v, events = %v, want %v", executor.active, executor.events, wantEvents)
	}
	if _, statErr := os.Stat(filepath.Join(root, "run/opsctl/restore/notes.active")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("inactive restore created marker: %v", statErr)
	}
}

func TestRestoreDisabledAppNeverRestartsAndClearsMarker(t *testing.T) {
	// R-RHQU-PDKL R-G5T9-VMYW R-FO59-8WNA R-XKEE-4ZE8
	for _, test := range []struct {
		name, manifest, wantStop, wantStart string
		wantSteps                           int
	}{
		{
			name:      "without database",
			wantStop:  "ikigenba-notes.socket, ikigenba-notes.service",
			wantStart: "ikigenba-notes.socket, ikigenba-notes.service left disabled",
			wantSteps: 5,
		},
		{
			name:      "with database",
			manifest:  "[database]\nengine = \"sqlite\"\npath = \"state/app.db\"\n",
			wantStop:  "ikigenba-notes.socket, ikigenba-notes.service, litestream.service",
			wantStart: "litestream.service; ikigenba-notes.socket, ikigenba-notes.service left disabled",
			wantSteps: 7,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			restoreInstalled(t, root, false)
			if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
				t.Fatal(err)
			}
			writeFile(t, root, "opt/notes/etc/manifest.toml", "app = \"notes\"\n"+test.manifest, 0600)
			entries := []restoreMember{{name: "state/value", data: []byte("restored")}}
			if test.manifest != "" {
				entries = append(entries, restoreMember{name: "etc/manifest.toml", data: []byte(test.manifest)})
			}
			body := hostRestoreArchive(t, entries...)
			writeFile(t, root, "run/opsctl/restore/notes.active", "", 0o600)
			executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true, disabled: true, ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`}
			report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientFor(t, body).open}, restoreConfiguredStore(t, root), "notes", nil, "", nil, func(context.Context) error { return nil })
			if err != nil || len(report.Steps) != test.wantSteps || report.Steps[2].Detail != test.wantStop || report.Steps[len(report.Steps)-1].Detail != test.wantStart {
				t.Fatalf("Restore() = %+v, %v", report, err)
			}
			if containsString(executor.events, "systemctl start ikigenba-notes.socket") || containsString(executor.events, "systemctl start ikigenba-notes.service") || containsEventFragment(executor.events, "systemctl enable") || containsEventFragment(executor.events, "systemctl disable") {
				t.Fatalf("disabled app unit changed: %v", executor.events)
			}
			if !containsString(executor.events, "systemctl stop ikigenba-notes.socket") || !containsString(executor.events, "systemctl stop ikigenba-notes.service") {
				t.Fatalf("disabled app units were not stopped: %v", executor.events)
			}
			if _, statErr := os.Stat(filepath.Join(root, "run/opsctl/restore/notes.active")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("disabled app retained activation marker: %v", statErr)
			}
		})
	}
}

func TestRestoreStoppedListsOnlyActiveUnitsWithIntent(t *testing.T) {
	// R-Y093-4019 R-XKEE-4ZE8
	for _, test := range []struct {
		name                                 string
		active, disabled, litestreamInactive bool
		litestreamLoadState                  string
		wantStopped                          []string
	}{
		{name: "active app inactive litestream", active: true, litestreamInactive: true, wantStopped: []string{"ikigenba-notes.socket", "ikigenba-notes.service"}},
		{name: "disabled app active litestream", active: true, disabled: true, wantStopped: []string{"litestream.service"}},
		{name: "inactive app active litestream", wantStopped: []string{"litestream.service"}},
		{name: "inactive app masked active litestream", litestreamLoadState: "masked", wantStopped: []string{"litestream.service"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			restoreInstalled(t, root, true)
			if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
				t.Fatal(err)
			}
			body := restoreIntegrationDatabaseArchive(t, "restored")
			executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: test.active, disabled: test.disabled, litestreamInactive: test.litestreamInactive, litestreamLoadState: test.litestreamLoadState, ltx: `[]`}
			report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientFor(t, body).open}, restoreConfiguredStore(t, root), "notes", nil, "", nil, func(context.Context) error { return nil })
			var failure *backup.RestoreError
			if !errors.As(err, &failure) || failure.Stage != "litestream restore" || !reflect.DeepEqual(failure.Stopped, test.wantStopped) || len(report.Steps) != 5 || report.Steps[4].Name != "db" {
				t.Fatalf("Restore() = %+v, %#v; stopped %v", report, err, test.wantStopped)
			}
		})
	}
}

func TestRestoreFailuresBeforeRegenerationDoNotCallCallback(t *testing.T) {
	// R-GAOV-EPXO
	for _, test := range []struct {
		name            string
		failCommand     string
		ltx             string
		badOwnership    bool
		invalidInterval bool
		wantStage       string
		wantStep        string
	}{
		{name: "stop", ltx: `[]`, failCommand: "systemctl stop ikigenba-notes.socket", wantStage: "stop", wantStep: "stop"},
		{name: "files", ltx: `[]`, badOwnership: true, wantStage: "files", wantStep: "files"},
		{name: "db", ltx: `[]`, wantStage: "litestream restore", wantStep: "db"},
		{name: "litestream", ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`, invalidInterval: true, wantStage: "litestream regeneration", wantStep: "litestream"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			restoreInstalled(t, root, true)
			if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
				t.Fatal(err)
			}
			store := restoreConfiguredStore(t, root)
			if test.invalidInterval {
				if err := store.Set("backup.service_wal_seconds", "invalid"); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(t, root, "var/lib/ikigenba/services.json", "prior launcher", 0o640)
			restoreInstalled(t, root, true)
			body := restoreIntegrationDatabaseArchive(t, "new state")
			if test.badOwnership {
				body = hostRestoreArchive(t,
					restoreMember{name: "etc/manifest.toml", data: []byte("[database]\nengine = \"sqlite\"\npath = \"state/app.db\"\n")},
					restoreMember{name: "state/value", data: []byte("new state"), uid: os.Getuid() + 100000, gid: os.Getgid()},
				)
			}
			executor := &restoreIntegrationExecutor{t: t, root: root, installed: true, active: true, failCommand: test.failCommand, ltx: test.ltx}
			callbackCalls := 0
			report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: restoreClientFor(t, body).open}, store, "notes", nil, "", nil, func(context.Context) error {
				callbackCalls++
				return nil
			})
			var failure *backup.RestoreError
			if !errors.As(err, &failure) || failure.Stage != test.wantStage || len(report.Steps) == 0 || report.Steps[len(report.Steps)-1].Name != test.wantStep || report.Steps[len(report.Steps)-1].Err == nil || callbackCalls != 0 {
				t.Fatalf("Restore() = %+v, %#v, callback calls %d", report, err, callbackCalls)
			}
			if got := string(readHostRestoreFile(t, root, "var/lib/ikigenba/services.json")); got != "prior launcher" {
				t.Fatalf("services file = %q", got)
			}
		})
	}
}

func TestRestoreDatabaseDoesNotTouchOtherServiceOrCloud(t *testing.T) {
	// R-FO59-8WNA
	root := t.TempDir()
	restoreInstalled(t, root, true)
	if err := os.MkdirAll(filepath.Join(root, "var/opt/ikigenba/notes"), 0o750); err != nil {
		t.Fatal(err)
	}
	store := restoreConfiguredStore(t, root)
	const (
		otherManifest = "app = \"other\"\n"
		otherSecret   = "unrelated secret"
	)
	writeFile(t, root, "opt/other/etc/manifest.toml", otherManifest, 0o600)
	writeFile(t, root, "var/opt/ikigenba/other/state/private", otherSecret, 0o600)
	body := restoreIntegrationDatabaseArchive(t, "database restore")
	client := restoreClientFor(t, body)
	executor := &restoreIntegrationExecutor{t: t, root: root, ltx: `[{"level":0,"min_txid":"0000000000000001","max_txid":"0000000000000001","size":412,"timestamp":"2026-09-16T11:00:00Z"}]`}
	report, err := backup.Restore(context.Background(), host.Env{Root: root, Execute: executor.execute}, cloud.Env{Open: client.open}, store, "notes", nil, "", nil, func(context.Context) error {
		executor.events = append(executor.events, "nginx")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Steps) != 7 || report.Steps[2].Detail != "litestream.service; ikigenba-notes.socket, ikigenba-notes.service already inactive" || report.Steps[6].Detail != "litestream.service; ikigenba-notes.socket, ikigenba-notes.service left inactive" {
		t.Fatalf("report = %+v", report.Steps)
	}
	if got := string(readHostRestoreFile(t, root, "opt/other/etc/manifest.toml")); got != otherManifest {
		t.Fatalf("other manifest = %q", got)
	}
	if got := string(readHostRestoreFile(t, root, "var/opt/ikigenba/other/state/private")); got != otherSecret {
		t.Fatalf("other state = %q", got)
	}
	if client.puts != 0 {
		t.Fatalf("restore wrote %d cloud objects", client.puts)
	}
	wantEvents := []string{
		"litestream ltx -level all -json s3://bucket/host/notes/?region=us-east-2",
		"zstd --quiet --decompress --stdout",
		"systemctl show --property=LoadState --property=ActiveState ikigenba-notes.socket", "systemctl show --property=LoadState --property=UnitFileState ikigenba-notes.socket",
		"systemctl stop ikigenba-notes.socket", "systemctl stop ikigenba-notes.service",
		"systemctl show --property=LoadState --property=ActiveState litestream.service", "systemctl stop litestream.service",
		"litestream ltx -level all -json s3://bucket/host/notes/?region=us-east-2",
		"id --user ikigenba", "id --group --name ikigenba", "getent passwd ikigenba",
		"litestream restore -o " + filepath.Join(root, "var/opt/ikigenba/notes/state/app.db") + " s3://bucket/host/notes/?region=us-east-2",
		"nginx",
		"systemctl start litestream.service",
	}
	if !reflect.DeepEqual(executor.events, wantEvents) {
		t.Fatalf("events = %v, want %v", executor.events, wantEvents)
	}
}

func assertActivationMarkerFailure(t *testing.T, report backup.RestoreReport, err error, wantStopped []string) {
	t.Helper()
	var failure *backup.RestoreError
	if err == nil || !errors.As(err, &failure) || failure.Stage != "activation marker" || !reflect.DeepEqual(failure.Stopped, wantStopped) {
		t.Fatalf("Restore() error = %#v", err)
	}
	if len(report.Steps) == 0 || report.Steps[0].Name != "source" || report.Steps[0].Err != nil {
		t.Fatalf("report = %+v", report.Steps)
	}
	for _, step := range report.Steps {
		if strings.Contains(step.Name, "marker") || strings.Contains(step.Detail, "marker") {
			t.Fatalf("marker maintenance appeared in report: %+v", report.Steps)
		}
	}
}

type restoreIntegrationExecutor struct {
	mu                  sync.Mutex
	t                   *testing.T
	root                string
	installed           bool
	active              bool
	socketLoadState     string
	disabled            bool
	litestreamInactive  bool
	litestreamLoadState string
	ltx                 string
	failCommand         string
	events              []string
}

func (executor *restoreIntegrationExecutor) execute(_ context.Context, command host.Command) (host.Result, error) {
	executor.mu.Lock()
	defer executor.mu.Unlock()
	text := restoreCommandText(command)
	executor.events = append(executor.events, text)
	if text == executor.failCommand {
		return host.Result{ExitCode: 1, Stdout: []byte("partial\n"), Stderr: []byte("failure\n")}, nil
	}
	switch command.Name {
	case "getent":
		return host.Result{Stdout: []byte(fmt.Sprintf("ikigenba:x:%d:%d::/nonexistent:/usr/sbin/nologin\n", os.Getuid(), os.Getgid()))}, nil
	case "id":
		if reflect.DeepEqual(command.Args, []string{"--user", "ikigenba"}) {
			return host.Result{Stdout: []byte(fmt.Sprintln(os.Getuid()))}, nil
		}
		if reflect.DeepEqual(command.Args, []string{"--group", "--name", "ikigenba"}) {
			return host.Result{Stdout: []byte("ikigenba\n")}, nil
		}
	case "chown":
		if len(command.Args) != 2 || command.Args[0] != "ikigenba:ikigenba" || !strings.HasPrefix(command.Args[1], filepath.Join(executor.root, "var/opt/ikigenba")+"/") {
			executor.t.Fatalf("unexpected data-directory ownership command: %v", command.Args)
		}
		return host.Result{}, nil
	case "zstd":
		compressed, err := io.ReadAll(command.Stdin)
		if err != nil {
			return host.Result{}, err
		}
		data := decodeRawZstandardFrame(executor.t, compressed)
		if command.Stdout != nil {
			_, err := command.Stdout.Write(data)
			return host.Result{}, err
		}
		return host.Result{Stdout: data}, nil
	case "systemctl":
		if len(command.Args) == 4 && command.Args[0] == "show" {
			if command.Args[2] == "--property=UnitFileState" {
				load, state := "not-found", "disabled"
				if executor.installed {
					load = "loaded"
				}
				if executor.socketLoadState != "" {
					load = executor.socketLoadState
				}
				if !executor.disabled {
					state = "enabled"
				}
				return host.Result{Stdout: []byte("LoadState=" + load + "\nUnitFileState=" + state + "\n")}, nil
			}
			load, active := "not-found", "inactive"
			if executor.installed || command.Args[3] == "litestream.service" {
				load = "loaded"
			}
			if executor.socketLoadState != "" && command.Args[3] != "litestream.service" {
				load = executor.socketLoadState
			}
			if executor.litestreamLoadState != "" && command.Args[3] == "litestream.service" {
				load = executor.litestreamLoadState
			}
			if executor.active && command.Args[3] != "litestream.service" || command.Args[3] == "litestream.service" && !executor.litestreamInactive {
				active = "active"
			}
			return host.Result{Stdout: []byte("LoadState=" + load + "\nActiveState=" + active + "\n")}, nil
		}
		if len(command.Args) == 2 && command.Args[0] == "stop" {
			if command.Args[1] == "ikigenba-notes.socket" {
				executor.active = false
			}
			return host.Result{}, nil
		}
		if len(command.Args) == 2 && command.Args[0] == "start" {
			if command.Args[1] == "ikigenba-notes.socket" {
				executor.active = true
			}
			return host.Result{}, nil
		}
	case "litestream":
		if len(command.Args) == 5 && command.Args[0] == "ltx" {
			return host.Result{Stdout: []byte(executor.ltx)}, nil
		}
		if command.Args[0] == "restore" {
			if destination := restoreOutput(command.Args); destination != "" {
				writeRestoreSQLite(executor.t, destination)
			}
			return host.Result{}, nil
		}
	}
	return host.Result{}, fmt.Errorf("unexpected command %q", text)
}

func restoreIntegrationDatabaseArchive(t *testing.T, value string) []byte {
	t.Helper()
	return hostRestoreArchive(t,
		restoreMember{name: "etc/manifest.toml", data: []byte("[database]\nengine = \"sqlite\"\npath = \"state/app.db\"\n")},
		restoreMember{name: "state/value", data: []byte(value)},
	)
}

func restoreIntegrationTime(t *testing.T, value string) *time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return &parsed
}
