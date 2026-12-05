// Package machine defines the host operations used by the daemon.
package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// LegacyProtectedSlug is an account name older releases could place.
const LegacyProtectedSlug = "protected"

// ProtectedAllowed reports whether the host can use the protected namespace.
func ProtectedAllowed(accounts []protocol.Account) bool {
	return !slices.ContainsFunc(accounts, func(account protocol.Account) bool {
		return account.Slug == LegacyProtectedSlug
	})
}

// Machine reconciles the host, reports its state and replaces the daemon binary.
type Machine interface {
	Apply(ctx context.Context, s protocol.DesiredState) error
	Inspect(ctx context.Context, s protocol.DesiredState) (protocol.Report, error)
	InstallDaemon(ctx context.Context, body io.Reader, digest string) error
	Stream(ctx context.Context, s protocol.DesiredState) error
	Backup(ctx context.Context, s protocol.DesiredState) error
	Relieve(ctx context.Context, s protocol.DesiredState) error
}

// SeedMessage is the first commit's message in a new account folder.
const SeedMessage = "Initialize account folder"

// Shared backup diagnostics for the real and simulated hosts.
const (
	NotWAL               = "database is not in WAL mode"
	NoCredentials        = noBackupSettingsText
	TooManyDatabases     = "account has too many databases to stream"
	DataTooLarge         = "account data directory exceeds discovery limits"
	WalkUnrecorded       = "account database walk was not recorded"
	noBackupSettingsText = "backup credentials or settings are unavailable"
)

const (
	noDataVolumeText   = "data volume is not attached"
	digestMismatchText = "daemon digest does not match"
	notExecutableText  = "daemon is not an ELF executable"
	tooLargeText       = "daemon exceeds the maximum binary size"
	identityText       = "host account or group conflicts with desired identity"
	invalidStateText   = "invalid desired host state"
	notSyncedText      = "database has not synced"
	noSnapshotText     = "no snapshot at the requested time"
	folderTakenText    = "account folder belongs to another identity"
	removalPendingText = "account removal is waiting for its final snapshot"
)

// Errors returned by reconciliation and daemon verification.
var (
	ErrNoDataVolume   = errors.New(noDataVolumeText)
	ErrDigestMismatch = errors.New(digestMismatchText)
	ErrNotExecutable  = errors.New(notExecutableText)
	ErrTooLarge       = errors.New(tooLargeText)
	ErrIdentity       = errors.New(identityText)
	ErrInvalidState   = errors.New(invalidStateText)
	ErrNotSynced      = errors.New(notSyncedText)
	ErrNoSnapshot     = errors.New(noSnapshotText)
	ErrFolderTaken    = errors.New(folderTakenText)
	ErrRemovalPending = errors.New(removalPendingText)
)

// VerifyDaemon streams and verifies a daemon into dst. A nil dst verifies and
// discards the entire body for an in-memory machine.
func VerifyDaemon(ctx context.Context, dst io.Writer, body io.Reader, digest string) error {
	var buffer [protocol.DigestBuffer]byte
	var header [4]byte
	hash := sha256.New()
	total := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buffer[:]
		if dst != nil {
			chunk = chunk[:min(len(chunk), protocol.MaxBinaryBytes-total+1)]
		}
		n, err := body.Read(chunk)
		if total < len(header) {
			copy(header[total:], chunk[:n])
		}
		total += n
		if total > protocol.MaxBinaryBytes && (dst != nil || err != nil) {
			return ErrTooLarge
		}
		if total <= protocol.MaxBinaryBytes {
			_, _ = hash.Write(chunk[:n])
			if dst != nil && n > 0 {
				if _, writeErr := dst.Write(chunk[:n]); writeErr != nil {
					return writeErr
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if header != [4]byte{0x7f, 'E', 'L', 'F'} {
		return ErrNotExecutable
	}
	if protocol.DigestPrefix+hex.EncodeToString(hash.Sum(nil)) != digest {
		return ErrDigestMismatch
	}
	return nil
}
