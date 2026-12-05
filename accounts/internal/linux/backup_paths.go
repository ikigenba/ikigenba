package linux

import (
	"encoding/json"
	"strings"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

const protectedDatabasePrefix = "protected/"

func validBackupDatabasePath(path string) bool {
	if relative, protected := strings.CutPrefix(path, protectedDatabasePrefix); protected {
		if len(path) > protocol.MaxDatabasePath-2 || valid.DatabasePath(relative) != nil {
			return false
		}
		encoded, _ := json.Marshal(path)
		return len(encoded) <= protocol.MaxDatabasePath
	}
	return valid.DatabasePath(path) == nil
}

func backupDatabaseHostPath(slug, path string) string {
	if relative, protected := strings.CutPrefix(path, protectedDatabasePrefix); protected {
		return ProtectedRoot + "/" + slug + "/" + relative
	}
	return "/srv/" + slug + "/" + path
}

func backupDatabaseReplicaPath(slug, path string) string {
	if strings.HasPrefix(path, protectedDatabasePrefix) {
		return protocol.AccountPrefix(slug) + path
	}
	return protocol.DataPrefix(slug) + "/" + strings.TrimPrefix(path, "data/")
}
