package linux

import (
	"strings"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func backupDatabaseHostPath(slug, path string) string {
	return "/srv/" + slug + "/" + path
}

func backupDatabaseReplicaPath(slug, path string) string {
	return protocol.DataPrefix(slug) + "/" + strings.TrimPrefix(path, "data/")
}
