package backup_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/backup"
	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
)

var _ func(context.Context, host.Env, cloud.Env, config.Store) (backup.HostRestoreResult, error) = backup.HostRestore

func TestHostRestoreAPI(t *testing.T) {
	// R-Y6LL-649Y R-SUWV-FI7W
	result := backup.HostRestoreResult{Object: "s3://bucket/host.tar.zst", Size: 7, Files: 3, SourceReady: true, FilesRestored: true, FailedStep: "extract"}
	var (
		object        string
		size          int64
		files         int
		sourceReady   bool
		filesRestored bool
		failedStep    string
	)
	object, size, files, sourceReady, filesRestored, failedStep = result.Object, result.Size, result.Files, result.SourceReady, result.FilesRestored, result.FailedStep
	if object != "s3://bucket/host.tar.zst" || size != 7 || files != 3 || !sourceReady || !filesRestored || failedStep != "extract" {
		t.Fatalf("HostRestoreResult = %+v", result)
	}
}

func TestHostRestoreSelectsNewestImmediateArchive(t *testing.T) {
	// R-YGCS-8A7I R-F8PH-QCIE
	root := t.TempDir()
	t.Cleanup(func() { assertHostStageGone(t, root) })
	store := configuredHostStore(t, root)
	writeFile(t, root, "etc/ikigenba/stale", "stale", 0o600)
	writeFile(t, root, "etc/letsencrypt/live/stale.pem", "stale certificate", 0o600)
	selectedURI := "s3://bucket/project/host/2026-09-16T12:00:00+00:00.tar.zst"
	selectedBody := hostRestoreArchive(t,
		restoreMember{name: "etc/ikigenba", typeflag: tar.TypeDir, mode: 0o750},
		restoreMember{name: "etc/ikigenba/config.json", data: []byte("restored\n"), mode: 0o640},
	)
	client := &restoreCloud{
		objects: []cloud.Object{
			{URI: "s3://bucket/project/host/not-a-time.tar.zst", Modified: time.Now().Add(100 * time.Hour)},
			{URI: "s3://bucket/project/host/2026-09-17T00:00:00Z.tar.zst/nested", Modified: time.Now().Add(200 * time.Hour)},
			{URI: "s3://other/host/2027-01-01T00:00:00Z.tar.zst", Modified: time.Now().Add(300 * time.Hour)},
			{URI: "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst", Modified: time.Now().Add(400 * time.Hour)},
			{URI: selectedURI, Modified: time.Time{}},
			{URI: "s3://bucket/project/host/2026-09-15T23:59:59Z.tar.zst", Modified: time.Now().Add(500 * time.Hour)},
		},
		bodies: map[string][]byte{selectedURI: selectedBody},
	}
	result, err := backup.HostRestore(context.Background(), restoreHostEnv(t, root), cloud.Env{Open: client.open}, store)
	if err != nil {
		t.Fatalf("HostRestore() error = %v", err)
	}
	want := backup.HostRestoreResult{
		Object:        "host/2026-09-16T12:00:00+00:00.tar.zst",
		Size:          int64(len(selectedBody)),
		Files:         1,
		SourceReady:   true,
		FilesRestored: true,
		AccountsReady: true,
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("HostRestore() result = %+v, want %+v", result, want)
	}
	if !reflect.DeepEqual(client.listed, []string{"s3://bucket/project/host/"}) || !reflect.DeepEqual(client.got, []string{selectedURI}) {
		t.Fatalf("cloud reads = list %v, get %v", client.listed, client.got)
	}
	if client.puts != 0 || len(client.readers) != 1 || !client.readers[0].closed {
		t.Fatalf("cloud writes = %d, readers = %#v", client.puts, client.readers)
	}
	if data := readHostRestoreFile(t, root, "etc/ikigenba/config.json"); string(data) != "restored\n" {
		t.Fatalf("restored config = %q", data)
	}
	if _, err := os.Lstat(filepath.Join(root, "etc/letsencrypt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("omitted certificate tree exists: %v", err)
	}
}

func TestHostRestoreRejectsInvalidArchivesBeforeChanges(t *testing.T) {
	// R-F69O-YT10 R-F8PH-QCIE
	tests := []struct {
		name        string
		members     []restoreMember
		corruptTar  bool
		decompress  host.Result
		wantMessage string
	}{
		{name: "corrupt compression", decompress: host.Result{Stderr: []byte("bad frame\n"), ExitCode: 1}, wantMessage: "decompress host archive"},
		{name: "corrupt tar", corruptTar: true, wantMessage: "tar archive"},
		{name: "absolute name", members: []restoreMember{{name: "/etc/ikigenba/file", data: []byte("bad")}}, wantMessage: "unsafe archive entry"},
		{name: "traversal component", members: []restoreMember{{name: "etc/ikigenba/../letsencrypt/file", data: []byte("bad")}}, wantMessage: "unsafe archive entry"},
		{name: "outside destination", members: []restoreMember{{name: "opt/app/file", data: []byte("bad")}}, wantMessage: "outside host restore trees"},
		{name: "special device", members: []restoreMember{{name: "etc/ikigenba/device", typeflag: tar.TypeChar}}, wantMessage: "special device"},
		{name: "write through symlink", members: []restoreMember{
			{name: "etc/ikigenba/link", typeflag: tar.TypeSymlink, linkname: "../../../outside"},
			{name: "etc/ikigenba/link/file", data: []byte("bad")},
		}, wantMessage: "traverses symlink"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			t.Cleanup(func() { assertHostStageGone(t, root) })
			store := configuredHostStore(t, root)
			writeFile(t, root, "etc/ikigenba/existing", "configuration", 0o640)
			writeFile(t, root, "etc/letsencrypt/existing", "certificate", 0o600)
			before := fileTreeSnapshot(t, root)
			body := hostRestoreArchive(t, test.members...)
			if test.corruptTar {
				body = rawZstandardFrame([]byte("not a tar archive"))
			}
			uri := "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst"
			client := &restoreCloud{objects: []cloud.Object{{URI: uri}}, bodies: map[string][]byte{uri: body}}
			env := restoreHostEnv(t, root)
			if test.decompress.ExitCode != 0 {
				env.Execute = func(_ context.Context, command host.Command) (host.Result, error) {
					_, err := io.Copy(io.Discard, command.Stdin)
					return test.decompress, err
				}
			}
			result, err := backup.HostRestore(context.Background(), env, cloud.Env{Open: client.open}, store)
			if err == nil || !strings.Contains(err.Error(), test.wantMessage) {
				t.Fatalf("HostRestore() error = %v, want containing %q", err, test.wantMessage)
			}
			if result.Object != "host/2026-09-16T12:00:00Z.tar.zst" || result.Size != int64(len(body)) || result.SourceReady || result.FilesRestored || result.Files != 0 || result.FailedStep != "source" {
				t.Fatalf("HostRestore() result = %+v", result)
			}
			if after := fileTreeSnapshot(t, root); !reflect.DeepEqual(after, before) {
				t.Fatalf("invalid archive changed filesystem:\nbefore %v\nafter  %v", before, after)
			}
			if len(client.readers) != 1 || !client.readers[0].closed {
				t.Fatalf("object reader was not closed: %#v", client.readers)
			}
		})
	}
}

func TestHostRestoreReplacesTreesAndPreservesArchiveMetadata(t *testing.T) {
	// R-TU9Y-IUQ1 R-F8PH-QCIE R-9JTU-C7U1
	root := t.TempDir()
	t.Cleanup(func() { assertHostStageGone(t, root) })
	store := configuredHostStore(t, root)
	writeFile(t, root, "etc/ikigenba/stale", "remove", 0o600)
	writeFile(t, root, "etc/letsencrypt/stale", "remove", 0o600)
	writeFile(t, root, "opt/app/state/data", "untouched service", 0o600)
	writeFile(t, root, "var/opt/ikigenba/app/state/data", "untouched new data", 0o600)
	writeFile(t, root, "etc/opt/ikigenba/app/env", "untouched secret", 0o600)
	writeFile(t, root, "etc/nginx/nginx.conf", "untouched nginx", 0o600)
	writeFile(t, root, "etc/systemd/system/ikigenba-app.service", "untouched unit", 0o600)
	writeFile(t, root, "var/lib/ikigenba/services.json", "generated launcher", 0o640)
	writeFile(t, root, "run/ikigenba/services.json", "runtime services sentinel", 0o640)
	writeFile(t, root, "var/lib/ikigenba/sentinel", "untouched sibling", 0o600)
	servicesBefore := fileTreeSnapshot(t, filepath.Join(root, "var/lib/ikigenba"))
	untouched := map[string]string{
		"etc/opt/ikigenba/app/env":                "untouched secret",
		"opt/app/state/data":                      "untouched service",
		"var/opt/ikigenba/app/state/data":         "untouched new data",
		"etc/nginx/nginx.conf":                    "untouched nginx",
		"etc/systemd/system/ikigenba-app.service": "untouched unit",
		"var/lib/ikigenba/services.json":          "generated launcher",
		"run/ikigenba/services.json":              "runtime services sentinel",
		"var/lib/ikigenba/sentinel":               "untouched sibling",
	}
	body := hostRestoreArchive(t,
		restoreMember{name: "etc/ikigenba", typeflag: tar.TypeDir, mode: 0o750},
		restoreMember{name: "etc/ikigenba/nested", typeflag: tar.TypeDir, mode: 0o777},
		restoreMember{name: "etc/ikigenba/nested/settings", data: []byte("restored settings\n"), mode: 0o647},
		restoreMember{name: "etc/ikigenba/implied/settings", data: []byte("implied"), mode: 0o644},
		restoreMember{name: "etc/ikigenba/current", typeflag: tar.TypeSymlink, linkname: "nested/settings"},
		restoreMember{name: "etc/letsencrypt", typeflag: tar.TypeDir, mode: 0o711},
		restoreMember{name: "etc/letsencrypt/archive", typeflag: tar.TypeDir, mode: 0o700},
		restoreMember{name: "etc/letsencrypt/archive/certificate.pem", data: []byte("restored certificate\n"), mode: 0o600},
	)
	uri := "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst"
	client := &restoreCloud{objects: []cloud.Object{{URI: uri}}, bodies: map[string][]byte{uri: body}}
	forbidden := newFileAccessWatch(t, filepath.Join(root, "opt"), filepath.Join(root, "etc/opt"), filepath.Join(root, "var/opt"))
	result, err := backup.HostRestore(context.Background(), restoreHostEnv(t, root), cloud.Env{Open: client.open}, store)
	forbidden.assertQuiet(t)
	if err != nil || !result.SourceReady || !result.FilesRestored || result.Files != 4 || result.FailedStep != "" {
		t.Fatalf("HostRestore() = %+v, %v", result, err)
	}
	if data := readHostRestoreFile(t, root, "etc/ikigenba/nested/settings"); string(data) != "restored settings\n" {
		t.Fatalf("restored file = %q", data)
	}
	if info, err := os.Lstat(filepath.Join(root, "etc/ikigenba/implied")); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("implied directory: %v %v", info, err)
	}
	if info, err := os.Lstat(filepath.Join(root, "etc/ikigenba/implied/settings")); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("implied file: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(root, "etc/ikigenba/nested")); err != nil || info.Mode().Perm() != 0o770 {
		t.Fatalf("restored directory mode = %v, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(root, "etc/ikigenba/nested/settings")); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("restored file mode = %v, %v", info, err)
	}
	if target, err := os.Readlink(filepath.Join(root, "etc/ikigenba/current")); err != nil || target != "nested/settings" {
		t.Fatalf("restored symlink = %q, %v", target, err)
	}
	if info, err := os.Lstat(filepath.Join(root, "etc/ikigenba")); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("restored configuration root mode = %v, %v", info, err)
	}
	if info, err := os.Lstat(filepath.Join(root, "etc/letsencrypt")); err != nil || info.Mode().Perm() != 0o711 {
		t.Fatalf("restored certificate root mode = %v, %v", info, err)
	}
	if data := readHostRestoreFile(t, root, "etc/letsencrypt/archive/certificate.pem"); string(data) != "restored certificate\n" {
		t.Fatalf("restored certificate = %q", data)
	}
	if info, err := os.Stat(filepath.Join(root, "etc/letsencrypt/archive/certificate.pem")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("restored certificate mode = %v, %v", info, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "etc/ikigenba/stale")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale configuration remains: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "etc/letsencrypt/stale")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale certificate remains: %v", err)
	}
	for name, want := range untouched {
		data := readHostRestoreFile(t, root, name)
		if string(data) != want {
			t.Fatalf("out-of-scope file %q = %q", name, data)
		}
	}
	if servicesAfter := fileTreeSnapshot(t, filepath.Join(root, "var/lib/ikigenba")); !reflect.DeepEqual(servicesAfter, servicesBefore) {
		t.Fatalf("generated services tree changed: before %v, after %v", servicesBefore, servicesAfter)
	}
	if client.puts != 0 {
		t.Fatalf("cloud writes = %d", client.puts)
	}
}

func TestHostRestorePhaseFailures(t *testing.T) {
	// R-YGCS-8A7I R-F8PH-QCIE R-DK7F-CAV0
	t.Run("cancellation before source selection has no failed step", func(t *testing.T) {
		root := t.TempDir()
		t.Cleanup(func() { assertHostStageGone(t, root) })
		store := configuredHostStore(t, root)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result, err := backup.HostRestore(ctx, restoreHostEnv(t, root), cloud.Env{Open: func(context.Context, string) (cloud.Client, error) {
			t.Fatal("opened cloud storage after preworkflow cancellation")
			return nil, nil
		}}, store)
		if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(result, backup.HostRestoreResult{}) {
			t.Fatalf("HostRestore() = %+v, %v, want zero result and context cancellation", result, err)
		}
	})

	t.Run("no matching archive", func(t *testing.T) {
		root := t.TempDir()
		t.Cleanup(func() { assertHostStageGone(t, root) })
		store := configuredHostStore(t, root)
		writeFile(t, root, "etc/ikigenba/existing", "keep", 0o600)
		before := fileTreeSnapshot(t, root)
		client := &restoreCloud{objects: []cloud.Object{{URI: "s3://bucket/project/host/not-an-archive"}}}
		result, err := backup.HostRestore(context.Background(), restoreHostEnv(t, root), cloud.Env{Open: client.open}, store)
		if err == nil || !strings.Contains(err.Error(), "no host backup found") || result.FailedStep != "source" || result.SourceReady || result.FilesRestored {
			t.Fatalf("HostRestore() = %+v, %v", result, err)
		}
		if after := fileTreeSnapshot(t, root); !reflect.DeepEqual(after, before) {
			t.Fatalf("missing archive changed filesystem:\nbefore %v\nafter  %v", before, after)
		}
	})

	t.Run("stage creation failure is a source failure", func(t *testing.T) {
		// R-9C9O-862I
		store := configuredHostStore(t, t.TempDir())
		body := hostRestoreArchive(t,
			restoreMember{name: "etc/ikigenba", typeflag: tar.TypeDir, mode: 0o750},
			restoreMember{name: "etc/ikigenba/file", data: []byte("ready"), mode: 0o600},
		)
		uri := "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst"
		client := &restoreCloud{objects: []cloud.Object{{URI: uri}}, bodies: map[string][]byte{uri: body}}
		missingRoot := filepath.Join(t.TempDir(), "missing")
		result, err := backup.HostRestore(context.Background(), restoreHostEnv(t, missingRoot), cloud.Env{Open: client.open}, store)
		if err == nil || result.Object != "host/2026-09-16T12:00:00Z.tar.zst" || result.Size != 0 || result.SourceReady || result.FilesRestored || result.Files != 0 || result.FailedStep != "source" {
			t.Fatalf("HostRestore() = %+v, %v", result, err)
		}
	})

	t.Run("cancellation after selection retains source result", func(t *testing.T) {
		root := t.TempDir()
		t.Cleanup(func() { assertHostStageGone(t, root) })
		store := configuredHostStore(t, root)
		writeFile(t, root, "etc/ikigenba/existing", "keep", 0o600)
		before := fileTreeSnapshot(t, root)
		body := hostRestoreArchive(t,
			restoreMember{name: "etc/ikigenba", typeflag: tar.TypeDir, mode: 0o750},
			restoreMember{name: "etc/ikigenba/file", data: []byte("do not publish"), mode: 0o600},
		)
		uri := "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst"
		client := &restoreCloud{objects: []cloud.Object{{URI: uri}}, bodies: map[string][]byte{uri: body}}
		ctx, cancel := context.WithCancel(context.Background())
		env := restoreHostEnv(t, root)
		execute := env.Execute
		env.Execute = func(ctx context.Context, command host.Command) (host.Result, error) {
			result, err := execute(ctx, command)
			cancel()
			return result, err
		}

		result, err := backup.HostRestore(ctx, env, cloud.Env{Open: client.open}, store)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("HostRestore() error = %v, want context cancellation", err)
		}
		want := backup.HostRestoreResult{
			Object:     "host/2026-09-16T12:00:00Z.tar.zst",
			Size:       int64(len(body)),
			FailedStep: "source",
		}
		if !reflect.DeepEqual(result, want) {
			t.Fatalf("HostRestore() result = %+v, want %+v", result, want)
		}
		if after := fileTreeSnapshot(t, root); !reflect.DeepEqual(after, before) {
			t.Fatalf("canceled restore changed filesystem:\nbefore %v\nafter  %v", before, after)
		}
	})

	t.Run("second replacement failure retains first replacement", func(t *testing.T) {
		root := t.TempDir()
		t.Cleanup(func() { assertHostStageGone(t, root) })
		store := configuredHostStore(t, root)
		writeFile(t, root, "etc/ikigenba/stale", "remove", 0o600)
		writeFile(t, root, "etc/letsencrypt/blocked/existing.pem", "existing", 0o600)
		blocked := filepath.Join(root, "etc/letsencrypt/blocked")
		blockedInfo, err := os.Stat(blocked)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(blocked, 0); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Chmod(blocked, blockedInfo.Mode().Perm()); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("restore blocked directory permissions: %v", err)
			}
		}()

		body := hostRestoreArchive(t,
			restoreMember{name: "etc/ikigenba", typeflag: tar.TypeDir, mode: 0o750},
			restoreMember{name: "etc/ikigenba/restored", data: []byte("published"), mode: 0o600},
			restoreMember{name: "etc/letsencrypt", typeflag: tar.TypeDir, mode: 0o700},
			restoreMember{name: "etc/letsencrypt/archived.pem", data: []byte("not published"), mode: 0o600},
		)
		uri := "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst"
		client := &restoreCloud{objects: []cloud.Object{{URI: uri}}, bodies: map[string][]byte{uri: body}}
		result, err := backup.HostRestore(context.Background(), restoreHostEnv(t, root), cloud.Env{Open: client.open}, store)
		if err == nil {
			t.Fatal("HostRestore() error = nil, want second replacement failure")
		}
		want := backup.HostRestoreResult{
			Object:        "host/2026-09-16T12:00:00Z.tar.zst",
			Size:          int64(len(body)),
			Files:         1,
			SourceReady:   true,
			AccountsReady: true,
			FailedStep:    "files",
		}
		if !reflect.DeepEqual(result, want) {
			t.Fatalf("HostRestore() result = %+v, want %+v", result, want)
		}
		if data := readHostRestoreFile(t, root, "etc/ikigenba/restored"); string(data) != "published" {
			t.Fatalf("first replacement = %q", data)
		}
		if _, err := os.Lstat(filepath.Join(root, "etc/ikigenba/stale")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale configuration remains after first replacement: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, "etc/letsencrypt/archived.pem")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed second replacement published archive: %v", err)
		}
	})

	t.Run("source configuration is captured before selected object access", func(t *testing.T) {
		root := t.TempDir()
		t.Cleanup(func() { assertHostStageGone(t, root) })
		store := configuredHostStore(t, root)
		body := hostRestoreArchive(t,
			restoreMember{name: "etc/ikigenba", typeflag: tar.TypeDir, mode: 0o750},
			restoreMember{name: "etc/ikigenba/restored", data: []byte("captured source"), mode: 0o600},
		)
		uri := "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst"
		client := &restoreCloud{objects: []cloud.Object{{URI: uri}}, bodies: map[string][]byte{uri: body}}
		client.listHook = func(listedPrefix string) {
			if listedPrefix != "s3://bucket/project/host/" {
				t.Fatalf("ListObjects() prefix = %q, want captured prefix", listedPrefix)
			}
			if err := store.Set("backup.s3_uri", "s3://different/reconfigured/"); err != nil {
				t.Fatal(err)
			}
			if err := store.Set("aws.region", "eu-west-1"); err != nil {
				t.Fatal(err)
			}
		}

		result, err := backup.HostRestore(context.Background(), restoreHostEnv(t, root), cloud.Env{Open: client.open}, store)
		if err != nil || !result.SourceReady || !result.FilesRestored {
			t.Fatalf("HostRestore() = %+v, %v", result, err)
		}
		if !reflect.DeepEqual(client.opened, []string{"us-east-2"}) ||
			!reflect.DeepEqual(client.listed, []string{"s3://bucket/project/host/"}) ||
			!reflect.DeepEqual(client.got, []string{uri}) {
			t.Fatalf("cloud source = open %v, list %v, get %v", client.opened, client.listed, client.got)
		}
		if data := readHostRestoreFile(t, root, "etc/ikigenba/restored"); string(data) != "captured source" {
			t.Fatalf("restored file = %q", data)
		}
	})

	t.Run("reader returned with download error is closed", func(t *testing.T) {
		root := t.TempDir()
		t.Cleanup(func() { assertHostStageGone(t, root) })
		store := configuredHostStore(t, root)
		uri := "s3://bucket/project/host/2026-09-16T12:00:00Z.tar.zst"
		client := &restoreCloud{
			objects: []cloud.Object{{URI: uri}},
			bodies:  map[string][]byte{uri: rawZstandardFrame(nil)},
			getErr:  errors.New("download interrupted"),
		}
		result, err := backup.HostRestore(context.Background(), restoreHostEnv(t, root), cloud.Env{Open: client.open}, store)
		if err == nil || !strings.Contains(err.Error(), "download interrupted") || result.FailedStep != "source" {
			t.Fatalf("HostRestore() = %+v, %v", result, err)
		}
		if len(client.readers) != 1 || !client.readers[0].closed {
			t.Fatalf("object reader was not closed: %#v", client.readers)
		}
	})

	t.Run("missing cloud dependency has no step or effects", func(t *testing.T) {
		root := t.TempDir()
		t.Cleanup(func() { assertHostStageGone(t, root) })
		store := configuredHostStore(t, root)
		writeFile(t, root, "etc/ikigenba/existing", "unchanged", 0o600)
		before := fileTreeSnapshot(t, root)
		executions := 0
		result, err := backup.HostRestore(context.Background(), host.Env{Root: root, Execute: func(context.Context, host.Command) (host.Result, error) {
			executions++
			return host.Result{}, errors.New("unexpected host command")
		}}, cloud.Env{}, store)
		if err == nil || !strings.Contains(err.Error(), "cloud access is not configured") || !reflect.DeepEqual(result, backup.HostRestoreResult{}) {
			t.Fatalf("HostRestore() = %+v, %v", result, err)
		}
		if executions != 0 || !reflect.DeepEqual(fileTreeSnapshot(t, root), before) {
			t.Fatalf("missing cloud dependency effects: executions %d", executions)
		}
	})
}

type restoreMember struct {
	name     string
	typeflag byte
	mode     int64
	linkname string
	data     []byte
	uid      int
	gid      int
	uname    string
	gname    string
	pax      map[string]string
}

func hostRestoreArchive(t *testing.T, members ...restoreMember) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	for _, member := range members {
		typeflag := member.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		mode := member.mode
		if mode == 0 {
			mode = 0o600
		}
		uid, gid := member.uid, member.gid
		if uid == 0 && gid == 0 && member.uname == "" && member.gname == "" {
			uid, gid = os.Getuid(), os.Getgid()
		}
		header := &tar.Header{
			Name: member.name, Typeflag: typeflag, Mode: mode, Linkname: member.linkname,
			Uid: uid, Gid: gid, Uname: member.uname, Gname: member.gname, PAXRecords: member.pax,
		}
		if typeflag == tar.TypeReg {
			header.Size = int64(len(member.data))
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(member.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return rawZstandardFrame(archive.Bytes())
}

func restoreHostEnv(t *testing.T, root string) host.Env {
	t.Helper()
	return host.Env{Root: root, Execute: func(_ context.Context, command host.Command) (host.Result, error) {
		switch command.Name {
		case "zstd":
			if !reflect.DeepEqual(command.Args, []string{"--quiet", "--decompress", "--stdout"}) {
				return host.Result{}, fmt.Errorf("unexpected command %q %v", command.Name, command.Args)
			}
			compressed, err := io.ReadAll(command.Stdin)
			if err != nil {
				return host.Result{}, err
			}
			data := decodeRawZstandardFrame(t, compressed)
			if command.Stdout != nil {
				_, err := command.Stdout.Write(data)
				return host.Result{}, err
			}
			return host.Result{Stdout: data}, nil
		case "systemctl":
			if len(command.Args) == 4 && command.Args[0] == "show" {
				return host.Result{Stdout: []byte("LoadState=not-found\nActiveState=inactive\n")}, nil
			}
			if reflect.DeepEqual(command.Args, []string{"stop", "litestream.service"}) {
				return host.Result{}, nil
			}
			if len(command.Args) == 2 && command.Args[0] == "start" {
				return host.Result{}, nil
			}
		case "litestream":
			if len(command.Args) == 5 && command.Args[0] == "ltx" {
				return host.Result{Stdout: []byte(`[{"timestamp":"2026-09-16T11:00:00Z"}]`)}, nil
			}
			if len(command.Args) >= 4 && command.Args[0] == "restore" && command.Args[1] == "-o" {
				writeRestoreSQLite(t, command.Args[2])
				return host.Result{}, nil
			}
		case "chown":
			if len(command.Args) == 2 && command.Args[0] == "ikigenba:ikigenba" && strings.HasPrefix(command.Args[1], filepath.Join(root, "var/opt/ikigenba")+"/") {
				return host.Result{}, nil
			}
		case "getent":
			if reflect.DeepEqual(command.Args, []string{"passwd", "ikigenba"}) {
				return host.Result{Stdout: []byte(fmt.Sprintf("ikigenba:x:%d:%d::/nonexistent:/usr/sbin/nologin\n", os.Getuid(), os.Getgid()))}, nil
			}
		case "id":
			if reflect.DeepEqual(command.Args, []string{"--user", "ikigenba"}) {
				return host.Result{Stdout: []byte(fmt.Sprintln(os.Getuid()))}, nil
			}
			if reflect.DeepEqual(command.Args, []string{"--group", "--name", "ikigenba"}) {
				return host.Result{Stdout: []byte("ikigenba\n")}, nil
			}
		}
		return host.Result{}, fmt.Errorf("unexpected command %q %v", command.Name, command.Args)
	}}
}

func readHostRestoreFile(t *testing.T, rootName, name string) []byte {
	t.Helper()
	root, err := os.OpenRoot(rootName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type trackedRestoreReader struct {
	*bytes.Reader
	closed bool
}

func (reader *trackedRestoreReader) Close() error {
	reader.closed = true
	return nil
}

type restoreCloud struct {
	objects  []cloud.Object
	bodies   map[string][]byte
	opened   []string
	listed   []string
	got      []string
	readers  []*trackedRestoreReader
	puts     int
	getErr   error
	listErr  error
	listHook func(string)
	copies   [][2]string
	copyErr  error
	copyHook func()
	// getHook may answer a GetObject call in place of bodies.
	getHook func(string) (io.ReadCloser, error, bool)
}

func (client *restoreCloud) open(_ context.Context, region string) (cloud.Client, error) {
	client.opened = append(client.opened, region)
	if region != "us-east-2" {
		return nil, fmt.Errorf("region = %q", region)
	}
	return client, nil
}

func (client *restoreCloud) GetObject(_ context.Context, uri string) (io.ReadCloser, error) {
	client.got = append(client.got, uri)
	if client.getHook != nil {
		if reader, err, ok := client.getHook(uri); ok {
			return reader, err
		}
	}
	body, ok := client.bodies[uri]
	if !ok {
		return nil, cloud.ErrNotFound
	}
	reader := &trackedRestoreReader{Reader: bytes.NewReader(body)}
	client.readers = append(client.readers, reader)
	return reader, client.getErr
}

func (client *restoreCloud) PutObject(context.Context, string, io.Reader) error {
	client.puts++
	return errors.New("unexpected cloud write")
}

func (client *restoreCloud) ListObjects(_ context.Context, prefix string) ([]cloud.Object, error) {
	client.listed = append(client.listed, prefix)
	if client.listHook != nil {
		client.listHook(prefix)
	}
	if client.listErr != nil {
		return nil, client.listErr
	}
	return append([]cloud.Object(nil), client.objects...), nil
}

func (client *restoreCloud) ListChildren(ctx context.Context, prefix string, visit func(cloud.Object) error) error {
	objects, err := client.ListObjects(ctx, prefix)
	if err != nil {
		return err
	}
	return visitChildren(objects, prefix, visit)
}

func (*restoreCloud) DeleteObject(context.Context, string) error {
	panic("unexpected DeleteObject")
}

func (client *restoreCloud) CopyObject(_ context.Context, source, destination string) error {
	client.copies = append(client.copies, [2]string{source, destination})
	if client.copyHook != nil {
		client.copyHook()
	}
	if client.copyErr != nil {
		return client.copyErr
	}
	body, ok := client.bodies[source]
	if !ok {
		return cloud.ErrNotFound
	}
	client.bodies[destination] = body
	return nil
}

func (*restoreCloud) ReadSecrets(context.Context, string) (map[string]string, error) {
	return nil, errors.New("unexpected secret read")
}
