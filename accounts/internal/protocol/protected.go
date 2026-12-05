package protocol

import (
	"cmp"
	"slices"
)

// Protected program states carried over the wire.
const (
	ProgramInstalling = "installing"
	ProgramInstalled  = "installed"
	ProgramRemoving   = "removing"
)

// Reasons for a protected account or program action failure.
const (
	ReasonNoSource    = "no_source"
	ReasonNotRegular  = "not_regular"
	ReasonOutsideHome = "outside_home"
	ReasonTooLarge    = "too_large"
	ReasonNoGroup     = "no_group"
	ReasonNotBackedUp = "not_backed_up"
	ReasonFailed      = "failed"
)

// Protected program limits.
const (
	MaxProgramBytes = 200 * 1000 * 1000
	MaxGroups       = 40
	MaxPrograms     = 20
	MaxProtected    = 50
)

// Group describes a protected program group or an admin-created group.
type Group struct {
	Name    string   `json:"name"`
	GID     int64    `json:"gid"`
	Members []string `json:"members"`
}

// Program describes the desired protected program and its last requested action.
type Program struct {
	Name       string `json:"name"`
	Group      string `json:"group"`
	Data       string `json:"data"`
	Generation int64  `json:"generation"`
	State      string `json:"state"`
	SourceUID  int64  `json:"source_uid"`
	SourcePath string `json:"source_path"`
	Discard    bool   `json:"discard"`
}

// Protected reports the outcome of reconciling an account's protected state.
type Protected struct {
	GID      int64           `json:"gid"`
	Reason   string          `json:"reason"`
	Programs []ProgramReport `json:"programs"`
}

// ProgramReport reports the installed digest and last action for a program.
type ProgramReport struct {
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	Generation int64  `json:"generation"`
	Reason     string `json:"reason"`
}

func boundProtected(entries []Protected) []Protected {
	result := boundUnique(entries, MaxProtected, func(entry Protected) (int64, bool) {
		return entry.GID, entry.GID > 0
	})
	for i := range result {
		entry := &result[i]
		entry.Reason = boundReason(entry.Reason)
		entry.Programs = boundUnique(entry.Programs, MaxPrograms, func(program ProgramReport) (string, bool) {
			return program.Name, validReportName(program.Name) &&
				(program.SHA256 == "" || len(program.SHA256) == 64 && ValidTemplateCommit(program.SHA256))
		})
		for j := range entry.Programs {
			program := &entry.Programs[j]
			program.Reason = boundReason(program.Reason)
		}
	}
	return result
}

// boundUnique keeps the first valid entry for each of the lowest keys.
func boundUnique[T any, K cmp.Ordered](entries []T, limit int, key func(T) (K, bool)) []T {
	if entries == nil {
		return nil
	}
	result := make([]T, 0, min(len(entries), limit))
	for _, entry := range entries {
		value, valid := key(entry)
		if !valid {
			continue
		}
		index, found := slices.BinarySearchFunc(result, value, func(other T, target K) int {
			otherKey, _ := key(other)
			return cmp.Compare(otherKey, target)
		})
		if found || index == limit {
			continue
		}
		if len(result) == limit {
			result = result[:limit-1]
		}
		result = slices.Insert(result, index, entry)
	}
	return result
}

func validReportName(name string) bool {
	if len(name) < 1 || len(name) > 32 {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if (b < 'a' || b > 'z') && (b < '0' || b > '9') && b != '-' {
			return false
		}
	}
	return true
}

func boundReason(reason string) string {
	switch reason {
	case "", ReasonNoSource, ReasonNotRegular, ReasonOutsideHome, ReasonTooLarge, ReasonNoGroup, ReasonNotBackedUp, ReasonFailed:
		return reason
	default:
		return ReasonFailed
	}
}
