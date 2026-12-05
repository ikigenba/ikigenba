package valid

import (
	"path"
	"regexp"
	"strings"
)

// Protected account input limits, in bytes.
const (
	MaxNewSlug    = 31
	MaxSourcePath = 512
)

var shortPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// NewSlug checks a new account slug, leaving room for its protected user's underscore.
func NewSlug(s string) error {
	if err := Slug(s); err != nil {
		return err
	}
	if len(s) > MaxNewSlug {
		return ErrSlug
	}
	return nil
}

// Short checks a short group name.
func Short(s string) error {
	if len(s) > 30 || !shortPattern.MatchString(s) {
		return ErrName
	}
	return nil
}

// GroupName constructs a full Linux group name.
func GroupName(slug, short string) (string, error) {
	if err := Slug(slug); err != nil {
		return "", err
	}
	if Short(short) != nil || len(slug)+1+len(short) > 32 {
		return "", ErrName
	}
	return slug + "_" + short, nil
}

// ProgramName checks the name of an installed protected program.
func ProgramName(s string) error {
	if len(s) > 32 || !shortPattern.MatchString(s) {
		return ErrName
	}
	return nil
}

// SourcePath checks a clean absolute path inside the installing user's home.
func SourcePath(user, p string) error {
	if Name(user) != nil {
		return ErrPath
	}
	prefix := "/home/" + user + "/"
	if len(p) <= len(prefix) || !strings.HasPrefix(p, prefix) {
		return ErrPath
	}
	if !pathTextFits(p, MaxSourcePath) || path.Clean(p) != p {
		return ErrPath
	}
	return nil
}
