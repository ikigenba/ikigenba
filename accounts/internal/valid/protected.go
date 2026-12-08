package valid

import "strings"

// Protected account input limits, in bytes.
const (
	MaxNewSlug  = 31
	MaxFileName = 255
)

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

// FileName checks one bare filename by its bytes.
func FileName(name string) error {
	if len(name) == 0 || len(name) > MaxFileName || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return ErrName
	}
	return nil
}
