package backup_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/backup"
	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
)

const writtenArchive = "2026-09-16T12:34:56Z.tar.zst"

var _ func(context.Context, cloud.Env, config.Store, string, string) error = backup.CleanArchives

func TestCleanArchivesAPI(t *testing.T) {
	// R-7802-RO0X R-797Z-5FRM
	const age time.Duration = backup.ArchiveAge
	if age != 720*time.Hour {
		t.Fatalf("ArchiveAge = %v", age)
	}
	client := &archiveCloud{t: t}
	if err := backup.CleanArchives(t.Context(), client.env(), configuredFileStore(t, t.TempDir()), "crm", writtenArchive); err != nil {
		t.Fatal(err)
	}

	// The context reaches both the listing and each deletion.
	const key = "host/crm/2026-01-02T03:04:05Z.tar.zst"
	for page, want := range map[int]string{-1: "s3://bucket/host/crm/: context canceled", 0: archiveURI(key) + ": context canceled"} {
		ctx, cancel := context.WithCancel(t.Context())
		client := &archiveCloud{t: t, keys: []string{key}, pageSize: 1, onPage: func(int) error {
			cancel()
			return nil
		}}
		if page < 0 {
			cancel()
		}
		err := backup.CleanArchives(ctx, client.env(), configuredFileStore(t, t.TempDir()), "crm", writtenArchive)
		cancel()
		if !errors.Is(err, context.Canceled) || err.Error() != want || len(client.keys) != 1 {
			t.Errorf("canceled clean-up = %v, want %q; left %q", err, want, client.keys)
		}
	}
}

func TestCleanArchivesRecognizesOnlyExactArchiveNames(t *testing.T) {
	// R-7AFV-J7IB
	const everywhere, hostOnly, nowhere = "everywhere", "host only", "nowhere"
	for name, where := range map[string]string{
		"2026-01-02T03:04:05Z.tar.zst":                   everywhere,
		"2026-01-02T03:04:05.5Z.tar.zst":                 everywhere,
		"2026-01-02T03:04:05.123456789Z.tar.zst":         everywhere,
		"2026-01-02T03:04:05Z.accounts.tar.zst":          hostOnly,
		"2026-01-02T03:04:05.5Z.accounts.tar.zst":        hostOnly,
		"2026-01-02T03:04:05+00:00.tar.zst":              nowhere,
		"2026-01-02T04:04:05+01:00.tar.zst":              nowhere,
		"2026-01-02T03:04:05.50Z.tar.zst":                nowhere,
		"2026-01-02T03:04:05.0Z.tar.zst":                 nowhere,
		"2026-01-02T03:04:05,5Z.tar.zst":                 nowhere,
		"2026-01-02T03:04:05.1234567891Z.tar.zst":        nowhere,
		"2026-01-02T3:04:05Z.tar.zst":                    nowhere,
		"2026-01-02t03:04:05z.tar.zst":                   nowhere,
		"2026-01-02T03%3A04%3A05Z.tar.zst":               nowhere,
		"2026-02-30T03:04:05Z.tar.zst":                   nowhere,
		"2026-01-02.tar.zst":                             nowhere,
		"2026-01-02T03:04:05Z":                           nowhere,
		"2026-01-02T03:04:05Z.tar":                       nowhere,
		"2026-01-02T03:04:05Z.zst":                       nowhere,
		"2026-01-02T03:04:05Z.TAR.ZST":                   nowhere,
		"2026-01-02T03:04:05Z.tar.zst.part":              nowhere,
		"2026-01-02T03:04:05Z.tar.zst.tar.zst":           nowhere,
		"2026-01-02T03:04:05Z.Accounts.tar.zst":          nowhere,
		"2026-01-02T03:04:05Z.accounts.accounts.tar.zst": nowhere,
		"2026-01-02T03:04:05+00:00.accounts.tar.zst":     nowhere,
		"old-2026-01-02T03:04:05Z.tar.zst":               nowhere,
		".tar.zst":                                       nowhere,
		".accounts.tar.zst":                              nowhere,
		"0000000000000001-0000000000000002.ltx":          nowhere,
	} {
		for _, directory := range []string{"crm", "snapshots/crm", "host"} {
			want := where == everywhere || where == hostOnly && directory == "host"
			store := configuredFileStore(t, t.TempDir())

			client := &archiveCloud{t: t}
			if err := backup.CleanArchives(t.Context(), client.env(), store, directory, name); (err == nil) != want {
				t.Errorf("%s: %q written: error = %v, want an archive name: %v", directory, name, err, want)
			}

			key := "host/" + directory + "/" + name
			client = &archiveCloud{t: t, keys: []string{key}}
			if err := backup.CleanArchives(t.Context(), client.env(), store, directory, writtenArchive); err != nil {
				t.Fatal(err)
			}
			if deleted := len(client.keys) == 0; deleted != want {
				t.Errorf("%s: %q listed: deleted = %v, want %v", directory, name, deleted, want)
			}
		}
	}
}

func TestCleanArchivesValidatesBeforeOpeningTheCloud(t *testing.T) {
	// R-7BNR-WZ90
	unopened := cloud.Env{Open: func(context.Context, string) (cloud.Client, error) {
		t.Error("opened cloud storage before validation")
		return nil, errors.New("unexpected cloud access")
	}}
	t.Run("configuration as Files", func(t *testing.T) {
		corrupt := config.Store{Root: t.TempDir()}
		if err := os.MkdirAll(filepath.Join(corrupt.Root, "etc/ikigenba"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(corrupt.Root, "etc/ikigenba/config.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		settings := func(values map[string]string) config.Store {
			store := config.Store{Root: t.TempDir()}
			for key, value := range values {
				if err := store.Set(key, value); err != nil {
					t.Fatal(err)
				}
			}
			return store
		}
		for _, test := range []struct {
			name  string
			store config.Store
			want  string
		}{
			{"neither", settings(nil), "backup.s3_uri not set"},
			{"no prefix", settings(map[string]string{"aws.region": "us-east-2"}), "backup.s3_uri not set"},
			{"empty prefix", settings(map[string]string{"aws.region": "us-east-2", "backup.s3_uri": ""}), "backup.s3_uri not set"},
			{"no region", settings(map[string]string{"backup.s3_uri": "s3://bucket/host/"}), "aws.region not set"},
			{"empty region", settings(map[string]string{"aws.region": "", "backup.s3_uri": "s3://bucket/host/"}), "aws.region not set"},
			{"malformed prefix", settings(map[string]string{"aws.region": "us-east-2", "backup.s3_uri": "s3://bucket/good/../escape/"}), ""},
			{"not s3", settings(map[string]string{"aws.region": "us-east-2", "backup.s3_uri": "https://bucket/host/"}), ""},
			{"unreadable", corrupt, ""},
		} {
			_, filesErr := backup.Files(t.Context(), host.Env{Root: test.store.Root}, unopened, test.store, "")
			err := backup.CleanArchives(t.Context(), unopened, test.store, "crm", writtenArchive)
			if filesErr == nil || err == nil || err.Error() != filesErr.Error() || test.want != "" && err.Error() != test.want {
				t.Errorf("%s: CleanArchives = %v, Files = %v, want %q", test.name, err, filesErr, test.want)
			}
		}
	})

	store := configuredFileStore(t, t.TempDir())
	for _, directory := range []string{
		"", "/", ".", "..", "crm/", "/crm", "crm/0000", "crm/../host", "crm\x00", "deploy", "seed", "snapshots",
		"snapshots/", "snapshots//crm", "snapshots/crm/", "snapshots/.", "snapshots/..", "snapshots/host",
		"snapshots/deploy", "snapshots/seed", "snapshots/snapshots", "snapshots/snapshots/crm", "host/", "host/crm",
	} {
		if err := backup.CleanArchives(t.Context(), unopened, store, directory, writtenArchive); err == nil {
			t.Errorf("directory %q accepted", directory)
		}
	}
	for _, directory := range []string{"crm", "snapshots/crm", "host"} {
		for _, written := range []string{"", "latest", directory + "/" + writtenArchive, "s3://bucket/host/" + directory + "/" + writtenArchive, "2026-09-16T12:34:56+00:00.tar.zst"} {
			if err := backup.CleanArchives(t.Context(), unopened, store, directory, written); err == nil {
				t.Errorf("%s: written %q accepted", directory, written)
			}
		}
	}
	for _, directory := range []string{"host", "crm", "crm-old", "CRM_2.x", "hosts", "snapshots/crm", "snapshots/CRM_2.x"} {
		client := &archiveCloud{t: t}
		if err := backup.CleanArchives(t.Context(), client.env(), store, directory, writtenArchive); err != nil || len(client.listings) != 1 {
			t.Errorf("directory %q = %v after listings %v", directory, err, client.listings)
		}
	}
}

func TestCleanArchivesDeletesExactlyTheOldArchives(t *testing.T) {
	// R-7CVO-AQZP
	const day = 24 * time.Hour
	for _, year := range []int{2, 1969, 2026, 9998} {
		written := time.Date(year, 9, 16, 12, 34, 56, 500, time.UTC)
		stamp := func(older time.Duration) string { return written.Add(-older).Format(time.RFC3339Nano) }
		ancient := stamp(400 * day)
		for _, directory := range []string{"crm", "snapshots/crm", "host"} {
			for _, prefix := range []string{"s3://bucket/my space/sbx", "s3://bucket/my%20space/sbx/"} {
				folder := "my space/sbx/" + directory + "/"
				old := []string{
					folder + ancient + ".tar.zst",
					folder + stamp(31*day) + ".tar.zst",
					folder + stamp(30*day+time.Nanosecond) + ".tar.zst",
				}
				// Ages past the range of a duration in nanoseconds count too.
				farOlder := folder + written.AddDate(-400, 0, 0).Format(time.RFC3339Nano) + ".tar.zst"
				farNewer := folder + written.AddDate(400, 0, 0).Format(time.RFC3339Nano) + ".tar.zst"
				if year > 400 {
					old = append(old, farOlder)
				}
				if year == 9998 {
					old = append(old, folder+"0002-01-02T03:04:05Z.tar.zst")
				}
				accounts := folder + ancient + ".accounts.tar.zst"
				kept := []string{
					folder,
					folder + stamp(30*day) + ".tar.zst",
					folder + stamp(30*day-time.Nanosecond) + ".tar.zst",
					folder + stamp(day) + ".tar.zst",
					folder + stamp(0) + ".tar.zst",
					folder + stamp(-time.Nanosecond) + ".tar.zst",
					folder + stamp(-100*day) + ".tar.zst",
					folder + strings.TrimSuffix(ancient, "Z") + "+00:00.tar.zst",
					folder + ancient + ".tar",
					folder + "0000/0000000000000001-0000000000000002.ltx",
					folder + "0000000000000001-0000000000000002.ltx",
					folder + "0000/" + ancient + ".tar.zst",
					folder + "/" + ancient + ".tar.zst",
					folder + ancient + ".tar.zst/part",
					"my space/sbx/" + ancient + ".tar.zst",
					"my space/sbx/cr/" + ancient + ".tar.zst",
					"my space/sbx/crm-old/" + ancient + ".tar.zst",
					"my space/sbx/snapshots/" + ancient + ".tar.zst",
					"my space/sbx/snapshots/crm-old/" + ancient + ".tar.zst",
					"my space/sbx/other/" + directory + "/" + ancient + ".tar.zst",
					"my space/sbx-2/" + directory + "/" + ancient + ".tar.zst",
					"sbx/" + directory + "/" + ancient + ".tar.zst",
					directory + "/" + ancient + ".tar.zst",
				}
				if year < 9000 {
					kept = append(kept, farNewer)
				}
				if year == 2 {
					kept = append(kept, folder+"9998-01-02T03:04:05Z.tar.zst")
				}
				for _, other := range []string{"crm", "snapshots/crm", "host"} {
					if other != directory {
						kept = append(kept, "my space/sbx/"+other+"/"+ancient+".tar.zst")
					}
				}
				if directory == "host" {
					old = append(old, accounts)
				} else {
					kept = append(kept, accounts)
				}
				for _, modified := range []time.Time{{}, written.Add(-1000 * day), written.Add(1000 * day)} {
					for _, everything := range []bool{false, true} {
						store := configuredFileStore(t, t.TempDir())
						if err := store.Set("backup.s3_uri", prefix); err != nil {
							t.Fatal(err)
						}
						client := &archiveCloud{t: t, keys: slices.Concat(old, kept), modified: modified, everything: everything}
						if err := backup.CleanArchives(t.Context(), client.env(), store, directory, stamp(0)+".tar.zst"); err != nil {
							t.Fatal(err)
						}
						wantDeletes := make([]string, len(old))
						for index, key := range old {
							wantDeletes[index] = archiveURI(key)
						}
						if !reflect.DeepEqual(client.deletes, wantDeletes) || !reflect.DeepEqual(client.keys, kept) {
							t.Fatalf("year %d %s under %s, modified %v, everything %v:\ndeleted %q\nwant    %q\nkept %q", year, directory, prefix, modified, everything, client.deletes, wantDeletes, client.keys)
						}
					}
				}
			}
		}
	}
}

func TestCleanArchivesTakesTheDirectoryLiterally(t *testing.T) {
	// R-7CVO-AQZP R-3KOH-C227
	const old = "/2026-01-02T03:04:05Z.tar.zst"
	for directory, decoded := range map[string]string{"hos%74": "host", "snapshots%2Fcrm": "snapshots/crm", "a%20b": "a b"} {
		for _, prefix := range []string{"s3://bucket/my space/s%62x", "s3://bucket/my%20space/sbx/"} {
			for _, everything := range []bool{false, true} {
				store := configuredFileStore(t, t.TempDir())
				if err := store.Set("backup.s3_uri", prefix); err != nil {
					t.Fatal(err)
				}
				other, literal := "my space/sbx/"+decoded+old, "my space/sbx/"+directory+old
				client := &archiveCloud{t: t, keys: []string{other, literal}, everything: everything}
				if err := backup.CleanArchives(t.Context(), client.env(), store, directory, writtenArchive); err != nil {
					t.Fatal(err)
				}
				want := []string{other, literal}
				if everything {
					want = []string{other}
				}
				if !reflect.DeepEqual(client.keys, want) {
					t.Errorf("%s under %s deleted %q, left %q, want %q", directory, prefix, client.deletes, client.keys, want)
				}
				if listing := strings.TrimSuffix(prefix, "/") + "/" + directory + "/"; !reflect.DeepEqual(client.listings, []string{listing}) {
					t.Errorf("%s listed %q, want %q", directory, client.listings, listing)
				}
			}
		}
	}
	store := configuredFileStore(t, t.TempDir())
	if err := store.Set("backup.s3_uri", "s3://bucket/my space/s%62x"); err != nil {
		t.Fatal(err)
	}
	client := &archiveCloud{t: t, keys: []string{"my space/sbx/a b" + old}}
	if err := backup.CleanArchives(t.Context(), client.env(), store, "a b", writtenArchive); err != nil || len(client.keys) != 0 {
		t.Errorf("encoded prefix = %v, left %q", err, client.keys)
	}
}

func TestCleanArchivesListsOnceAndDeletesDuringEachVisit(t *testing.T) {
	// R-3KOH-C227
	for _, prefix := range []string{"s3://b/sbx", "s3://b/sbx/"} {
		for directory, want := range map[string]string{"crm": "s3://b/sbx/crm/", "snapshots/crm": "s3://b/sbx/snapshots/crm/", "host": "s3://b/sbx/host/"} {
			store := configuredFileStore(t, t.TempDir())
			if err := store.Set("backup.s3_uri", prefix); err != nil {
				t.Fatal(err)
			}
			client := &archiveCloud{t: t}
			if err := backup.CleanArchives(t.Context(), client.env(), store, directory, writtenArchive); err != nil || !reflect.DeepEqual(client.listings, []string{want}) {
				t.Errorf("%s under %s = %v, listed %q, want %q once", directory, prefix, err, client.listings, want)
			}
		}
	}

	// Three pages of old archives, a recent one opening each page.
	const pages, pageSize = 3, 1000
	fixture := func() (keys, recent []string) {
		newest := time.Date(2026, 9, 16, 12, 34, 56, 0, time.UTC)
		for page := range pages {
			key := "host/crm/" + newest.Add(-time.Duration(page)*time.Hour).Format(time.RFC3339Nano) + ".tar.zst"
			keys, recent = append(keys, key), append(recent, key)
			for index := 1; index < pageSize; index++ {
				old := newest.Add(-backup.ArchiveAge - time.Duration(page*pageSize+index)*time.Second)
				keys = append(keys, "host/crm/"+old.Format(time.RFC3339Nano)+".tar.zst")
			}
		}
		return keys, recent
	}
	store := configuredFileStore(t, t.TempDir())
	keys, recent := fixture()

	t.Run("each page is finished before the next", func(t *testing.T) {
		client := &archiveCloud{t: t, keys: slices.Clone(keys), pageSize: pageSize}
		requested := 0
		client.onPage = func(page int) error {
			requested++
			if len(client.deletes) != page*(pageSize-1) {
				t.Errorf("page %d requested after %d deletions", page, len(client.deletes))
			}
			return nil
		}
		if err := backup.CleanArchives(t.Context(), client.env(), store, "crm", writtenArchive); err != nil {
			t.Fatal(err)
		}
		if requested != pages || len(client.listings) != 1 || !reflect.DeepEqual(client.keys, recent) {
			t.Fatalf("%d pages in listings %v left %d objects", requested, client.listings, len(client.keys))
		}
	})

	t.Run("failed deletion", func(t *testing.T) {
		cause := errors.New("access denied")
		client := &archiveCloud{t: t, keys: slices.Clone(keys), pageSize: pageSize}
		client.deleteErr = map[string]error{keys[1500]: cause}
		err := backup.CleanArchives(t.Context(), client.env(), store, "crm", writtenArchive)
		uri := archiveURI(keys[1500])
		if !errors.Is(err, cause) || err.Error() != uri+": access denied" {
			t.Fatalf("CleanArchives = %v", err)
		}
		// 1500 objects precede it, the first of each page recent.
		if len(client.deletes) != 1499 || client.deletes[1498] != uri || len(client.keys) != len(keys)-1498 {
			t.Fatalf("%d deletions, the last %q, left %d objects", len(client.deletes), client.deletes[len(client.deletes)-1], len(client.keys))
		}
		client.deleteErr = nil
		if err := backup.CleanArchives(t.Context(), client.env(), store, "crm", writtenArchive); err != nil || !reflect.DeepEqual(client.keys, recent) {
			t.Fatalf("later clean-up = %v, left %d objects", err, len(client.keys))
		}
	})

	t.Run("failed listing", func(t *testing.T) {
		cause := errors.New("list refused")
		client := &archiveCloud{t: t, keys: slices.Clone(keys), pageSize: pageSize}
		client.onPage = func(page int) error {
			if page == 1 {
				return fmt.Errorf("page: %w", cause)
			}
			return nil
		}
		err := backup.CleanArchives(t.Context(), client.env(), store, "crm", writtenArchive)
		if !errors.Is(err, cause) || err.Error() != "s3://bucket/host/crm/: page: list refused" || len(client.deletes) != pageSize-1 {
			t.Fatalf("CleanArchives = %v after %d deletions", err, len(client.deletes))
		}
		client.onPage = nil
		if err := backup.CleanArchives(t.Context(), client.env(), store, "crm", writtenArchive); err != nil || !reflect.DeepEqual(client.keys, recent) {
			t.Fatalf("later clean-up = %v, left %d objects", err, len(client.keys))
		}
	})
}

func TestCleanArchivesOnlyListsAndDeletes(t *testing.T) {
	// R-7FBH-2AH3
	root := t.TempDir()
	store := configuredFileStore(t, root)
	writeFile(t, root, "var/opt/ikigenba/crm/state/value", "kept", 0o600)
	writeFile(t, root, "var/opt/ikigenba/crm/state/2026-01-02T03:04:05Z.tar.zst", "kept", 0o600)
	before := fileTreeSnapshot(t, root)
	for _, cause := range []error{nil, errors.New("access denied")} {
		// Any other method of the client panics on the nil interface.
		client := &archiveCloud{t: t, keys: []string{"host/crm/2026-01-02T03:04:05Z.tar.zst"}}
		client.deleteErr = map[string]error{client.keys[0]: cause}
		if err := backup.CleanArchives(t.Context(), client.env(), store, "crm", writtenArchive); !errors.Is(err, cause) {
			t.Fatal(err)
		}
		if len(client.listings) != 1 || len(client.deletes) != 1 {
			t.Fatalf("listed %v, deleted %v", client.listings, client.deletes)
		}
	}
	if after := fileTreeSnapshot(t, root); !reflect.DeepEqual(after, before) {
		t.Fatalf("host files changed from %q to %q", before, after)
	}
}

func archiveURI(key string) string {
	return (&url.URL{Scheme: "s3", Host: "bucket", Path: "/" + key}).String()
}

// archiveCloud holds the keys of one bucket and gives, as the real client does,
// canonical URIs whatever the spelling of the prefix it lists.
type archiveCloud struct {
	cloud.Client
	t          *testing.T
	keys       []string
	modified   time.Time
	everything bool // visit every object, below the prefix or not
	pageSize   int
	onPage     func(page int) error
	deleteErr  map[string]error
	visiting   string
	listings   []string
	deletes    []string
}

func (client *archiveCloud) env() cloud.Env {
	return cloud.Env{Open: func(_ context.Context, region string) (cloud.Client, error) {
		if region != "us-east-2" {
			return nil, fmt.Errorf("region = %q", region)
		}
		return client, nil
	}}
}

func (client *archiveCloud) ListChildren(ctx context.Context, prefix string, visit func(cloud.Object) error) error {
	client.listings = append(client.listings, prefix)
	if err := ctx.Err(); err != nil {
		return err
	}
	parsed, err := url.Parse(prefix)
	if err != nil || !strings.HasSuffix(prefix, "/") {
		return fmt.Errorf("invalid prefix %q", prefix)
	}
	var children []string
	for _, key := range client.keys {
		name, below := strings.CutPrefix("/"+key, parsed.Path)
		if client.everything || below && name != "" && !strings.Contains(name, "/") {
			children = append(children, key)
		}
	}
	for index, key := range children {
		if client.onPage != nil && index%client.pageSize == 0 {
			if err := client.onPage(index / client.pageSize); err != nil {
				return err
			}
		}
		client.visiting = archiveURI(key)
		err := visit(cloud.Object{URI: client.visiting, Size: 1, Modified: client.modified})
		client.visiting = ""
		if err != nil {
			return err
		}
	}
	return nil
}

func (client *archiveCloud) DeleteObject(ctx context.Context, uri string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if uri != client.visiting {
		client.t.Errorf("deleted %q while visiting %q", uri, client.visiting)
	}
	client.deletes = append(client.deletes, uri)
	index := slices.IndexFunc(client.keys, func(key string) bool { return archiveURI(key) == uri })
	if index < 0 {
		return fmt.Errorf("no object %q", uri)
	}
	if err := client.deleteErr[client.keys[index]]; err != nil {
		return err
	}
	client.keys = slices.Delete(client.keys, index, index+1)
	return nil
}
