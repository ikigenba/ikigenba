package backup_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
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
	replicaZeroObject  = "s3://ikigenba.dev/sbx/crm/0000/0000000000000007-0000000000000007.ltx"
	replicaSource      = "s3://ikigenba.dev/sbx/crm/0009/0000000000000001-000000000000000a.ltx"
	replicaDestination = "s3://ikigenba.dev/sbx/crm/0000/000000000000000a-000000000000000a.ltx"
	replicaArchive     = "s3://ikigenba.dev/sbx/crm/2026-06-01T00:00:00Z.tar.zst"
	replicaFrom        = "s3://ikigenba.dev/sbx/snapshots/crm/2026-07-01T00:00:00Z.tar.zst"
	replicaURL         = "s3://ikigenba.dev/sbx/crm/?region=us-east-2"
	replicaListCommand = "litestream ltx -level all -json " + replicaURL
	replicaDamaged     = "crm: the replica is damaged: level 0 is newer than the snapshot above it"
)

var replicaLayouts = []string{"per app", "released", "fresh"}

type replicaMode struct {
	name string
	at   string
	from string
}

// replicaModes are the forms of a restore, with a moment on either side of
// the fixture's snapshot.
var replicaModes = []replicaMode{
	{name: "newest"},
	{name: "at before the snapshot", at: "2026-07-28T02:00:03Z"},
	{name: "at after the snapshot", at: "2026-08-01T00:00:00Z"},
	{name: "from", from: replicaFrom},
}

func (mode replicaMode) moment(t *testing.T) *time.Time {
	t.Helper()
	if mode.at == "" {
		return nil
	}
	return restoreIntegrationTime(t, mode.at)
}

// ltxFile is an LTX file made at a time in milliseconds since the Unix epoch.
// Every header byte that does not say so would spoil a time read from it.
func ltxFile(t *testing.T, made int64) []byte {
	t.Helper()
	header := bytes.Repeat([]byte{0xa5}, 100)
	copy(header, "LTX1")
	if _, err := binary.Encode(header[32:40], binary.BigEndian, made); err != nil {
		t.Fatal(err)
	}
	return header
}

func ltxFileMade(t *testing.T, made string) []byte {
	t.Helper()
	return ltxFile(t, restoreIntegrationTime(t, made).UnixMilli())
}

// replicaReads is what a restore fetches when both of its listings are the
// fixture's: the two headers for each, and the object it restores from.
func replicaReads(object string) []string {
	return []string{replicaZeroObject, replicaSource, object, replicaZeroObject, replicaSource}
}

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
	// relisting, when set, answers every listing after a restore's first.
	relisting *string
	listings  int
	manifest  string
	active    map[string]bool
	mu        sync.Mutex
	events    []string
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
	h.manifest = directory + "/etc/manifest.toml"
	writeFile(t, root, h.manifest, "app = \"crm\"\n[database]\nengine = \"sqlite\"\npath = \"state/crm.db\"\n", 0o600)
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
			replicaArchive:    hostRestoreArchive(t, restoreMember{name: "state/value", data: []byte("restored")}),
			replicaFrom:       hostRestoreArchive(t, restoreMember{name: "state/value", data: []byte("restored")}, restoreMember{name: "state/crm.db", data: database}),
			replicaZeroObject: ltxFileMade(t, "2026-07-28T01:50:00Z"),
			replicaSource:     ltxFileMade(t, "2026-07-28T02:00:04Z"),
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
	if command.Name == "litestream" && command.Args[0] == "ltx" {
		h.listings++
	}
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
			if h.listings > 1 && h.relisting != nil {
				return host.Result{Stdout: []byte(*h.relisting)}, nil
			}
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
	h.events, h.listings = nil, 0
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

// assertSourceRefusal checks a restore refused by its first look at the
// replica: it ran the one listing, after the dry run of a moment, and nothing
// else, and left the whole host as before.
func (h *replicaHost) assertSourceRefusal(mode replicaMode, report backup.RestoreReport, err error, before []string) {
	h.t.Helper()
	var failure *backup.RestoreError
	if !errors.As(err, &failure) || failure.Service != "crm" || failure.Stage != "source" || len(failure.Stopped) != 0 {
		h.t.Fatalf("Restore() error = %#v, want stage source with nothing stopped", err)
	}
	if len(report.Steps) != 1 || report.Steps[0].Name != "source" || report.Steps[0].Detail != "" || report.Steps[0].Err == nil {
		h.t.Fatalf("report = %+v", report.Steps)
	}
	want := []string{replicaListCommand}
	if mode.at != "" {
		want = []string{"litestream restore -config <file> -dry-run -timestamp " + mode.at + " " + h.database(), replicaListCommand}
	}
	if !reflect.DeepEqual(h.events, want) {
		h.t.Fatalf("commands = %v, want %v", h.events, want)
	}
	if containsString(h.client.got, replicaArchive) || containsString(h.client.got, replicaFrom) || len(h.client.copies) != 0 || h.client.puts != 0 || len(h.client.parameters) != 0 {
		h.t.Fatalf("cloud effects after refusal: %+v", h.client)
	}
	for _, reader := range h.client.readers {
		if !reader.closed {
			h.t.Fatal("refusal left an object open")
		}
	}
	if after := fileTreeSnapshot(h.t, h.root); !reflect.DeepEqual(before, after) {
		h.t.Fatalf("refusal changed files:\nbefore %v\nafter %v", before, after)
	}
	if _, err := os.Lstat(filepath.Join(h.root, "run/opsctl/restore/crm.active")); !errors.Is(err, os.ErrNotExist) {
		h.t.Fatalf("activation marker: %v", err)
	}
}

// declareSecret makes a restore that gets as far as its secrets read one.
func (h *replicaHost) declareSecret() {
	h.t.Helper()
	h.client.secrets = map[string]string{"TOKEN": "value"}
	writeFile(h.t, h.root, h.manifest, "app = \"crm\"\nsecrets = [\"TOKEN\"]\n[database]\nengine = \"sqlite\"\npath = \"state/crm.db\"\n", 0o600)
}

func TestRestoreRepairsLevelZeroBeforeTouchingTheService(t *testing.T) {
	// R-FFLY-KIGF R-FI1R-C1XT R-FD65-SYZ1 R-FO59-8WNA R-FT0U-RZM2 R-FQL2-0G4O
	stopDetails := map[string]string{
		"per app":  "ikigenba-crm.socket, ikigenba-crm.service, litestream.service",
		"released": "ikigenba-crm.socket, ikigenba-crm.service, litestream.service",
		"fresh":    "litestream.service",
	}
	for _, layout := range replicaLayouts {
		for _, prefix := range []string{"s3://ikigenba.dev/sbx", "s3://ikigenba.dev/sbx/"} {
			for _, mode := range replicaModes {
				t.Run(layout+" "+prefix+" "+mode.name, func(t *testing.T) {
					h := newReplicaHost(t, layout)
					if err := h.store.Set("backup.s3_uri", prefix); err != nil {
						t.Fatal(err)
					}
					before := h.serviceFiles()
					untouched := func(when string, running bool) {
						if h.active["litestream.service"] != running || !reflect.DeepEqual(before, h.serviceFiles()) {
							t.Fatalf("%s: litestream active %v or service files changed", when, h.active["litestream.service"])
						}
					}
					h.intercept = func(command host.Command) (host.Result, error, bool) {
						if command.Name == "litestream" && command.Args[0] == "ltx" {
							untouched("listing", h.listings == 1)
							if h.listings == 1 && len(h.client.got) != 0 {
								t.Fatalf("fetched before the first listing: %v", h.client.got)
							}
						}
						return host.Result{}, nil, false
					}
					h.client.copyHook = func() { untouched("copy", false) }
					report, err := h.restore(context.Background(), mode.moment(t), mode.from)
					if err != nil || len(report.Steps) != 7 {
						t.Fatalf("Restore() = %+v, %v", report, err)
					}
					if want := (backup.RestoreStep{Name: "stop", Detail: stopDetails[layout]}); report.Steps[2] != want {
						t.Fatalf("stop step = %+v, want %+v", report.Steps[2], want)
					}
					if !reflect.DeepEqual(h.client.copies, [][2]string{{replicaSource, replicaDestination}}) || h.client.puts != 0 {
						t.Fatalf("copies = %v, puts = %d", h.client.copies, h.client.puts)
					}
					object := replicaArchive
					if mode.from != "" {
						object = mode.from
					}
					if !reflect.DeepEqual(h.client.got, replicaReads(object)) || mode.from != "" && len(h.client.listed) != 0 {
						t.Fatalf("fetched %v, listed %v", h.client.got, h.client.listed)
					}
					first := 0
					if mode.at != "" {
						first = 1 // the dry run comes before
					}
					var listings []int
					for i, event := range h.events {
						if strings.HasPrefix(event, "litestream ltx") {
							listings = append(listings, i)
						}
					}
					if len(listings) != 2 || listings[0] != first || h.events[first] != replicaListCommand || h.events[listings[1]] != replicaListCommand || h.events[listings[1]-1] != "systemctl stop litestream.service" {
						t.Fatalf("listings at %v of %v", listings, h.events)
					}
				})
			}
		}
	}
}

func TestRestoreCopiesOnlyWhenLevelZeroFallsShort(t *testing.T) {
	// R-FFLY-KIGF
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
			h.client.bodies["s3://ikigenba.dev/sbx/crm/0000/0000000000000009-0000000000000099.ltx"] = ltxFileMade(t, "2026-07-28T01:00:00Z")
			h.client.bodies["s3://ikigenba.dev/sbx/crm/0009/0000000000000001-00000000000000a0.ltx"] = ltxFileMade(t, "2026-07-28T01:00:00Z")
			if report, err := h.restore(context.Background(), nil, test.from); err != nil {
				t.Fatalf("Restore() = %+v, %v", report, err)
			}
			if !reflect.DeepEqual(h.client.copies, test.want) {
				t.Fatalf("copies = %v, want %v", h.client.copies, test.want)
			}
		})
	}
}

func TestRestoreCopiesByTheListingAfterTheStop(t *testing.T) {
	// R-FFLY-KIGF R-FLPG-HD5W
	const laterSnapshot = `{"level":9,"min_txid":"0000000000000001","max_txid":"000000000000000b","size":4894,"timestamp":"2026-07-28T02:30:00Z"}`
	repaired := [][2]string{{replicaSource, replicaDestination}}
	behind := replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot)
	for _, test := range []struct {
		name, first, second, newest string
		want                        [][2]string
	}{
		{name: "newer snapshot", first: behind, second: replicaListing(replicaLevelZero, replicaSnapshot, laterSnapshot), newest: "2026-07-28T02:30:00Z", want: [][2]string{{
			"s3://ikigenba.dev/sbx/crm/0009/0000000000000001-000000000000000b.ltx",
			"s3://ikigenba.dev/sbx/crm/0000/000000000000000b-000000000000000b.ltx",
		}}},
		{name: "level 0 caught up", first: behind, second: replicaListing(replicaLevelZero, replicaCopied, replicaSnapshot), newest: "2026-07-28T02:00:04Z"},
		{name: "level 0 fell behind", first: replicaListing(replicaLevelZero), second: behind, newest: "2026-07-28T02:00:01Z", want: repaired},
		{name: "snapshot came", first: replicaListing(replicaLevelZero, replicaLevelOne), second: behind, newest: "2026-07-28T02:00:01Z", want: repaired},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newReplicaHost(t, "per app")
			h.client.bodies["s3://ikigenba.dev/sbx/crm/0009/0000000000000001-000000000000000b.ltx"] = ltxFileMade(t, "2026-07-28T02:30:00Z")
			h.listing, h.relisting = test.first, &test.second
			report, err := h.restore(context.Background(), nil, "")
			if err != nil || h.listings != 2 || !reflect.DeepEqual(h.client.copies, test.want) {
				t.Fatalf("Restore() = %+v, %v; %d listings, copies %v, want %v", report, err, h.listings, h.client.copies, test.want)
			}
			if want := "/var/opt/ikigenba/crm/state/crm.db, newest " + test.newest; report.Steps[4].Detail != want {
				t.Fatalf("db detail = %q, want %q", report.Steps[4].Detail, want)
			}
		})
	}
}

func TestRestoreRunAgainAfterTheCopyCopiesNothing(t *testing.T) {
	// R-FFLY-KIGF R-FLPG-HD5W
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
	// R-FGTU-YA74 R-FD65-SYZ1
	entry := func(level, minimum, maximum, timestamp string) string {
		return "[{\"level\":" + level + ",\"min_txid\":\"" + minimum + "\",\"max_txid\":\"" + maximum + "\",\"size\":1,\"timestamp\":\"" + timestamp + "\"}]"
	}
	const id, stamp = "0000000000000001", "2026-07-28T02:00:04Z"
	levelTwo := strings.Replace(replicaLevelOne, `"level":1`, `"level":2`, 1)
	copyFailure := errors.New("copy denied")
	objectFailure := errors.New("object denied")
	behind := replicaListing(replicaLevelZero, replicaLevelOne, replicaSnapshot)
	start := errors.New("litestream cannot start")
	for _, test := range []struct {
		name, listing string
		result        *host.Result
		startErr      error
		copyErr       error
		want          string
		objectErr     error
		body          []byte
		command       bool
		copies        int
	}{
		{name: "level 1 only", listing: replicaListing(replicaLevelZero, replicaLevelOne), want: "crm: the replica's newest changes are at level 1 only; level 0 cannot be repaired from it"},
		{name: "lowest of several levels", listing: replicaListing(levelTwo, replicaLevelOne, replicaLevelZero), want: "crm: the replica's newest changes are at level 1 only; level 0 cannot be repaired from it"},
		{name: "older snapshot", listing: replicaListing(strings.ReplaceAll(replicaSnapshot, "0a", "06"), levelTwo), want: "crm: the replica's newest changes are at level 2 only; level 0 cannot be repaired from it"},
		{name: "cannot start", startErr: start, command: true},
		{name: "nonzero exit", result: &host.Result{ExitCode: 1, Stderr: []byte("denied\n")}, command: true},
		{name: "unreadable header", listing: behind, objectErr: objectFailure},
		{name: "short header", listing: behind, body: ltxFile(t, 0)[:39]},
		{name: "not an LTX file", listing: behind, body: bytes.Repeat([]byte("x"), 100)},
		{name: "copy", listing: behind, copyErr: copyFailure, copies: 1},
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
			// Nothing is wrong yet at the first listing.
			h.listing, h.relisting = replicaListing(replicaLevelZero), &test.listing
			h.client.copyErr = test.copyErr
			if test.body != nil {
				h.client.bodies[replicaZeroObject] = test.body
			}
			h.client.getHook = func(uri string) (io.ReadCloser, error, bool) {
				return nil, test.objectErr, test.objectErr != nil && uri == replicaZeroObject
			}
			h.intercept = func(host.Command) (host.Result, error, bool) {
				if h.listings < 2 {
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
			if h.listings != 2 {
				t.Fatalf("listed %d times: %v", h.listings, h.events)
			}
			if test.objectErr != nil && !errors.Is(err, test.objectErr) || test.copyErr != nil && !errors.Is(err, test.copyErr) || test.startErr != nil && !errors.Is(err, test.startErr) {
				t.Fatalf("error %v lost its cause", err)
			}
			if len(h.client.copies) != test.copies {
				t.Fatalf("copies = %v", h.client.copies)
			}
		})
	}
}

func TestRestoreReplicaFailureNamesOnlyUnitsItStopped(t *testing.T) {
	// R-FGTU-YA74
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

func TestRestoreRefusesADamagedReplicaBeforeChangingAnything(t *testing.T) {
	// R-FI1R-C1XT R-FD65-SYZ1
	for _, layout := range replicaLayouts {
		for _, mode := range replicaModes {
			t.Run(layout+" "+mode.name, func(t *testing.T) {
				h := newReplicaHost(t, layout)
				h.declareSecret()
				h.client.bodies[replicaZeroObject] = ltxFileMade(t, "2026-07-28T03:10:00Z")
				before := fileTreeSnapshot(t, h.root)
				report, err := h.restore(context.Background(), mode.moment(t), mode.from)
				h.assertSourceRefusal(mode, report, err, before)
				if got := report.Steps[0].Err.Error(); got != replicaDamaged {
					t.Fatalf("cause = %q, want %q", got, replicaDamaged)
				}
			})
		}
	}
}

func TestRestoreRefusesAReplicaItCannotJudge(t *testing.T) {
	// R-FI1R-C1XT
	start := errors.New("litestream cannot start")
	denied := errors.New("object denied")
	for _, test := range []struct {
		name    string
		listing string
		result  *host.Result
		err     error
		// object answers a GetObject of the level 0 file, then of the level 9 file.
		object  func() (io.ReadCloser, error)
		command bool
	}{
		{name: "cannot start", result: &host.Result{}, err: start, command: true},
		{name: "nonzero exit", result: &host.Result{ExitCode: 1, Stderr: []byte("denied\n")}, command: true},
		{name: "no output", result: &host.Result{}},
		{name: "not JSON", listing: "level 9"},
		{name: "null", listing: "null"},
		{name: "object", listing: "{}"},
		{name: "missing fields", listing: `[{"timestamp":"2026-07-28T02:00:04Z"}]`},
		{name: "fetch error", err: denied, object: func() (io.ReadCloser, error) { return nil, denied }},
		{name: "missing object", err: cloud.ErrNotFound, object: func() (io.ReadCloser, error) { return nil, cloud.ErrNotFound }},
		{name: "reader error", err: denied, object: func() (io.ReadCloser, error) {
			return io.NopCloser(io.MultiReader(bytes.NewReader(ltxFile(t, 0)[:39]), iotest.ErrReader(denied))), nil
		}},
		{name: "empty object", object: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("")), nil }},
		{name: "short object", object: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(ltxFile(t, 0)[:39])), nil }},
		{name: "wrong magic", object: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(append([]byte("LTX2"), ltxFile(t, 0)[4:]...))), nil
		}},
	} {
		objects := []string{""}
		if test.object != nil {
			objects = []string{replicaZeroObject, replicaSource}
		}
		for _, object := range objects {
			for _, mode := range replicaModes {
				t.Run(test.name+" "+filepath.Base(object)+" "+mode.name, func(t *testing.T) {
					h := newReplicaHost(t, "per app")
					h.declareSecret()
					if test.listing != "" {
						h.listing = test.listing
					}
					h.intercept = func(command host.Command) (host.Result, error, bool) {
						if test.result == nil || command.Name != "litestream" || command.Args[0] != "ltx" {
							return host.Result{}, nil, false
						}
						return *test.result, test.err, true
					}
					h.client.getHook = func(uri string) (io.ReadCloser, error, bool) {
						if test.object == nil || uri != object {
							return nil, nil, false
						}
						reader, err := test.object()
						return reader, err, true
					}
					before := fileTreeSnapshot(t, h.root)
					report, err := h.restore(context.Background(), mode.moment(t), mode.from)
					h.assertSourceRefusal(mode, report, err, before)
					var commandErr *host.CommandError
					if errors.As(err, &commandErr) != test.command || test.err != nil && !errors.Is(err, test.err) {
						t.Fatalf("cause = %#v, want command error %v and %v", report.Steps[0].Err, test.command, test.err)
					}
				})
			}
		}
	}
}

func TestRestoreListsNoReplicaWithoutADatabase(t *testing.T) {
	// R-FI1R-C1XT
	for _, layout := range replicaLayouts {
		for _, mode := range replicaModes {
			t.Run(layout+" "+mode.name, func(t *testing.T) {
				h := newReplicaHost(t, layout)
				writeFile(t, h.root, h.manifest, "app = \"crm\"\n", 0o600)
				report, err := h.restore(context.Background(), mode.moment(t), mode.from)
				if err != nil || len(h.litestreamCommands()) != 0 || len(h.client.got) != 1 {
					t.Fatalf("Restore() = %+v, %v; events %v, fetched %v", report, err, h.events, h.client.got)
				}
			})
		}
	}
}

func TestRestoreRefusesDamageSeenOnlyAfterTheStop(t *testing.T) {
	// R-FVGN-JJ3G R-FGTU-YA74 R-FD65-SYZ1
	const (
		shipped       = `{"level":0,"min_txid":"0000000000000008","max_txid":"0000000000000008","size":431,"timestamp":"2026-07-28T03:10:00Z"}`
		shippedObject = "s3://ikigenba.dev/sbx/crm/0000/0000000000000008-0000000000000008.ltx"
	)
	for _, layout := range replicaLayouts {
		for _, mode := range replicaModes {
			t.Run(layout+" "+mode.name, func(t *testing.T) {
				h := newReplicaHost(t, layout)
				// Litestream ships one more change as it stops.
				second := replicaListing(replicaLevelZero, shipped, replicaLevelOne, replicaSnapshot)
				h.relisting = &second
				h.client.bodies[shippedObject] = ltxFileMade(t, "2026-07-28T03:10:00Z")
				before := h.serviceFiles()
				report, err := h.restore(context.Background(), mode.moment(t), mode.from)
				stopped := []string{"ikigenba-crm.socket", "ikigenba-crm.service", "litestream.service"}
				if layout == "fresh" {
					stopped = stopped[2:]
				}
				h.assertReplicaRefusal(report, err, before, stopped)
				if got := report.Steps[2].Err.Error(); got != replicaDamaged || h.listings != 2 || len(h.client.copies) != 0 {
					t.Fatalf("cause = %q, want %q; %d listings, copies %v", got, replicaDamaged, h.listings, h.client.copies)
				}
			})
		}
	}
}

// countedObject records how much of a long object a restore reads.
type countedObject struct {
	io.Reader
	read   int
	closed bool
}

func (object *countedObject) Read(p []byte) (int, error) {
	n, err := object.Reader.Read(p)
	object.read += n
	return n, err
}

func (object *countedObject) Close() error {
	object.closed = true
	return nil
}

func TestRestoreJudgesDamageByWhenFilesWereMade(t *testing.T) {
	// R-FU8R-5RCR
	type replicaFile struct {
		level            int
		minimum, maximum uint64
		made             int64
		shipped          string
	}
	at := func(value string) int64 { return restoreIntegrationTime(t, value).UnixMilli() }
	const early, late = "2026-07-28T01:50:00Z", "2026-07-28T03:10:00Z"
	const levelOneOnly = "crm: the replica's newest changes are at level 1 only; level 0 cannot be repaired from it"
	snapshotMade := at("2026-07-28T02:00:04Z")
	snapshot := replicaFile{level: 9, minimum: 1, maximum: 10, made: snapshotMade}
	const zeroRead, snapshotRead = "0000/0000000000000007-0000000000000007", "0009/0000000000000001-000000000000000a"
	both := []string{zeroRead, snapshotRead}
	for _, test := range []struct {
		name  string
		files []replicaFile
		want  string   // why the restore fails, if it does
		reads []string // the headers read for each listing
	}{
		{name: "made later", files: []replicaFile{{0, 7, 7, at(late), late}, snapshot}, want: replicaDamaged, reads: both},
		{name: "made later by a millisecond, shipped before", files: []replicaFile{{0, 7, 7, snapshotMade + 1, early}, snapshot}, want: replicaDamaged, reads: both},
		{name: "made at the same time, shipped later", files: []replicaFile{{0, 7, 7, snapshotMade, late}, snapshot}, reads: both},
		{name: "made earlier, shipped later", files: []replicaFile{{0, 7, 7, at(early), late}, snapshot}, reads: both},
		{name: "lower number made later", files: []replicaFile{{0, 2, 2, at(late), late}, {0, 7, 7, at(early), early}, snapshot}, reads: both},
		{name: "highest number made later, lower earlier", files: []replicaFile{{0, 2, 2, at(early), early}, {0, 7, 7, at(late), late}, snapshot}, want: replicaDamaged, reads: both},
		{
			name:  "hexadecimal numbers",
			files: []replicaFile{{0, 0x99, 0x99, at(early), early}, {0, 0x9a, 0x9a, at(late), late}, {9, 1, 0xa0, snapshotMade, ""}},
			want:  replicaDamaged, reads: []string{"0000/000000000000009a-000000000000009a", "0009/0000000000000001-00000000000000a0"},
		},
		{
			name:  "unsigned numbers",
			files: []replicaFile{{0, 1<<63 - 1, 1<<63 - 1, at(early), early}, {0, 1 << 63, 1 << 63, at(late), late}, {9, 1, 1<<64 - 1, snapshotMade, ""}},
			want:  replicaDamaged, reads: []string{"0000/8000000000000000-8000000000000000", "0009/0000000000000001-ffffffffffffffff"},
		},
		{name: "older snapshot below", files: []replicaFile{{0, 7, 7, at(early), early}, {9, 1, 6, at(early) - 1, ""}, snapshot}, reads: both},
		{name: "level 1 made later", files: []replicaFile{{0, 7, 7, at(early), early}, {1, 8, 10, at(late), late}, snapshot}, reads: both},
		{name: "times before 1970", files: []replicaFile{{0, 7, 7, -1, early}, {9, 1, 10, 0, ""}}, reads: both},
		{name: "later than a time before 1970", files: []replicaFile{{0, 7, 7, 1, early}, {9, 1, 10, -1, ""}}, want: replicaDamaged, reads: both},
		{name: "no level 0 file", files: []replicaFile{snapshot}},
		{name: "level 0 holds the highest number", files: []replicaFile{{0, 7, 7, at(late), late}, {0, 10, 10, at(late), late}, snapshot}},
		{name: "level 0 beyond the snapshot", files: []replicaFile{{0, 11, 11, at(late), late}, snapshot}},
		{name: "highest number at level 1 only", files: []replicaFile{{0, 7, 7, at(late), late}, {1, 8, 11, at(late), late}, snapshot}, want: levelOneOnly},
		{name: "empty replica", want: "no snapshot under the prefix"},
	} {
		for _, reversed := range []bool{false, true} {
			t.Run(fmt.Sprint(test.name, " reversed ", reversed), func(t *testing.T) {
				h := newReplicaHost(t, "per app")
				files := slices.Clone(test.files)
				if reversed {
					slices.Reverse(files)
				}
				var entries []string
				made := map[string]int64{}
				for _, file := range files {
					shipped := file.shipped
					if shipped == "" {
						shipped = "2026-07-28T02:00:04Z"
					}
					entries = append(entries, fmt.Sprintf(`{"level":%d,"min_txid":"%016x","max_txid":"%016x","size":412,"timestamp":"%s"}`, file.level, file.minimum, file.maximum, shipped))
					made[fmt.Sprintf("s3://ikigenba.dev/sbx/crm/%04d/%016x-%016x.ltx", file.level, file.minimum, file.maximum)] = file.made
				}
				h.listing = replicaListing(entries...)
				var reads []string
				var objects []*countedObject
				h.client.getHook = func(uri string) (io.ReadCloser, error, bool) {
					if !strings.HasSuffix(uri, ".ltx") {
						return nil, nil, false
					}
					when, ok := made[uri]
					if !ok {
						return nil, cloud.ErrNotFound, true
					}
					object := &countedObject{Reader: io.MultiReader(bytes.NewReader(ltxFile(t, when)), io.LimitReader(serviceZeroReader{}, 1<<20))}
					reads = append(reads, strings.TrimSuffix(strings.TrimPrefix(uri, "s3://ikigenba.dev/sbx/crm/"), ".ltx"))
					objects = append(objects, object)
					return object, nil, true
				}
				report, err := h.restore(context.Background(), nil, "")
				last := report.Steps[len(report.Steps)-1]
				if (err != nil) != (test.want != "") || err != nil && last.Err.Error() != test.want {
					t.Fatalf("Restore() = %+v, %v, want %q", report, err, test.want)
				}
				listings, wantReads := 2, slices.Repeat(test.reads, 2)
				if test.want == replicaDamaged {
					listings, wantReads = 1, test.reads
				}
				if h.listings != listings || !slices.Equal(slices.Sorted(slices.Values(reads)), slices.Sorted(slices.Values(wantReads))) {
					t.Fatalf("%d listings and headers read %v, want %d and %v", h.listings, reads, listings, wantReads)
				}
				for i, object := range objects {
					if object.read > 4096 || !object.closed {
						t.Fatalf("%s: read %d bytes, closed %v", reads[i], object.read, object.closed)
					}
				}
			})
		}
	}
}

func TestRestoreAtAsksTheReplicaBeforeFetching(t *testing.T) {
	// R-FKHK-3LF7 R-FD65-SYZ1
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
				if err != nil || dryRuns != 1 || h.events[1] != replicaListCommand || !reflect.DeepEqual(h.client.got, replicaReads(replicaArchive)) {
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
	// R-FKHK-3LF7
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
	// R-FLPG-HD5W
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
	// R-FLPG-HD5W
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
	// R-FMXC-V4WL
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
