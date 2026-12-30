package backup_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/opsctl/internal/apps"
	"github.com/ikigenba/ikigenba/opsctl/internal/backup"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
)

func TestDatabaseFiles(t *testing.T) {
	// R-JMWT-CBFN R-JO4P-Q36C
	database := apps.Database{Engine: "sqlite", Path: "state/nested/app.db"}
	want := []string{"state/nested/app.db", "state/nested/app.db-wal", "state/nested/app.db-shm", "state/nested/.app.db-litestream"}
	if got := backup.DatabaseFiles(database); !reflect.DeepEqual(got, want) {
		t.Fatalf("DatabaseFiles() = %#v, want %#v", got, want)
	}
}

func TestRegenerateRendersDiscoveredDatabases(t *testing.T) {
	// R-JKH0-KRY9 R-HLWS-EFZW R-D0O4-CTXV
	root, store := regenerationFixture(t)
	for key, value := range map[string]string{
		"backup.s3_uri":              "s3://backups.example/hosts/example/",
		"backup.service_db_seconds":  "1",
		"backup.service_wal_seconds": "1",
	} {
		if err := store.Set(key, value); err != nil {
			t.Fatalf("Set(%q): %v", key, err)
		}
	}
	writeService(t, root, "zeta", "app = \"zeta\"\n[database]\nengine = \"sqlite\"\npath = \"state/zeta.db\"\n")
	writeService(t, root, "empty", "app = \"empty\"\n")
	writeService(t, root, "alpha", "[database]\nengine = \"sqlite\"\npath = \"state/nested/alpha.db\"\n")
	if err := os.MkdirAll(filepath.Join(root, "opt", "state-only", "state"), 0o750); err != nil {
		t.Fatal(err)
	}

	changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
	if err != nil || !changed {
		t.Fatalf("Regenerate() = %v, %v, want true, nil", changed, err)
	}
	want := "region: 'us-west-2'\n" +
		"snapshot:\n  interval: 1s\n  retention: 2.5s\n" +
		"sync-interval: 1s\n" +
		"socket:\n  enabled: true\n  path: '" + filepath.ToSlash(filepath.Join(root, "var/run/litestream.sock")) + "'\n  permissions: 0600\n" +
		"retention:\n  enabled: true\n" +
		defaultCompaction +
		"dbs:\n" +
		"  - path: '" + filepath.ToSlash(filepath.Join(root, "var/opt/ikigenba/alpha/state/nested/alpha.db")) + "'\n" +
		"    replica:\n      url: 's3://backups.example/hosts/example/alpha/'\n      force-path-style: true\n" +
		"  - path: '" + filepath.ToSlash(filepath.Join(root, "var/opt/ikigenba/zeta/state/zeta.db")) + "'\n" +
		"    replica:\n      url: 's3://backups.example/hosts/example/zeta/'\n      force-path-style: true\n"
	if got := readLitestream(t, root); got != want {
		t.Fatalf("litestream.yml =\n%s\nwant:\n%s", got, want)
	}
	info, err := os.Stat(filepath.Join(root, "etc/litestream.yml"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("litestream.yml mode = %v, %v, want 0600", info, err)
	}
}

func TestRegenerateEmptyDatabaseSequence(t *testing.T) {
	// R-D0O4-CTXV
	root, store := regenerationFixture(t)
	writeService(t, root, "notes", "app = \"notes\"\n")
	if _, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store); err != nil {
		t.Fatal(err)
	}
	want := "region: 'us-west-2'\n" +
		"snapshot:\n  interval: 3600s\n  retention: 9000s\n" +
		"sync-interval: 5s\n" +
		"socket:\n  enabled: true\n  path: '" + filepath.ToSlash(filepath.Join(root, "var/run/litestream.sock")) + "'\n  permissions: 0600\n" +
		"retention:\n  enabled: true\n" +
		defaultCompaction +
		"dbs: []\n"
	if got := readLitestream(t, root); got != want {
		t.Fatalf("litestream.yml = %q, want %q", got, want)
	}
}

// defaultCompaction is what the unset prune and merge periods generate.
const defaultCompaction = "l0-retention-check-interval: 300s\nlevels:\n  - interval: 300s\n  - interval: 1800s\n  - interval: 10800s\n"

func compactionFixture(t *testing.T, periods map[string]string) (string, config.Store) {
	t.Helper()
	root, store := regenerationFixture(t)
	values := map[string]string{
		"aws.region":                 "us-east-2",
		"backup.s3_uri":              "s3://ikigenba.dev/sbx/",
		"backup.service_db_seconds":  "86400",
		"backup.service_wal_seconds": "300",
	}
	for key, value := range periods {
		values[key] = value
	}
	for key, value := range values {
		if err := store.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	return root, store
}

func TestRegenerateWritesWholeFile(t *testing.T) {
	for _, test := range []struct {
		name    string
		periods map[string]string
		want    string
	}{
		{
			// R-AWST-7UJY
			name: "defaults",
			want: "region: 'us-east-2'\nsnapshot:\n  interval: 86400s\n  retention: 216000s\nsync-interval: 300s\nsocket:\n  enabled: true\n  path: '<root>/var/run/litestream.sock'\n  permissions: 0600\nretention:\n  enabled: true\nl0-retention-check-interval: 300s\nlevels:\n  - interval: 300s\n  - interval: 1800s\n  - interval: 10800s\ndbs:\n  - path: '<root>/var/opt/ikigenba/crm/state/crm.db'\n    replica:\n      url: 's3://ikigenba.dev/sbx/crm/'\n      force-path-style: true\n",
		},
		{
			// R-AY0P-LMAN
			name: "configured",
			periods: map[string]string{
				"backup.service_db_seconds":        "3601",
				"backup.service_wal_seconds":       "5",
				"backup.service_wal_prune_seconds": "60",
				"backup.service_wal_merge_seconds": "20,600",
			},
			want: "region: 'us-east-2'\nsnapshot:\n  interval: 3601s\n  retention: 9002.5s\nsync-interval: 5s\nsocket:\n  enabled: true\n  path: '<root>/var/run/litestream.sock'\n  permissions: 0600\nretention:\n  enabled: true\nl0-retention-check-interval: 60s\nlevels:\n  - interval: 20s\n  - interval: 600s\ndbs:\n  - path: '<root>/var/opt/ikigenba/crm/state/crm.db'\n    replica:\n      url: 's3://ikigenba.dev/sbx/crm/'\n      force-path-style: true\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, store := compactionFixture(t, test.periods)
			writeService(t, root, "crm", "[database]\nengine = \"sqlite\"\npath = \"state/crm.db\"\n")
			if changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store); err != nil || !changed {
				t.Fatalf("Regenerate() = %v, %v, want true, nil", changed, err)
			}
			want := strings.ReplaceAll(test.want, "<root>", filepath.ToSlash(root))
			if got := readLitestream(t, root); got != want {
				t.Fatalf("litestream.yml =\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestRegenerateCompactionPeriods(t *testing.T) {
	// R-AT54-2JBV R-AUD0-GB2K
	const (
		defaultPrune = "l0-retention-check-interval: 300s\n"
		defaultMerge = "levels:\n  - interval: 300s\n  - interval: 1800s\n  - interval: 10800s\n"
	)
	for _, test := range []struct {
		name  string
		prune *string
		merge *string
		want  string
	}{
		{name: "both absent", want: defaultPrune + defaultMerge},
		{name: "both empty", prune: stringPointer(""), merge: stringPointer(""), want: defaultPrune + defaultMerge},
		{name: "prune alone", prune: stringPointer("0060"), want: "l0-retention-check-interval: 60s\n" + defaultMerge},
		{name: "merge alone", merge: stringPointer("0060,0600"), want: defaultPrune + "levels:\n  - interval: 60s\n  - interval: 600s\n"},
		{name: "smallest", prune: stringPointer("1"), merge: stringPointer("1"), want: "l0-retention-check-interval: 1s\nlevels:\n  - interval: 1s\n"},
		{name: "largest", prune: stringPointer("9223372036"), merge: stringPointer("9223372036"), want: "l0-retention-check-interval: 9223372036s\nlevels:\n  - interval: 9223372036s\n"},
		{
			name: "eight levels", merge: stringPointer("1,2,3,4,5,6,7,8"),
			want: defaultPrune + "levels:\n  - interval: 1s\n  - interval: 2s\n  - interval: 3s\n  - interval: 4s\n  - interval: 5s\n  - interval: 6s\n  - interval: 7s\n  - interval: 8s\n",
		},
	} {
		for _, database := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/database=%v", test.name, database), func(t *testing.T) {
				periods := map[string]string{}
				if test.prune != nil {
					periods["backup.service_wal_prune_seconds"] = *test.prune
				}
				if test.merge != nil {
					periods["backup.service_wal_merge_seconds"] = *test.merge
				}
				root, store := compactionFixture(t, periods)
				if database {
					writeService(t, root, "crm", "[database]\nengine = \"sqlite\"\npath = \"state/crm.db\"\n")
				}
				if changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store); err != nil || !changed {
					t.Fatalf("Regenerate() = %v, %v, want true, nil", changed, err)
				}
				if got := readLitestream(t, root); !strings.Contains(got, "\n"+test.want+"dbs:") {
					t.Fatalf("litestream.yml = %q; want %q before dbs", got, test.want)
				}
			})
		}
	}
}

func TestRegenerateRejectsCompactionPeriods(t *testing.T) {
	// R-AUD0-GB2K
	either := []string{"0", "-1", "+1", "1.5", "300s", "9223372037", "18446744073709551616", " 300", "1_0"}
	for key, values := range map[string][]string{
		"backup.service_wal_prune_seconds": append([]string{"300,1800"}, either...),
		"backup.service_wal_merge_seconds": append([]string{
			"300,", ",300", "300,,1800", "300, 1800", "300,300", "1800,300", "0,300", "1,2,3,4,5,6,7,8,9", "300,9223372037", ",",
		}, either...),
	} {
		for _, value := range values {
			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s=%s/existing=%v", key, value, existing), func(t *testing.T) {
					root, store := compactionFixture(t, map[string]string{key: value})
					file := filepath.Join(root, "etc/litestream.yml")
					if existing {
						if err := os.WriteFile(file, []byte("old configuration\n"), 0o600); err != nil {
							t.Fatal(err)
						}
					}
					changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
					if err == nil || changed || !strings.Contains(err.Error(), key) {
						t.Fatalf("Regenerate() = %v, %v, want false and error naming %s", changed, err, key)
					}
					if !existing {
						if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("litestream.yml was created: %v", err)
						}
						return
					}
					if got := readLitestream(t, root); got != "old configuration\n" {
						t.Fatalf("configuration changed to %q", got)
					}
				})
			}
		}
	}
}

func TestRegenerateIsDeterministicAndNoOpWhenIdentical(t *testing.T) {
	// R-JT0B-9654
	root, store := regenerationFixture(t)
	manifest := "app = \"notes\"\n[database]\nengine = \"sqlite\"\npath = \"state/notes.db\"\n"
	writeService(t, root, "notes", manifest)
	if changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store); err != nil || !changed {
		t.Fatalf("first Regenerate() = %v, %v", changed, err)
	}
	before := readLitestream(t, root)
	writeService(t, root, "notes", strings.Replace(manifest, "app = \"notes\"\n", "app = \"notes\"\ndefault = true\n", 1))
	changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
	if err != nil || changed {
		t.Fatalf("second Regenerate() = %v, %v, want false, nil", changed, err)
	}
	if after := readLitestream(t, root); after != before {
		t.Fatalf("no-op changed bytes: before %q, after %q", before, after)
	}
}

func TestRegenerateRejectsInvalidConfigurationWithoutChangingFile(t *testing.T) {
	// R-RR46-VI3R
	tests := []struct {
		key   string
		value string
	}{
		{"backup.service_db_seconds", "-1"},
		{"backup.service_db_seconds", "+1"},
		{"backup.service_db_seconds", "1.5"},
		{"backup.service_wal_seconds", "abc"},
		{"backup.service_wal_seconds", "9223372037"},
		{"backup.service_wal_seconds", "18446744073709551616"},
		{"backup.s3_uri", "relative/path"},
		{"backup.s3_uri", "s3:///missing-bucket/"},
		{"backup.s3_uri", "s3://:80/path"},
		{"backup.s3_uri", "s3://user@:80/path"},
		{"backup.s3_uri", "s3://bucket/good/../bad/"},
		{"backup.s3_uri", "s3://bucket/path?query=yes"},
		{"backup.s3_uri", "s3://bucket/path#fragment"},
	}
	for _, test := range tests {
		t.Run(test.key+"="+test.value, func(t *testing.T) {
			root, store := regenerationFixture(t)
			writeService(t, root, "notes", "[database]\nengine = \"sqlite\"\npath = \"state/notes.db\"\n")
			old := []byte("old configuration\n")
			if err := os.WriteFile(filepath.Join(root, "etc/litestream.yml"), old, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := store.Set(test.key, test.value); err != nil {
				t.Fatal(err)
			}
			changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
			if err == nil || changed || !strings.Contains(err.Error(), test.key) {
				t.Fatalf("Regenerate() = %v, %v, want false and error naming %s", changed, err, test.key)
			}
			if got := readLitestream(t, root); got != string(old) {
				t.Fatalf("configuration changed to %q", got)
			}
		})
	}
}

func TestRegenerateAcceptsBucketWithUserinfoOrPort(t *testing.T) {
	// R-RR46-VI3R
	for _, prefix := range []string{
		"s3://user@bucket/path/",
		"s3://bucket:80/path/",
		"s3://user@bucket:80/path/",
	} {
		t.Run(prefix, func(t *testing.T) {
			root, store := regenerationFixture(t)
			if err := store.Set("backup.s3_uri", prefix); err != nil {
				t.Fatal(err)
			}
			writeService(t, root, "notes", "[database]\nengine = \"sqlite\"\npath = \"state/notes.db\"\n")

			changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
			if err != nil || !changed {
				t.Fatalf("Regenerate() = %v, %v, want true, nil", changed, err)
			}
			want := "region: 'us-west-2'\n" +
				"snapshot:\n  interval: 3600s\n  retention: 9000s\n" +
				"sync-interval: 5s\n" +
				"socket:\n  enabled: true\n  path: '" + filepath.ToSlash(filepath.Join(root, "var/run/litestream.sock")) + "'\n  permissions: 0600\n" +
				"retention:\n  enabled: true\n" +
				defaultCompaction +
				"dbs:\n" +
				"  - path: '" + filepath.ToSlash(filepath.Join(root, "var/opt/ikigenba/notes/state/notes.db")) + "'\n" +
				"    replica:\n      url: '" + prefix + "notes/'\n      force-path-style: true\n"
			if got := readLitestream(t, root); got != want {
				t.Fatalf("litestream.yml = %q, want %q", got, want)
			}
		})
	}
}

func TestRegenerateAcceptsPeriodLimitAndSafeDatabaseOnlyName(t *testing.T) {
	// R-D0O4-CTXV R-1A4E-92DE
	root, store := regenerationFixture(t)
	for _, key := range []string{"backup.service_db_seconds", "backup.service_wal_seconds"} {
		if err := store.Set(key, "9223372036"); err != nil {
			t.Fatal(err)
		}
	}
	writeService(t, root, "bad_name", "[database]\nengine = \"sqlite\"\npath = \"state/app.db\"\n")
	changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
	if err != nil || !changed {
		t.Fatalf("Regenerate() = %v, %v, want true, nil", changed, err)
	}
	configuration := readLitestream(t, root)
	// Retention for a database period this large is outside its contract.
	for _, want := range []string{
		"region: 'us-west-2'\n",
		"snapshot:\n  interval: 9223372036s\n",
		"sync-interval: 9223372036s\n",
		"socket:\n  enabled: true\n  path: '" + filepath.ToSlash(filepath.Join(root, "var/run/litestream.sock")) + "'\n  permissions: 0600\n",
		"dbs:\n" +
			"  - path: '" + filepath.ToSlash(filepath.Join(root, "var/opt/ikigenba/bad_name/state/app.db")) + "'\n" +
			"    replica:\n      url: 's3://backups/hosts/example/bad_name/'\n      force-path-style: true\n",
	} {
		if !strings.Contains(configuration, want) {
			t.Fatalf("litestream.yml = %q; missing %q", configuration, want)
		}
	}
}

func TestRegenerateRejectsReservedDatabaseService(t *testing.T) {
	// R-1A4E-92DE
	for _, name := range []string{"host", "deploy", "snapshots", "seed"} {
		t.Run(name, func(t *testing.T) {
			root, store := regenerationFixture(t)
			writeService(t, root, name, "[database]\nengine = \"sqlite\"\npath = \"state/app.db\"\n")
			old := "old\n"
			if err := os.WriteFile(filepath.Join(root, "etc/litestream.yml"), []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
			changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
			if err == nil || changed || !strings.Contains(err.Error(), name) {
				t.Fatalf("Regenerate() = %v, %v, want error naming %q", changed, err, name)
			}
			if got := readLitestream(t, root); got != old {
				t.Fatalf("configuration changed to %q", got)
			}
		})
	}
}

func TestRegenerateReportsDiscoveryAndManifestFailures(t *testing.T) {
	// R-HLWS-EFZW
	t.Run("discovery", func(t *testing.T) {
		storeRoot, store := regenerationFixture(t)
		missing := filepath.Join(storeRoot, "missing")
		changed, err := backup.Regenerate(context.Background(), host.Env{Root: missing}, store)
		if err == nil || changed || !strings.Contains(err.Error(), "discover") {
			t.Fatalf("Regenerate() = %v, %v", changed, err)
		}
	})
	t.Run("manifest", func(t *testing.T) {
		root, store := regenerationFixture(t)
		writeService(t, root, "broken", "[database\n")
		old := "old\n"
		if err := os.WriteFile(filepath.Join(root, "etc/litestream.yml"), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
		if err == nil || changed || !strings.Contains(err.Error(), "broken") {
			t.Fatalf("Regenerate() = %v, %v, want error naming broken", changed, err)
		}
		if got := readLitestream(t, root); got != old {
			t.Fatalf("configuration changed to %q", got)
		}
	})
}

func TestRegenerateReturnsContextAndConfigurationIOFailures(t *testing.T) {
	// R-JU87-MXVT
	t.Run("cancelled", func(t *testing.T) {
		root, store := regenerationFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		changed, err := backup.Regenerate(ctx, host.Env{Root: root, Execute: func(context.Context, host.Command) (host.Result, error) {
			panic("Regenerate controlled a unit")
		}}, store)
		if !errors.Is(err, context.Canceled) || changed {
			t.Fatalf("Regenerate() = %v, %v, want false, context.Canceled", changed, err)
		}
		if _, statErr := os.Stat(filepath.Join(root, "etc/litestream.yml")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("litestream configuration exists after cancellation: %v", statErr)
		}
	})
	t.Run("configuration read", func(t *testing.T) {
		root, store := regenerationFixture(t)
		configPath := filepath.Join(root, "etc/ikigenba/config.json")
		if err := os.WriteFile(configPath, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
		if err == nil || changed || !strings.Contains(err.Error(), "read aws.region") {
			t.Fatalf("Regenerate() = %v, %v", changed, err)
		}
	})
	t.Run("configuration write", func(t *testing.T) {
		root, store := regenerationFixture(t)
		filesystem, err := os.OpenRoot(root)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = filesystem.Close() }()
		if err := filesystem.Chmod("etc", 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cleanupRoot, openErr := os.OpenRoot(root)
			if openErr == nil {
				_ = cleanupRoot.Chmod("etc", 0o700)
				_ = cleanupRoot.Close()
			}
		})
		changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
		if err == nil || changed || !strings.Contains(err.Error(), "write /etc/litestream.yml") {
			t.Fatalf("Regenerate() = %v, %v", changed, err)
		}
		if _, statErr := filesystem.Stat("etc/litestream.yml"); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("failed write created target: %v", statErr)
		}
	})
}

func TestRegenerateDoesNotTouchDatabaseOrExecuteCommands(t *testing.T) {
	// R-JU87-MXVT
	root, store := regenerationFixture(t)
	writeService(t, root, "notes", "[database]\nengine = \"sqlite\"\npath = \"state/notes.db\"\n")
	database := filepath.Join(root, "var/opt/ikigenba/notes/state/notes.db")
	if err := os.MkdirAll(filepath.Dir(database), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(database, []byte("database marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := host.Env{Root: root, Execute: func(context.Context, host.Command) (host.Result, error) {
		panic("Regenerate controlled systemd")
	}}
	if _, err := backup.Regenerate(context.Background(), env, store); err != nil {
		t.Fatal(err)
	}
	filesystem, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = filesystem.Close() }()
	data, err := filesystem.ReadFile("var/opt/ikigenba/notes/state/notes.db")
	if err != nil || string(data) != "database marker" {
		t.Fatalf("database = %q, %v; want unchanged marker", data, err)
	}
	entries, err := os.ReadDir(filepath.Dir(database))
	if err != nil || len(entries) != 1 || entries[0].Name() != "notes.db" {
		t.Fatalf("database directory = %v, %v; want only notes.db", entries, err)
	}
}

func regenerationFixture(t *testing.T) (string, config.Store) {
	t.Helper()
	root := t.TempDir()
	store := config.Store{Root: root}
	values := map[string]string{
		"aws.region":                 "us-west-2",
		"backup.s3_uri":              "s3://backups/hosts/example/",
		"backup.service_db_seconds":  "3600",
		"backup.service_wal_seconds": "5",
	}
	for key, value := range values {
		if err := store.Set(key, value); err != nil {
			t.Fatalf("Set(%q): %v", key, err)
		}
	}
	return root, store
}

func writeService(t *testing.T, root, name, manifest string) {
	t.Helper()
	directory := filepath.Join(root, "opt", name, "etc")
	if err := os.MkdirAll(filepath.Join(root, "opt", name, "state"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(directory, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "manifest.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readLitestream(t *testing.T, root string) string {
	t.Helper()
	filesystem, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = filesystem.Close() }()
	data, err := filesystem.ReadFile("etc/litestream.yml")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// R-HLWS-EFZW
func TestRegeneratePreservesPublicationOnExactFirstManifestRejection(t *testing.T) {
	for _, manifest := range []string{"[resources]\nio_weight = 50\n", "[resources]\nunknown = 1\n", "app = [\n"} {
		for _, existing := range []bool{false, true} {
			t.Run(manifest, func(t *testing.T) {
				root, store := regenerationFixture(t)
				writeService(t, root, "repos", manifest)
				writeService(t, root, "zeta", "app = [\n")
				file := filepath.Join(root, "etc/litestream.yml")
				if existing {
					if err := os.WriteFile(file, []byte("previous"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				_, parseErr := apps.ParseManifest([]byte(manifest))
				if parseErr == nil {
					t.Fatal("fixture parsed")
				}
				want := "repos: etc/manifest.toml: " + parseErr.Error()
				changed, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store)
				if changed || err == nil || err.Error() != want {
					t.Fatalf("Regenerate = %v, %v; want false, %q", changed, err, want)
				}
				info, statErr := os.Stat(file)
				if !existing {
					if !os.IsNotExist(statErr) {
						t.Fatalf("publication created: %v", statErr)
					}
					return
				}
				if statErr != nil || info.Mode().Perm() != 0o600 || readLitestream(t, root) != "previous" {
					t.Fatalf("publication changed: %v, %v", info, statErr)
				}
			})
		}
	}
}

func TestRegenerateServicesUsesSuppliedServices(t *testing.T) {
	// R-GQJK-DQKP R-GRRG-RIBE
	root, store := regenerationFixture(t)
	writeService(t, root, "unrelated", "invalid TOML!")
	services := []apps.Service{
		{Name: "zeta", Manifest: &apps.Manifest{Database: &apps.Database{Engine: "sqlite", Path: "state/z.db"}}},
		{Name: "data-only"},
		{Name: "alpha", Manifest: &apps.Manifest{Database: &apps.Database{Engine: "sqlite", Path: "state/a.db"}}},
	}
	changed, err := backup.RegenerateServices(context.Background(), host.Env{Root: root}, store, services)
	if err != nil || !changed {
		t.Fatalf("RegenerateServices = %v, %v", changed, err)
	}
	contents := readLitestream(t, root)
	alpha := filepath.ToSlash(filepath.Join(root, "var/opt/ikigenba/alpha/state/a.db"))
	zeta := filepath.ToSlash(filepath.Join(root, "var/opt/ikigenba/zeta/state/z.db"))
	if !strings.Contains(contents, alpha) || strings.Index(contents, zeta) < strings.Index(contents, alpha) || strings.Contains(contents, "data-only") || strings.Contains(contents, "unrelated") {
		t.Fatalf("configuration = %s", contents)
	}
	if services[0].Name != "zeta" {
		t.Fatal("caller services reordered")
	}
	if changed, err := backup.RegenerateServices(context.Background(), host.Env{Root: root}, store, services); err != nil || changed {
		t.Fatalf("repeat = %v, %v", changed, err)
	}
	// Empty supplied services stay empty even when discovery would fail.
	if _, err := backup.RegenerateServices(context.Background(), host.Env{Root: root}, store, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(readLitestream(t, root), "dbs: []\n") {
		t.Fatal("empty services did not generate empty dbs")
	}
}

func TestRegenerateServicesMatchesDiscoveredServices(t *testing.T) {
	// R-GRRG-RIBE
	root, store := regenerationFixture(t)
	writeService(t, root, "notes", "app = \"notes\"\n[database]\nengine = \"sqlite\"\npath = \"state/notes.db\"\n")
	services, err := apps.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Regenerate(context.Background(), host.Env{Root: root}, store); err != nil {
		t.Fatal(err)
	}
	if changed, err := backup.RegenerateServices(context.Background(), host.Env{Root: root}, store, services); err != nil || changed {
		t.Fatalf("supplied result differs: %v, %v", changed, err)
	}
}
