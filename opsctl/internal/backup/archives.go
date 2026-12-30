package backup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
)

// ArchiveAge is how much older than the one just written an archive may be.
const ArchiveAge = 30 * 24 * time.Hour

// CleanArchives deletes the archives of directory more than ArchiveAge older
// than written, the archive just put there. Ages come from the names alone, and
// each archive is deleted as the listing reaches it.
func CleanArchives(ctx context.Context, cloudEnv cloud.Env, store config.Store, directory, written string) error {
	prefix, region, err := fileBackupConfiguration(store, "")
	if err != nil {
		return err
	}
	if directory != "host" && invalidFileServiceName(strings.TrimPrefix(directory, "snapshots/")) {
		return fmt.Errorf("invalid archive directory %q", directory)
	}
	newest, ok := archiveTime(directory, written)
	if !ok {
		return fmt.Errorf("invalid archive name %q", written)
	}
	folder := strings.TrimSuffix(prefix, "/") + "/" + directory + "/"
	parsedPrefix, err := url.Parse(strings.TrimSuffix(prefix, "/") + "/")
	if err != nil {
		return err
	}
	// The directory is a literal name: "a%20b" must not reach the archives of "a b".
	keyPath := parsedPrefix.Path + directory + "/"
	if cloudEnv.Open == nil {
		return errors.New("clean archives: cloud access is not configured")
	}
	client, err := cloudEnv.Open(ctx, region)
	if err != nil {
		return fmt.Errorf("open backup storage: %w", err)
	}

	var deleteErr error
	listErr := client.ListChildren(ctx, folder, func(object cloud.Object) error {
		// The listing's URIs are canonical; the configured prefix need not be.
		parsed, err := url.Parse(object.URI)
		if err != nil || parsed.Host != parsedPrefix.Host {
			return nil
		}
		name, below := strings.CutPrefix(parsed.Path, keyPath)
		if !below {
			return nil
		}
		stamp, ok := archiveTime(directory, name)
		if !ok || newest.Sub(stamp) <= ArchiveAge {
			return nil
		}
		if err := client.DeleteObject(ctx, object.URI); err != nil {
			deleteErr = fmt.Errorf("%s: %w", object.URI, err)
		}
		return deleteErr
	})
	if deleteErr != nil {
		return deleteErr
	}
	if listErr != nil {
		return fmt.Errorf("%s: %w", folder, listErr)
	}
	return nil
}

// archiveTime returns the instant an archive of directory is named for, and
// false for a name opsctl does not write there.
func archiveTime(directory, name string) (time.Time, bool) {
	text, ok := strings.CutSuffix(name, ".tar.zst")
	if !ok {
		return time.Time{}, false
	}
	if directory == "host" {
		text = strings.TrimSuffix(text, ".accounts")
	}
	stamp, err := time.Parse(time.RFC3339Nano, text)
	if err != nil || stamp.UTC().Format(time.RFC3339Nano) != text {
		return time.Time{}, false
	}
	return stamp, true
}
