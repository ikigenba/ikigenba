package backup_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/backup"
	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
	"github.com/ikigenba/ikigenba/opsctl/internal/release"
)

const (
	replicaLevelZero   = `{"level":0,"min_txid":"0000000000000007","max_txid":"0000000000000007","size":412,"timestamp":"2026-07-28T01:50:00Z"}`
	replicaLevelOne    = `{"level":1,"min_txid":"0000000000000008","max_txid":"000000000000000a","size":958,"timestamp":"2026-07-28T02:00:01Z"}`
	replicaSnapshot    = `{"level":9,"min_txid":"0000000000000001","max_txid":"000000000000000a","size":4894,"timestamp":"2026-07-28T02:00:04Z"}`
	replicaCopied      = `{"level":0,"min_txid":"000000000000000a","max_txid":"000000000000000a","size":4894,"timestamp":"2026-07-28T03:00:00Z"}`
	replicaDamage      = `{"level":0,"min_txid":"0000000000000002","max_txid":"0000000000000002","size":431,"timestamp":"2026-07-28T03:10:00Z"}`
	replicaSource      = "s3://ikigenba.dev/sbx/crm/0009/0000000000000001-000000000000000a.ltx"
	replicaDestination = "s3://ikigenba.dev/sbx/crm/0000/000000000000000a-000000000000000a.ltx"
	replicaArchive     = "s3://ikigenba.dev/sbx/crm/2026-06-01T00:00:00Z.tar.zst"
	replicaFrom        = "s3://ikigenba.dev/sbx/snapshots/crm/2026-07-01T00:00:00Z.tar.zst"
	replicaURL         = "s3://ikigenba.dev/sbx/crm/?region=us-east-2"
	replicaListCommand = "litestream ltx -level all -json " + replicaURL
)

func replicaListing(files ...string) string { return "[" + strings.Join(files, ",") + "]" }

// replicaHost is a host whose service crm, declaring a database, already has
// data, with every unit active unless a test says otherwise.
type replicaHost struct {
	t       *testing.T
	root    string
	store   config.Store
	client  *snapshotRestoreCloud
	own     *release.Release
	listing string
	active  map[string]bool
	mu      sync.Mutex
	events  []string
	// intercept may answer a command in place of the host.
	intercept func(host.Command) (host.Result, error, bool)
}

func newReplicaHost(t *testing.T, layout string) *replicaHost {
	t.Helper()
	root := t.TempDir()
	store := restoreConfiguredStore(t, root)
	if err := store.Set("backup.s3_uri", "s3://ikigenba.dev/sbx/"); err != nil {
		t.Fatal(err)
	}
	h := &replicaHost{t: t, root: root, store: store, listing: replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot)}
	directory := "opt/crm"
	if layout != "per app" {
		own := restoreReleaseFixture(t, root, layout == "released", false)
		h.own = &own
		directory = "opt/ikigenba/releases/" + own.SHA + "/crm"
	}
	writeFile(t, root, directory+"/bin/crm", "binary", 0o700)
	writeFile(t, root, directory+"/etc/manifest.toml", "app = \"crm\"\n[database]\nengine = \"sqlite\"\npath = \"state/crm.db\"\n", 0o600)
	writeFile(t, root, "etc/opt/ikigenba/crm/env", "OLD=value\n", 0o600)
	writeFile(t, root, "etc/litestream.yml", "prior configuration\n", 0o600)
	writeFile(t, root, "var/opt/ikigenba/crm/state/crm.db", "live database", 0o600)
	writeFile(t, root, "var/opt/ikigenba/crm/state/.crm.db-litestream/ltx/0/file", "live metadata", 0o600)
	h.active = map[string]bool{"litestream.service": true, "ikigenba-crm.socket": layout != "fresh", "ikigenba-crm.service": layout != "fresh"}
	database := make([]byte, 512)
	copy(database, "SQLite format 3\x00")
	database[18], database[19] = 1, 1
	h.client = &snapshotRestoreCloud{restoreCloud: &restoreCloud{
		objects: []cloud.Object{{URI: replicaArchive}},
		bodies: map[string][]byte{
			replicaArchive: hostRestoreArchive(t, restoreMember{name: "state/value", data: []byte("restored")}),
			replicaFrom:    hostRestoreArchive(t, restoreMember{name: "state/value", data: []byte("restored")}, restoreMember{name: "state/crm.db", data: database}),
			replicaSource:  []byte("snapshot"),
		},
	}}
	return h
}

func (h *replicaHost) database() string {
	return filepath.Join(h.root, "var/opt/ikigenba/crm/state/crm.db")
}

func (h *replicaHost) execute(_ context.Context, command host.Command) (host.Result, error) {
	h.mu.Lock()
	h.events = append(h.events, restoreCommandText(command))
	h.mu.Unlock()
	if h.intercept != nil {
		if result, err, ok := h.intercept(command); ok {
			return result, err
		}
	}
	switch command.Name {
	case "systemctl":
		unit := command.Args[len(command.Args)-1]
		if command.Args[0] == "show" {
			state := "inactive"
			if h.active[unit] {
				state = "active"
			}
			return host.Result{Stdout: []byte("LoadState=loaded\nUnitFileState=enabled\nActiveState=" + state + "\n")}, nil
		}
		h.active[unit] = command.Args[0] == "start"
		return host.Result{}, nil
	case "litestream":
		if command.Args[0] == "ltx" {
			return host.Result{Stdout: []byte(h.listing)}, nil
		}
		if destination := restoreOutput(command.Args); destination != "" {
			writeRestoreSQLite(h.t, destination)
		}
		return host.Result{}, nil
	}
	return (&restoreStageExecutor{t: h.t, root: h.root}).execute(context.Background(), command)
}

func (h *replicaHost) restore(ctx context.Context, at *time.Time, from string) (backup.RestoreReport, error) {
	h.events = nil
	return backup.Restore(ctx, host.Env{Root: h.root, Execute: h.execute}, cloud.Env{Open: h.client.open}, h.store, "crm", at, from, h.own, func(context.Context) error { return nil })
}

// serviceFiles is everything a refused restore must leave as it was.
func (h *replicaHost) serviceFiles() []string {
	h.t.Helper()
	var files []string
	for _, name := range []string{"opt", "etc", "var/opt"} {
		files = append(files, fileTreeSnapshot(h.t, filepath.Join(h.root, name))...)
	}
	return files
}

func (h *replicaHost) litestreamCommands() []string {
	var commands []string
	for _, event := range h.events {
		if strings.HasPrefix(event, "litestream ") {
			commands = append(commands, event)
		}
	}
	return commands
}

func (h *replicaHost) assertReplicaRefusal(report backup.RestoreReport, err error, before []string, stopped []string) {
	h.t.Helper()
	var failure *backup.RestoreError
	if !errors.As(err, &failure) || failure.Service != "crm" || failure.Stage != "replica" || !reflect.DeepEqual(failure.Stopped, stopped) {
		h.t.Fatalf("Restore() error = %#v, want stage replica with %v stopped", err, stopped)
	}
	steps := report.Steps
	if len(steps) != 3 || steps[0].Name != "source" || steps[0].Err != nil || steps[1].Name != "secrets" || steps[1].Err != nil || steps[2].Name != "stop" || steps[2].Detail != "" || steps[2].Err == nil {
		h.t.Fatalf("report = %+v", steps)
	}
	if after := h.serviceFiles(); !reflect.DeepEqual(before, after) {
		h.t.Fatalf("refusal changed files:\nbefore %v\nafter %v", before, after)
	}
	if containsEventFragment(h.events, "systemctl start") {
		h.t.Fatalf("refusal started a unit: %v", h.events)
	}
}

func TestRestoreRepairsLevelZeroBeforeTouchingTheService(t *testing.T) {
	// R-7TOU-IXDE R-7SGY-55MP R-7NLC-M2NX
	late := restoreIntegrationTime(t, "2026-08-01T00:00:00Z")
	stopDetails := map[string]string{
		"per app":  "ikigenba-crm.socket, ikigenba-crm.service, litestream.service",
		"released": "ikigenba-crm.socket, ikigenba-crm.service, litestream.service",
		"fresh":    "litestream.service",
	}
	for _, layout := range []string{"per app", "released", "fresh"} {
		for _, prefix := range []string{"s3://ikigenba.dev/sbx", "s3://ikigenba.dev/sbx/"} {
			for _, mode := range []struct {
				name string
				at   *time.Time
				from string
			}{{name: "newest"}, {name: "at", at: late}, {name: "from", from: replicaFrom}} {
				t.Run(layout+" "+prefix+" "+mode.name, func(t *testing.T) {
					h := newReplicaHost(t, layout)
					if err := h.store.Set("backup.s3_uri", prefix); err != nil {
						t.Fatal(err)
					}
					before := h.serviceFiles()
					untouched := func(when string) {
						if h.active["litestream.service"] || !reflect.DeepEqual(before, h.serviceFiles()) {
							t.Fatalf("%s: litestream active %v or service files changed", when, h.active["litestream.service"])
						}
					}
					h.intercept = func(command host.Command) (host.Result, error, bool) {
						if command.Name == "litestream" && command.Args[0] == "ltx" {
							untouched("listing")
						}
						return host.Result{}, nil, false
					}
					h.client.copyHook = func() { untouched("copy") }
					report, err := h.restore(context.Background(), mode.at, mode.from)
					if err != nil || len(report.Steps) != 7 {
						t.Fatalf("Restore() = %+v, %v", report, err)
					}
					if want := (backup.RestoreStep{Name: "stop", Detail: stopDetails[layout]}); report.Steps[2] != want {
						t.Fatalf("stop step = %+v, want %+v", report.Steps[2], want)
					}
					if !reflect.DeepEqual(h.client.copies, [][2]string{{replicaSource, replicaDestination}}) || h.client.puts != 0 {
						t.Fatalf("copies = %v, puts = %d", h.client.copies, h.client.puts)
					}
					listings := 0
					for i, event := range h.events {
						if strings.HasPrefix(event, "litestream ltx") {
							listings++
							if event != replicaListCommand || h.events[i-1] != "systemctl stop litestream.service" {
								t.Fatalf("listing %q after %q", event, h.events[i-1])
							}
						}
					}
					if listings != 1 {
						t.Fatalf("listed %d times: %v", listings, h.events)
					}
				})
			}
		}
	}
}

func TestRestoreCopiesOnlyWhenLevelZeroFallsShort(t *testing.T) {
	// R-7TOU-IXDE
	const (
		zeroHigh     = `{"level":0,"min_txid":"8000000000000000","max_txid":"8000000000000000","size":1,"timestamp":"2026-07-28T01:00:00Z"}`
		snapshotLow  = `{"level":9,"min_txid":"0000000000000001","max_txid":"7fffffffffffffff","size":1,"timestamp":"2026-07-28T01:00:00Z"}`
		zeroNine     = `{"level":0,"min_txid":"0000000000000009","max_txid":"0000000000000099","size":1,"timestamp":"2026-07-28T01:00:00Z"}`
		snapshotLate = `{"level":9,"min_txid":"0000000000000001","max_txid":"00000000000000a0","size":1,"timestamp":"2026-07-28T01:00:00Z"}`
	)
	for _, test := range []struct {
		name, listing, from string
		want                [][2]string
	}{
		{name: "empty replica", listing: "[]", from: replicaFrom},
		{name: "level 0 already copied", listing: replicaListing(replicaLevelZero, replicaCopied, replicaLevelOne, replicaSnapshot)},
		{name: "level 0 ahead", listing: replicaListing(zeroHigh, snapshotLow)},
		{name: "level 0 alone", listing: replicaListing(replicaLevelZero)},
		{name: "no level 0", listing: replicaListing(replicaSnapshot), want: [][2]string{{replicaSource, replicaDestination}}},
		{name: "hexadecimal order", listing: replicaListing(zeroNine, snapshotLate), want: [][2]string{{
			"s3://ikigenba.dev/sbx/crm/0009/0000000000000001-00000000000000a0.ltx",
			"s3://ikigenba.dev/sbx/crm/0000/00000000000000a0-00000000000000a0.ltx",
		}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			h.listing = test.listing
			for _, copied := range test.want {
				h.client.bodies[copied[0]] = []byte("snapshot")
			}
			if report, err := h.restore(context.Background(), nil, test.from); err != nil {
				t.Fatalf("Restore() = %+v, %v", report, err)
			}
			if !reflect.DeepEqual(h.client.copies, test.want) {
				t.Fatalf("copies = %v, want %v", h.client.copies, test.want)
			}
		})
	}
}

func TestRestoreRunAgainAfterTheCopyCopiesNothing(t *testing.T) {
	// R-7TOU-IXDE R-7Q15-DM5B
	h := newReplicaHost(t, "per app")
	h.intercept = func(command host.Command) (host.Result, error, bool) {
		return host.Result{ExitCode: 1}, nil, command.Name == "getent"
	}
	report, err := h.restore(context.Background(), nil, "")
	if err == nil || len(report.Steps) != 4 || report.Steps[3].Name != "files" || len(h.client.copies) != 1 {
		t.Fatalf("interrupted Restore() = %+v, %v; copies %v", report, err, h.client.copies)
	}
	h.intercept = nil
	h.listing = replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot, replicaCopied)
	report, err = h.restore(context.Background(), nil, "")
	if err != nil || len(h.client.copies) != 1 {
		t.Fatalf("second Restore() = %+v, %v; copies %v", report, err, h.client.copies)
	}
	if want := "/var/opt/ikigenba/crm/state/crm.db, newest 2026-07-28T02:00:01Z"; report.Steps[4].Detail != want {
		t.Fatalf("db detail = %q, want %q", report.Steps[4].Detail, want)
	}
	for _, unit := range []string{"ikigenba-crm.socket", "ikigenba-crm.service", "litestream.service"} {
		if !h.active[unit] {
			t.Fatalf("%s was not started again", unit)
		}
	}
}

func TestRestoreReplicaFailuresLeaveTheServiceAlone(t *testing.T) {
	// R-7R91-RDW0 R-7SGY-55MP
	entry := func(level, minimum, maximum, timestamp string) string {
		return "[{\"level\":" + level + ",\"min_txid\":\"" + minimum + "\",\"max_txid\":\"" + maximum + "\",\"size\":1,\"timestamp\":\"" + timestamp + "\"}]"
	}
	const id, stamp = "0000000000000001", "2026-07-28T02:00:04Z"
	levelTwo := strings.Replace(replicaLevelOne, `"level":1`, `"level":2`, 1)
	copyFailure := errors.New("copy denied")
	start := errors.New("litestream cannot start")
	for _, test := range []struct {
		name, listing string
		result        *host.Result
		startErr      error
		copyErr       error
		want          string
		command       bool
		copies        int
	}{
		{name: "level 1 only", listing: replicaListing(replicaLevelZero, replicaLevelOne), want: "crm: the replica's newest changes are at level 1 only; level 0 cannot be repaired from it"},
		{name: "lowest of several levels", listing: replicaListing(levelTwo, replicaLevelOne, replicaLevelZero), want: "crm: the replica's newest changes are at level 1 only; level 0 cannot be repaired from it"},
		{name: "older snapshot", listing: replicaListing(strings.ReplaceAll(replicaSnapshot, "0a", "06"), levelTwo), want: "crm: the replica's newest changes are at level 2 only; level 0 cannot be repaired from it"},
		{name: "cannot start", startErr: start, command: true},
		{name: "nonzero exit", result: &host.Result{ExitCode: 1, Stderr: []byte("denied\n")}, command: true},
		{name: "copy", listing: replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot), copyErr: copyFailure, copies: 1},
		{name: "no output", listing: ""},
		{name: "not JSON", listing: "level 9"},
		{name: "null", listing: "null"},
		{name: "object", listing: "{}"},
		{name: "null entry", listing: "[null]"},
		{name: "missing fields", listing: `[{"timestamp":"2026-07-28T02:00:04Z"}]`},
		{name: "missing level", listing: strings.Replace(entry("9", id, id, stamp), `"level":9,`, "", 1)},
		{name: "missing timestamp", listing: strings.Replace(entry("9", id, id, stamp), `,"timestamp":"`+stamp+`"`, "", 1)},
		{name: "level above 9", listing: replicaListing(replicaCopied, strings.Trim(entry("10", id, id, stamp), "[]"))},
		{name: "negative level", listing: replicaListing(replicaCopied, strings.Trim(entry("-1", id, id, stamp), "[]"))},
		{name: "short maximum", listing: entry("9", id, "a", stamp)},
		{name: "short minimum", listing: entry("9", "1", id, stamp)},
		{name: "not hexadecimal", listing: entry("9", id, "000000000000000g", stamp)},
		{name: "signed", listing: entry("9", id, "+00000000000000a", stamp)},
		{name: "bad timestamp", listing: entry("9", id, id, "yesterday")},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			h.listing = test.listing
			h.client.copyErr = test.copyErr
			h.intercept = func(command host.Command) (host.Result, error, bool) {
				if command.Name != "litestream" {
					return host.Result{}, nil, false
				}
				if test.result != nil {
					return *test.result, nil, true
				}
				return host.Result{}, test.startErr, test.startErr != nil
			}
			before := h.serviceFiles()
			report, err := h.restore(context.Background(), nil, "")
			h.assertReplicaRefusal(report, err, before, []string{"ikigenba-crm.socket", "ikigenba-crm.service", "litestream.service"})
			if test.want != "" && report.Steps[2].Err.Error() != test.want {
				t.Fatalf("cause = %q, want %q", report.Steps[2].Err, test.want)
			}
			var commandErr *host.CommandError
			if errors.As(err, &commandErr) != test.command {
				t.Fatalf("command error in %v = %v, want %v", err, commandErr, test.command)
			}
			if test.copyErr != nil && !errors.Is(err, test.copyErr) || test.startErr != nil && !errors.Is(err, test.startErr) {
				t.Fatalf("error %v lost its cause", err)
			}
			if len(h.client.copies) != test.copies {
				t.Fatalf("copies = %v", h.client.copies)
			}
		})
	}
}

func TestRestoreReplicaFailureNamesOnlyUnitsItStopped(t *testing.T) {
	// R-7R91-RDW0
	const socket, service, litestream = "ikigenba-crm.socket", "ikigenba-crm.service", "litestream.service"
	for _, test := range []struct {
		name             string
		active           []string
		marker, disabled bool
		want             []string
	}{
		{name: "inactive app", active: []string{litestream}, want: []string{litestream}},
		{name: "litestream already stopped", active: []string{socket, service}, want: []string{socket, service}},
		{name: "stopped by an earlier restore", marker: true, want: []string{socket, service}},
		{name: "nothing was running"},
		{name: "disabled app", active: []string{socket, service}, marker: true, disabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			h.active = map[string]bool{}
			for _, unit := range test.active {
				h.active[unit] = true
			}
			if test.marker {
				writeFile(t, h.root, "run/opsctl/restore/crm.active", "", 0o600)
			}
			h.intercept = func(command host.Command) (host.Result, error, bool) {
				disabled := test.disabled && containsString(command.Args, "--property=UnitFileState")
				return host.Result{Stdout: []byte("LoadState=loaded\nUnitFileState=disabled\n")}, nil, disabled
			}
			h.listing = replicaListing(replicaLevelOne)
			before := h.serviceFiles()
			report, err := h.restore(context.Background(), nil, "")
			h.assertReplicaRefusal(report, err, before, test.want)
		})
	}
}

func TestRestoreRefusesReplicaWhoseLevelZeroIsNewer(t *testing.T) {
	// R-7UWQ-WP43
	const (
		plain = "crm: level 0 is newer than the snapshot above it; a plain restore may return old data"
		later = "crm: level 0 is newer than the snapshot above it; --at 2026-07-28T02:00:04Z or later may return old data"
	)
	damaged := replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot, replicaDamage)
	equal := replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot, strings.Replace(replicaDamage, "03:10:00Z", "02:00:04Z", 1))
	offset := strings.Replace(damaged, "2026-07-28T02:00:04Z", "2026-07-28T04:00:04.25+02:00", 1)
	for _, test := range []struct {
		name, listing, at, from, want string
	}{
		{name: "plain", listing: damaged, want: plain},
		{name: "at the snapshot", listing: damaged, at: "2026-07-28T02:00:04Z", want: later},
		{name: "after the snapshot", listing: damaged, at: "2026-08-01T00:00:00Z", want: later},
		{name: "same instant in another zone", listing: damaged, at: "2026-07-28T04:00:04+02:00", want: later},
		{name: "snapshot time in another zone", listing: offset, at: "2026-07-28T02:00:05Z", want: strings.Replace(later, "04Z", "04.25Z", 1)},
		{name: "before the snapshot", listing: damaged, at: "2026-07-28T02:00:03Z"},
		{name: "from a snapshot", listing: damaged, from: replicaFrom},
		{name: "equal timestamps", listing: equal},
		{name: "newer level 1", listing: replicaListing(replicaLevelZero, strings.Replace(replicaLevelOne, "02:00:01Z", "03:00:00Z", 1), replicaSnapshot)},
		{name: "equal timestamps at", listing: equal, at: "2026-08-01T00:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			h.listing = test.listing
			var at *time.Time
			if test.at != "" {
				at = restoreIntegrationTime(t, test.at)
			}
			before := h.serviceFiles()
			report, err := h.restore(context.Background(), at, test.from)
			if test.want == "" {
				if err != nil || !reflect.DeepEqual(h.client.copies, [][2]string{{replicaSource, replicaDestination}}) {
					t.Fatalf("Restore() = %+v, %v; copies %v", report, err, h.client.copies)
				}
				return
			}
			h.assertReplicaRefusal(report, err, before, []string{"ikigenba-crm.socket", "ikigenba-crm.service", "litestream.service"})
			if report.Steps[2].Err.Error() != test.want || len(h.client.copies) != 0 {
				t.Fatalf("cause = %q, want %q; copies %v", report.Steps[2].Err, test.want, h.client.copies)
			}
		})
	}
}

func TestRestoreAtAsksTheReplicaBeforeFetching(t *testing.T) {
	// R-7L5J-UJ6J R-7SGY-55MP
	const (
		moment = "2026-07-01T00:00:00Z"
		offset = "2026-07-01T02:00:00.5+02:00"
	)
	start := errors.New("litestream cannot start")
	for _, test := range []struct {
		name   string
		at     string
		result host.Result
		err    error
		want   string
	}{
		{name: "another zone", at: offset, result: host.Result{ExitCode: 1, Stderr: []byte("Error: no matching backup files available\n")}, want: "crm: no database backup at or before " + offset},
		{name: "reaches back"},
		{name: "no matching files", result: host.Result{ExitCode: 1, Stderr: []byte("Error: no matching backup files available\n")}, want: "crm: no database backup at or before " + moment},
		{name: "no backups", result: host.Result{ExitCode: 1, Stderr: []byte("Error: no backups found\n")}, want: "crm: no database backup at or before " + moment},
		{name: "other exit", result: host.Result{ExitCode: 1, Stderr: []byte("access denied\n")}},
		{name: "cannot start", err: start},
	} {
		t.Run(test.name, func(t *testing.T) {
			at := moment
			if test.at != "" {
				at = test.at
			}
			h := newReplicaHost(t, "per app")
			h.client.secrets = map[string]string{"TOKEN": "value"}
			writeFile(t, h.root, "opt/crm/etc/manifest.toml", "app = \"crm\"\nsecrets = [\"TOKEN\"]\n[database]\nengine = \"sqlite\"\npath = \"state/crm.db\"\n", 0o600)
			command := "litestream restore -config <file> -dry-run -timestamp " + at + " " + h.database()
			before := h.serviceFiles()
			h.intercept = func(got host.Command) (host.Result, error, bool) {
				if restoreCommandText(got) != command {
					return host.Result{}, nil, false
				}
				if len(h.client.listed) != 1 || len(h.client.got) != 0 || !reflect.DeepEqual(before, h.serviceFiles()) {
					t.Fatalf("dry run out of order: listed %v, fetched %v", h.client.listed, h.client.got)
				}
				return test.result, test.err, true
			}
			report, err := h.restore(context.Background(), restoreIntegrationTime(t, at), "")
			if h.events[0] != command {
				t.Fatalf("events = %v, want first %q", h.events, command)
			}
			if test.name == "reaches back" {
				dryRuns := 0
				for _, event := range h.events {
					if strings.Contains(event, "-dry-run") {
						dryRuns++
					}
				}
				if err != nil || dryRuns != 1 || len(h.client.got) != 1 {
					t.Fatalf("Restore() = %+v, %v; events %v", report, err, h.events)
				}
				return
			}
			var failure *backup.RestoreError
			if !errors.As(err, &failure) || failure.Stage != "source" || len(failure.Stopped) != 0 || len(report.Steps) != 1 || report.Steps[0].Name != "source" || report.Steps[0].Detail != "" || report.Steps[0].Err == nil {
				t.Fatalf("Restore() = %+v, %#v", report, err)
			}
			var commandErr *host.CommandError
			if test.want != "" && report.Steps[0].Err.Error() != test.want || test.want == "" && !errors.As(err, &commandErr) || !errors.Is(err, test.err) && test.err != nil {
				t.Fatalf("cause = %v, want %q", report.Steps[0].Err, test.want)
			}
			if len(h.events) != 1 || len(h.client.got) != 0 || len(h.client.copies) != 0 || len(h.client.parameters) != 0 || !reflect.DeepEqual(before, h.serviceFiles()) {
				t.Fatalf("effects after refusal: events %v, cloud %+v", h.events, h.client)
			}
			if _, err := os.Lstat(filepath.Join(h.root, "run/opsctl/restore/crm.active")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("activation marker: %v", err)
			}
		})
	}
}

func TestRestoreDryRunOnlyForAMomentOfADatabase(t *testing.T) {
	// R-7L5J-UJ6J
	moment := restoreIntegrationTime(t, "2026-07-01T00:00:00Z")
	early := restoreIntegrationTime(t, "2026-05-01T00:00:00Z")
	for _, test := range []struct {
		name     string
		at       *time.Time
		from     string
		manifest string
		want     string
	}{
		{name: "newest"},
		{name: "from", from: replicaFrom},
		{name: "no database", at: moment, manifest: "app = \"crm\"\n"},
		{name: "no file backup", at: early, want: "crm: no backup at or before 2026-05-01T00:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			if test.manifest != "" {
				writeFile(t, h.root, "opt/crm/etc/manifest.toml", test.manifest, 0o600)
			}
			report, err := h.restore(context.Background(), test.at, test.from)
			if test.want == "" && err != nil || test.want != "" && (len(report.Steps) != 1 || report.Steps[0].Err == nil || report.Steps[0].Err.Error() != test.want) {
				t.Fatalf("Restore() = %+v, %v", report, err)
			}
			if containsEventFragment(h.events, "-dry-run") {
				t.Fatalf("events = %v", h.events)
			}
		})
	}
}

func TestRestoreUsesAPrivateLitestreamConfiguration(t *testing.T) {
	// R-1HDB-6X3Z
	for _, test := range []struct {
		name, prefix, shared, fail string
		umask                      int
		cancel                     bool
	}{
		{name: "success", prefix: "s3://ikigenba.dev/sbx/", shared: "dbs: []\n"},
		{name: "prefix without slash", prefix: "s3://ikigenba.dev/sbx", shared: "dbs: []\n"},
		{name: "no shared configuration", prefix: "s3://ikigenba.dev/sbx/"},
		{name: "restrictive umask", prefix: "s3://ikigenba.dev/sbx/", umask: 0o777},
		{name: "dry run fails", prefix: "s3://ikigenba.dev/sbx/", fail: "-dry-run"},
		{name: "dry run canceled", prefix: "s3://ikigenba.dev/sbx/", fail: "-dry-run", cancel: true},
		{name: "restore fails", prefix: "s3://ikigenba.dev/sbx/", fail: "-o"},
		{name: "restore canceled", prefix: "s3://ikigenba.dev/sbx/", fail: "-o", cancel: true},
		{name: "later step fails", prefix: "s3://ikigenba.dev/sbx/", fail: "start"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			if err := h.store.Set("backup.s3_uri", test.prefix); err != nil {
				t.Fatal(err)
			}
			if test.shared != "" {
				writeFile(t, h.root, "etc/litestream.yml", test.shared, 0o600)
			} else if err := os.Remove(filepath.Join(h.root, "etc/litestream.yml")); err != nil {
				t.Fatal(err)
			}
			want := "region: 'us-east-2'\ndbs:\n  - path: '" + h.database() + "'\n    replica:\n      url: 's3://ikigenba.dev/sbx/crm/'\n      force-path-style: true\n"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var used []string
			h.intercept = func(command host.Command) (host.Result, error, bool) {
				if command.Name == "litestream" && command.Args[0] == "restore" {
					if command.Args[1] != "-config" || command.Args[len(command.Args)-1] != h.database() {
						t.Fatalf("command = %v", command.Args)
					}
					name, err := filepath.Rel(h.root, command.Args[2])
					if err != nil || !filepath.IsLocal(name) {
						t.Fatalf("configuration %q is outside the root", command.Args[2])
					}
					for _, directory := range []string{"opt/", "etc/", "var/opt/"} {
						if strings.HasPrefix(name, directory) {
							t.Fatalf("configuration at %q", name)
						}
					}
					info, err := os.Lstat(command.Args[2])
					if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
						t.Fatalf("configuration = %v, %v", info, err)
					}
					if got := string(readHostRestoreFile(t, h.root, name)); got != want {
						t.Fatalf("configuration = %q, want %q", got, want)
					}
					used = append(used, command.Args[2])
				}
				if test.fail == "" || !containsString(command.Args, test.fail) {
					return host.Result{}, nil, false
				}
				if test.cancel {
					cancel()
					return host.Result{}, ctx.Err(), true
				}
				return host.Result{ExitCode: 1}, nil, true
			}
			mask := syscall.Umask(test.umask)
			defer syscall.Umask(mask)
			report, err := h.restore(ctx, restoreIntegrationTime(t, "2026-07-28T02:00:00Z"), "")
			if (err != nil) != (test.fail != "") {
				t.Fatalf("Restore() = %+v, %v", report, err)
			}
			if test.cancel && !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled Restore() = %v", err)
			}
			wantUses := 2
			if test.fail == "-dry-run" {
				wantUses = 1
			}
			if len(used) != wantUses {
				t.Fatalf("configurations used = %v, want %d", used, wantUses)
			}
			for _, name := range used {
				if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("configuration %s remains: %v", name, err)
				}
			}
		})
	}
}

func TestRestoreConfigurationWriteFailuresFailTheirStep(t *testing.T) {
	// R-1HDB-6X3Z
	for _, step := range []string{"source", "db"} {
		t.Run(step, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			lock := func() {
				if err := serviceStreamChmod(h.root, ".", 0o500); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { _ = serviceStreamChmod(h.root, ".", 0o700) })
			if step == "source" {
				lock()
			} else {
				h.intercept = func(command host.Command) (host.Result, error, bool) {
					if command.Name == "getent" {
						lock()
					}
					return host.Result{}, nil, false
				}
			}
			report, err := h.restore(context.Background(), restoreIntegrationTime(t, "2026-07-28T02:00:00Z"), "")
			stage := map[string]string{"source": "source", "db": "litestream restore"}[step]
			var failure *backup.RestoreError
			if !errors.As(err, &failure) || failure.Stage != stage || !errors.Is(failure.Err, os.ErrPermission) {
				t.Fatalf("Restore() = %+v, %#v, want stage %q", report, err, stage)
			}
			if last := report.Steps[len(report.Steps)-1]; last.Name != step || last.Err == nil {
				t.Fatalf("report = %+v", report.Steps)
			}
			if containsEventFragment(h.events, " -o ") || step == "source" && len(h.events) != 0 {
				t.Fatalf("litestream ran without its configuration: %v", h.events)
			}
		})
	}
}

func TestRestoreRequiresTheRebuiltDatabase(t *testing.T) {
	// R-7Q15-DM5B
	for _, at := range []*time.Time{nil, restoreIntegrationTime(t, "2026-07-28T02:00:00Z")} {
		t.Run(fmt.Sprint(at != nil), func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			h.intercept = func(command host.Command) (host.Result, error, bool) {
				return host.Result{}, nil, command.Name == "litestream" && command.Args[0] == "restore"
			}
			report, err := h.restore(context.Background(), at, "")
			var failure *backup.RestoreError
			if !errors.As(err, &failure) || failure.Stage != "litestream restore" || !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Restore() error = %#v", err)
			}
			if len(report.Steps) != 5 || report.Steps[4].Name != "db" || report.Steps[4].Err == nil {
				t.Fatalf("report = %+v", report.Steps)
			}
		})
	}
}

func TestRestoreRebuildsDatabaseFromReplica(t *testing.T) {
	// R-7Q15-DM5B
	offset := strings.Replace(replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot), "2026-07-28T02:00:01Z", "2026-07-28T04:00:01.5+02:00", 1)
	merged := replicaListing(
		strings.Replace(replicaLevelZero, "01:50:00Z", "05:00:00Z", 1),
		strings.Replace(replicaCopied, "03:00:00Z", "04:00:00Z", 1), replicaSnapshot, replicaLevelOne)
	for _, test := range []struct {
		name, prefix, listing, at, detail string
	}{
		{name: "newest", prefix: "s3://ikigenba.dev/sbx/", detail: "newest 2026-07-28T02:00:01Z"},
		{name: "newest without slash", prefix: "s3://ikigenba.dev/sbx", detail: "newest 2026-07-28T02:00:01Z"},
		{name: "newest in UTC", prefix: "s3://ikigenba.dev/sbx/", listing: offset, detail: "newest 2026-07-28T02:00:01.5Z"},
		{name: "older number written later", prefix: "s3://ikigenba.dev/sbx/", listing: merged, detail: "newest 2026-07-28T02:00:01Z"},
		{name: "moment in the history", prefix: "s3://ikigenba.dev/sbx/", at: "2026-07-28T01:55:00.123Z", detail: "at 2026-07-28T01:55:00.123Z"},
		{name: "moment after every file", prefix: "s3://ikigenba.dev/sbx", at: "2026-12-01T00:00:00+01:00", detail: "at 2026-12-01T00:00:00+01:00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			if err := h.store.Set("backup.s3_uri", test.prefix); err != nil {
				t.Fatal(err)
			}
			if test.listing != "" {
				h.listing = test.listing
			}
			want := "litestream restore -o " + h.database() + " " + replicaURL
			var at *time.Time
			if test.at != "" {
				at = restoreIntegrationTime(t, test.at)
				want = "litestream restore -config <file> -timestamp " + test.at + " -o " + h.database() + " " + h.database()
			}
			h.intercept = func(command host.Command) (host.Result, error, bool) {
				if restoreOutput(command.Args) != "" && command.Name == "litestream" {
					if got := string(readHostRestoreFile(t, h.root, "var/opt/ikigenba/crm/state/value")); got != "restored" {
						t.Fatalf("database rebuilt before files: %q", got)
					}
				}
				return host.Result{}, nil, false
			}
			report, err := h.restore(context.Background(), at, "")
			if err != nil || len(report.Steps) != 7 {
				t.Fatalf("Restore() = %+v, %v", report, err)
			}
			if got := (backup.RestoreStep{Name: "db", Detail: "/var/opt/ikigenba/crm/state/crm.db, " + test.detail}); report.Steps[4] != got {
				t.Fatalf("db step = %+v, want %+v", report.Steps[4], got)
			}
			rebuilds := 0
			for _, command := range h.litestreamCommands() {
				if strings.Contains(command, " -o ") {
					rebuilds++
					if command != want {
						t.Fatalf("command = %q, want %q", command, want)
					}
				}
			}
			if rebuilds != 1 {
				t.Fatalf("rebuilt %d times: %v", rebuilds, h.events)
			}
		})
	}
}

func TestRestoreWithoutDatabaseHistoryStopsAtDatabase(t *testing.T) {
	// R-7OT8-ZUEM
	const moment = "2026-07-28T02:00:00Z"
	for _, test := range []struct {
		name, listing, stderr string
		at                    bool
	}{
		{name: "empty listing", listing: "[]"},
		{name: "no matching files", stderr: "Error: no matching backup files available\n"},
		{name: "no backups", stderr: "Error: no backups found\n"},
		{name: "moment without matching files", at: true, stderr: "Error: no matching backup files available\n"},
		{name: "moment without backups", at: true, listing: "[]", stderr: "Error: no backups found\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			if test.listing != "" {
				h.listing = test.listing
			}
			h.intercept = func(command host.Command) (host.Result, error, bool) {
				if command.Name == "litestream" && restoreOutput(command.Args) != "" && test.stderr != "" {
					return host.Result{ExitCode: 1, Stderr: []byte(test.stderr)}, nil, true
				}
				return host.Result{}, nil, false
			}
			cause := "no snapshot under the prefix"
			var at *time.Time
			if test.at {
				at = restoreIntegrationTime(t, moment)
				cause = "crm: no database backup at or before " + moment
			}
			report, err := h.restore(context.Background(), at, "")
			var failure *backup.RestoreError
			if !errors.As(err, &failure) || failure.Service != "crm" || failure.Stage != "litestream restore" || failure.Err.Error() != cause {
				t.Fatalf("Restore() error = %#v, want cause %q", err, cause)
			}
			var steps []string
			for _, step := range report.Steps {
				steps = append(steps, fmt.Sprint(step.Name, " ", step.Err))
			}
			if want := []string{"source <nil>", "secrets <nil>", "stop <nil>", "files <nil>", "db " + cause}; !reflect.DeepEqual(steps, want) || report.Steps[4].Detail != "" {
				t.Fatalf("steps = %v, want %v", steps, want)
			}
			if _, err := os.Lstat(h.database()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("database present: %v", err)
			}
			for unit, active := range h.active {
				if active {
					t.Fatalf("%s is running", unit)
				}
			}
			if containsEventFragment(h.events, "systemctl start") || string(readHostRestoreFile(t, h.root, "etc/litestream.yml")) != "prior configuration\n" || string(readHostRestoreFile(t, h.root, "var/opt/ikigenba/crm/state/value")) != "restored" {
				t.Fatalf("effects after failure: %v", h.events)
			}
		})
	}
}
