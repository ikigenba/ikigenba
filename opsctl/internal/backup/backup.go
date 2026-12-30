// Package backup provides backup, restore, replication and timer operations.
package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/apps"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
)

const (
	litestreamPath = "etc/litestream.yml"
	maximumSeconds = uint64(math.MaxInt64 / int64(time.Second))

	defaultPruneSeconds = "300"
	defaultMergeSeconds = "300,1800,10800"
	maximumMergeLevels  = 8
)

type replicationSettings struct {
	region           string
	prefix           string
	databaseInterval string
	walInterval      string
	pruneInterval    string
	mergeIntervals   []string
}

type databaseService struct {
	name     string
	database apps.Database
}

// DatabaseFiles returns every service-relative path owned by SQLite and
// Litestream for a database declaration.
func DatabaseFiles(database apps.Database) []string {
	return []string{
		database.Path,
		database.Path + "-wal",
		database.Path + "-shm",
		path.Join(path.Dir(database.Path), "."+path.Base(database.Path)+"-litestream"),
	}
}

// Regenerate derives the shared Litestream configuration from host settings
// and discovered service manifests.
func Regenerate(ctx context.Context, env host.Env, store config.Store) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("regenerate litestream configuration: %w", err)
	}
	settings, err := readReplicationSettings(store)
	if err != nil {
		return false, err
	}
	services, err := apps.Discover(env.Root)
	if err != nil {
		return false, fmt.Errorf("discover databases: %w", err)
	}
	databases, err := declaredDatabases(services)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("regenerate litestream configuration: %w", err)
	}
	return updateConfiguration(ctx, env.Root, renderConfiguration(env.Root, settings, databases))
}

// SetupReplication generates the shared Litestream configuration and enables
// its service, restarting it only when the configuration changed.
func SetupReplication(ctx context.Context, env host.Env, store config.Store) error {
	if env.Execute == nil {
		return errors.New("setup replication: host execution is not configured")
	}
	changed, err := Regenerate(ctx, env, store)
	if err != nil {
		return err
	}
	if err := executeReplicationCommand(ctx, env, "enable litestream.service", "enable"); err != nil {
		return err
	}
	action := "start"
	if changed {
		action = "restart"
	}
	return executeReplicationCommand(ctx, env, action+" litestream.service", action)
}

func executeReplicationCommand(ctx context.Context, env host.Env, label, action string) error {
	result, err := env.Execute(ctx, host.Command{
		Name: "systemctl",
		Args: []string{action, "litestream.service"},
	})
	if err != nil {
		var commandErr *host.CommandError
		if errors.As(err, &commandErr) {
			return err
		}
		return &host.CommandError{Label: label, Result: result, Err: err}
	}
	if result.ExitCode != 0 {
		return &host.CommandError{Label: label, Result: result}
	}
	return nil
}

// RegenerateServices derives replication configuration from the supplied services.
func RegenerateServices(ctx context.Context, env host.Env, store config.Store, services []apps.Service) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("regenerate litestream configuration: %w", err)
	}
	settings, err := readReplicationSettings(store)
	if err != nil {
		return false, err
	}
	databases, err := declaredDatabases(services)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("regenerate litestream configuration: %w", err)
	}
	return updateConfiguration(ctx, env.Root, renderConfiguration(env.Root, settings, databases))
}

func updateConfiguration(ctx context.Context, root string, contents []byte) (bool, error) {
	filesystem, err := os.OpenRoot(root)
	if err != nil {
		return false, fmt.Errorf("read /%s: %w", litestreamPath, err)
	}
	defer func() { _ = filesystem.Close() }()

	existing, err := filesystem.ReadFile(litestreamPath)
	if err == nil && bytes.Equal(existing, contents) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read /%s: %w", litestreamPath, err)
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("regenerate litestream configuration: %w", err)
	}
	if err := publishConfiguration(filesystem, contents); err != nil {
		return false, fmt.Errorf("write /%s: %w", litestreamPath, err)
	}
	return true, nil
}

func readReplicationSettings(store config.Store) (replicationSettings, error) {
	var settings replicationSettings
	var err error
	settings.region, err = requiredSetting(store, "aws.region")
	if err != nil {
		return replicationSettings{}, err
	}
	settings.prefix, err = requiredSetting(store, "backup.s3_uri")
	if err != nil {
		return replicationSettings{}, err
	}
	if err := validateS3Prefix(settings.prefix); err != nil {
		return replicationSettings{}, fmt.Errorf("backup.s3_uri: %w", err)
	}
	settings.databaseInterval, err = replicationPeriod(store, "backup.service_db_seconds")
	if err != nil {
		return replicationSettings{}, err
	}
	settings.walInterval, err = replicationPeriod(store, "backup.service_wal_seconds")
	if err != nil {
		return replicationSettings{}, err
	}
	settings.pruneInterval, err = prunePeriod(store)
	if err != nil {
		return replicationSettings{}, err
	}
	settings.mergeIntervals, err = mergePeriods(store)
	if err != nil {
		return replicationSettings{}, err
	}
	return settings, nil
}

func requiredSetting(store config.Store, key string) (string, error) {
	value, err := store.Get(key)
	if err != nil {
		if errors.Is(err, config.ErrNotSet) {
			return "", fmt.Errorf("%s not set", key)
		}
		return "", fmt.Errorf("read %s: %w", key, err)
	}
	if value == "" {
		return "", fmt.Errorf("%s not set", key)
	}
	return value, nil
}

// optionalSetting returns fallback when key is absent or empty.
func optionalSetting(store config.Store, key, fallback string) (string, error) {
	value, err := store.Get(key)
	if err != nil && !errors.Is(err, config.ErrNotSet) {
		return "", fmt.Errorf("read %s: %w", key, err)
	}
	if value == "" {
		return fallback, nil
	}
	return value, nil
}

func replicationPeriod(store config.Store, key string) (string, error) {
	value, err := optionalSetting(store, key, "0")
	if err != nil {
		return "", err
	}
	seconds, err := wholeSeconds(key, value)
	if err != nil || seconds == 0 {
		return "", err
	}
	return litestreamDuration(seconds), nil
}

func prunePeriod(store config.Store) (string, error) {
	const key = "backup.service_wal_prune_seconds"
	value, err := optionalSetting(store, key, defaultPruneSeconds)
	if err != nil {
		return "", err
	}
	seconds, err := wholeSeconds(key, value)
	if err != nil {
		return "", err
	}
	if seconds == 0 {
		return "", fmt.Errorf("%s: must be at least 1 whole second", key)
	}
	return litestreamDuration(seconds), nil
}

// mergePeriods returns one period for each Litestream level from 1 up.
func mergePeriods(store config.Store) ([]string, error) {
	const key = "backup.service_wal_merge_seconds"
	value, err := optionalSetting(store, key, defaultMergeSeconds)
	if err != nil {
		return nil, err
	}
	entries := strings.Split(value, ",")
	if len(entries) > maximumMergeLevels {
		return nil, fmt.Errorf("%s: must not hold more than %d periods", key, maximumMergeLevels)
	}
	intervals := make([]string, 0, len(entries))
	var previous uint64
	for _, entry := range entries {
		seconds, err := wholeSeconds(key, entry)
		if err != nil {
			return nil, err
		}
		if seconds <= previous {
			return nil, fmt.Errorf("%s: each period must be positive and greater than the one before it", key)
		}
		intervals = append(intervals, litestreamDuration(seconds))
		previous = seconds
	}
	return intervals, nil
}

func wholeSeconds(key, value string) (uint64, error) {
	seconds, err := strconv.ParseUint(value, 10, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, fmt.Errorf("%s: must be decimal whole seconds", key)
	}
	if err != nil || seconds > maximumSeconds {
		return 0, fmt.Errorf("%s: must not exceed %d whole seconds", key, maximumSeconds)
	}
	return seconds, nil
}

// litestreamDuration carries the unit because Litestream reads a bare number
// as nanoseconds.
func litestreamDuration(seconds uint64) string {
	return strconv.FormatUint(seconds, 10) + "s"
}

func validateS3Prefix(prefix string) error {
	parsed, err := url.Parse(prefix)
	if err != nil || !parsed.IsAbs() || parsed.Scheme != "s3" || parsed.Hostname() == "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("must be an absolute s3:// URI with a nonempty bucket and no query or fragment")
	}
	for _, component := range strings.Split(parsed.Path, "/") {
		if component == "." || component == ".." {
			return errors.New("must not contain a . or .. object-prefix component")
		}
	}
	return nil
}

func declaredDatabases(services []apps.Service) ([]databaseService, error) {
	services = append([]apps.Service(nil), services...)
	sort.Slice(services, func(i, j int) bool { return services[i].Name < services[j].Name })
	for _, service := range services {
		if service.ManifestError != nil {
			return nil, fmt.Errorf("%s: etc/manifest.toml: %w", service.Name, service.ManifestError)
		}
	}
	databases := make([]databaseService, 0, len(services))
	for _, service := range services {
		if service.Manifest == nil || service.Manifest.Database == nil {
			continue
		}
		if invalidDatabaseServiceName(service.Name) {
			return nil, fmt.Errorf("service %q cannot own a replicated database", service.Name)
		}
		databases = append(databases, databaseService{name: service.Name, database: *service.Manifest.Database})
	}
	return databases, nil
}

func invalidDatabaseServiceName(name string) bool {
	return name == "" || name == "." || name == ".." || name == "host" || name == "deploy" || name == "snapshots" || name == "seed" || strings.ContainsAny(name, "/\x00")
}

func renderConfiguration(root string, settings replicationSettings, services []databaseService) []byte {
	var configuration strings.Builder
	configuration.WriteString("region: ")
	configuration.WriteString(yamlString(settings.region))
	configuration.WriteByte('\n')
	configuration.WriteString("snapshot:\n")
	if settings.databaseInterval != "" {
		configuration.WriteString("  interval: ")
		configuration.WriteString(settings.databaseInterval)
		configuration.WriteByte('\n')
	}
	configuration.WriteString("  retention: ")
	configuration.WriteString(snapshotRetention(settings.databaseInterval))
	configuration.WriteByte('\n')
	if settings.walInterval != "" {
		configuration.WriteString("sync-interval: ")
		configuration.WriteString(settings.walInterval)
		configuration.WriteByte('\n')
	}
	configuration.WriteString("socket:\n  enabled: true\n  path: ")
	configuration.WriteString(yamlString(path.Join(root, "/var/run/litestream.sock")))
	configuration.WriteString("\n  permissions: 0600\n")
	configuration.WriteString("retention:\n  enabled: true\n")
	configuration.WriteString("l0-retention-check-interval: " + settings.pruneInterval + "\nlevels:\n")
	for _, interval := range settings.mergeIntervals {
		configuration.WriteString("  - interval: " + interval + "\n")
	}
	if len(services) == 0 {
		configuration.WriteString("dbs: []\n")
		return []byte(configuration.String())
	}
	configuration.WriteString("dbs:\n")
	for _, service := range services {
		databasePath := path.Join(apps.DataRoot, service.name, service.database.Path)
		if root != "/" {
			databasePath = path.Join(root, databasePath)
		}
		configuration.WriteString("  - path: ")
		configuration.WriteString(yamlString(databasePath))
		configuration.WriteString("\n    replica:\n      url: ")
		configuration.WriteString(yamlString(strings.TrimSuffix(settings.prefix, "/") + "/" + service.name + "/"))
		configuration.WriteString("\n      force-path-style: true\n")
	}
	return []byte(configuration.String())
}

func snapshotRetention(interval string) string {
	if interval == "" {
		return "216000s"
	}
	// replicationPeriod has already validated and normalized the interval.
	seconds, _ := strconv.ParseUint(strings.TrimSuffix(interval, "s"), 10, 64)
	retention := strconv.FormatUint(5*seconds/2, 10)
	if seconds%2 != 0 {
		retention += ".5"
	}
	return retention + "s"
}

func yamlString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func publishConfiguration(filesystem *os.Root, contents []byte) error {
	const directory = "etc"
	var temporary string
	var file *os.File
	for range 100 {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return err
		}
		temporary = path.Join(directory, fmt.Sprintf(".opsctl-litestream-%x", suffix))
		var err error
		file, err = filesystem.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	if file == nil {
		return errors.New("create unique Litestream configuration staging file")
	}
	defer func() { _ = filesystem.Remove(temporary) }()
	if _, err := file.Write(contents); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Chmod(fs.FileMode(0o600)); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return filesystem.Rename(temporary, litestreamPath)
}
