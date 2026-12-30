package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/apps"
	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
)

// restoreReplica names a declared database and what Litestream keeps of it.
type restoreReplica struct {
	service  string
	uri      string // without a trailing slash
	region   string
	database string // resolved under the host root
}

func newRestoreReplica(rootName, prefix, region, service string, database apps.Database) *restoreReplica {
	return &restoreReplica{
		service:  service,
		uri:      strings.TrimSuffix(prefix, "/") + "/" + service,
		region:   region,
		database: filepath.Join(rootName, filepath.FromSlash(path.Join(strings.TrimPrefix(apps.DataRoot, "/"), service, database.Path))),
	}
}

func (replica *restoreReplica) url() string {
	return replica.uri + "/?region=" + replica.region
}

func (replica *restoreReplica) noBackupError(at time.Time) error {
	return fmt.Errorf("%s: no database backup at or before %s", replica.service, at.Format(time.RFC3339Nano))
}

// checkRestoreMoment asks Litestream, without writing, whether the replica
// reaches back to at.
func checkRestoreMoment(ctx context.Context, env host.Env, replica *restoreReplica, at time.Time) error {
	result, err := executeConfiguredRestore(ctx, env, replica, "-dry-run", "-timestamp", at.Format(time.RFC3339Nano), replica.database)
	if noReplicaBackup(result, err) {
		return replica.noBackupError(at)
	}
	return err
}

// rebuildRestoredDatabase restores the replica to the database's path, to its
// newest state for a nil at.
func rebuildRestoredDatabase(ctx context.Context, env host.Env, replica *restoreReplica, at *time.Time) error {
	if at != nil {
		result, err := executeConfiguredRestore(ctx, env, replica, "-timestamp", at.Format(time.RFC3339Nano), "-o", replica.database, replica.database)
		if noReplicaBackup(result, err) {
			return replica.noBackupError(*at)
		}
		return err
	}
	result, err := executeRestoreLitestream(ctx, env, "restore database with Litestream", "restore", "-o", replica.database, replica.url())
	if noReplicaBackup(result, err) {
		return errNoRestoreSnapshot
	}
	return err
}

var errNoRestoreSnapshot = errors.New("no snapshot under the prefix")

func noReplicaBackup(result host.Result, err error) bool {
	return err != nil && result.ExitCode != 0 &&
		(bytes.Contains(result.Stderr, []byte("no matching backup files")) || bytes.Contains(result.Stderr, []byte("no backups found")))
}

func executeRestoreLitestream(ctx context.Context, env host.Env, label string, args ...string) (host.Result, error) {
	result, err := env.Execute(ctx, host.Command{Name: "litestream", Args: args})
	if err != nil || result.ExitCode != 0 {
		return result, restoreCommandError(label, result, err)
	}
	return result, nil
}

// executeConfiguredRestore runs one litestream restore with a private
// configuration file, since the shared one may not name the database yet.
func executeConfiguredRestore(ctx context.Context, env host.Env, replica *restoreReplica, args ...string) (result host.Result, err error) {
	file, err := os.CreateTemp(env.Root, ".opsctl-litestream-")
	if err != nil {
		return result, fmt.Errorf("write Litestream configuration: %w", err)
	}
	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()
	_, writeErr := file.WriteString("region: " + yamlString(replica.region) +
		"\ndbs:\n  - path: " + yamlString(replica.database) +
		"\n    replica:\n      url: " + yamlString(replica.uri+"/") +
		"\n      force-path-style: true\n")
	if err := errors.Join(writeErr, file.Chmod(0o600), file.Close()); err != nil {
		return result, fmt.Errorf("write Litestream configuration: %w", err)
	}
	return executeRestoreLitestream(ctx, env, "restore database with Litestream", append([]string{"restore", "-config", file.Name()}, args...)...)
}

type restoreReplicaFile struct {
	Level     *int       `json:"level"`
	MinTXID   string     `json:"min_txid"`
	MaxTXID   string     `json:"max_txid"`
	Timestamp *time.Time `json:"timestamp"`

	max uint64
}

func listRestoreReplica(ctx context.Context, env host.Env, replica *restoreReplica) ([]restoreReplicaFile, error) {
	const label = "list Litestream restore points"
	result, err := executeRestoreLitestream(ctx, env, label, "ltx", "-level", "all", "-json", replica.url())
	if err != nil {
		return nil, err
	}
	var files []restoreReplicaFile
	if err := json.Unmarshal(result.Stdout, &files); err != nil {
		return nil, fmt.Errorf("%s: invalid JSON: %w", label, err)
	}
	if files == nil {
		return nil, fmt.Errorf("%s: response is not an array", label)
	}
	for i := range files {
		file := &files[i]
		_, minErr := parseTXID(file.MinTXID)
		file.max, err = parseTXID(file.MaxTXID)
		if minErr != nil || err != nil || file.Level == nil || *file.Level < 0 || *file.Level > 9 || file.Timestamp == nil {
			return nil, fmt.Errorf("%s: invalid entry %d", label, i+1)
		}
	}
	return files, nil
}

func parseTXID(value string) (uint64, error) {
	if len(value) != 16 {
		return 0, errors.New("a transaction id is 16 hexadecimal digits")
	}
	return strconv.ParseUint(value, 16, 64)
}

// repairRestoreReplica makes level 0 reach the replica's highest number, from
// which a Litestream without metadata continues, or refuses. It returns when
// that number was first written, or nil for an empty replica.
func repairRestoreReplica(ctx context.Context, env host.Env, client cloud.Client, replica *restoreReplica, at *time.Time, from string) (*time.Time, error) {
	files, err := listRestoreReplica(ctx, env, replica)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	var highest uint64
	for _, file := range files {
		highest = max(highest, file.max)
	}
	var newest *time.Time
	var snapshot *restoreReplicaFile
	lowest := 9
	for i := range files {
		file := &files[i]
		if file.max != highest {
			continue
		}
		if newest == nil || file.Timestamp.Before(*newest) {
			newest = file.Timestamp
		}
		lowest = min(lowest, *file.Level)
		if *file.Level == 9 {
			snapshot = file
		}
	}
	if lowest == 0 {
		return newest, nil
	}
	if snapshot == nil {
		return nil, fmt.Errorf("%s: the replica's newest changes are at level %d only; level 0 cannot be repaired from it", replica.service, lowest)
	}
	if from == "" && (at == nil || !at.Before(*snapshot.Timestamp)) {
		for _, file := range files {
			if *file.Level != 0 || !file.Timestamp.After(*snapshot.Timestamp) {
				continue
			}
			reason := "a plain restore may return old data"
			if at != nil {
				reason = "--at " + snapshot.Timestamp.UTC().Format(time.RFC3339Nano) + " or later may return old data"
			}
			return nil, fmt.Errorf("%s: level 0 is newer than the snapshot above it; %s", replica.service, reason)
		}
	}
	source := replica.uri + "/0009/" + snapshot.MinTXID + "-" + snapshot.MaxTXID + ".ltx"
	destination := replica.uri + "/0000/" + snapshot.MaxTXID + "-" + snapshot.MaxTXID + ".ltx"
	if err := client.CopyObject(ctx, source, destination); err != nil {
		return nil, fmt.Errorf("copy the newest snapshot to level 0: %w", err)
	}
	return newest, nil
}
