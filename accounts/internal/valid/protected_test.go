package valid_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// R-91N7-UQ5D R-92V4-8HW2
func TestNewSlugValidatesLegacyBoundary(t *testing.T) {
	_ = [1]func(string) error{valid.NewSlug}
	const limit uint16 = valid.MaxNewSlug
	if limit != 31 {
		t.Fatalf("new slug limit = %d", limit)
	}
	legacy := strings.Repeat("a", 32)
	if err := valid.Slug(legacy); err != nil {
		t.Fatalf("legacy slug: %v", err)
	}
	for _, tc := range []struct {
		slug string
		err  error
	}{
		{"acme", nil}, {strings.Repeat("a", 31), nil}, {legacy, valid.ErrSlug},
		{strings.Repeat("a", 33), valid.ErrSlug}, {"", valid.ErrSlug}, {"Acme", valid.ErrSlug},
		{"acme-", valid.ErrSlug}, {"www", valid.ErrReserved}, {"protected", valid.ErrReserved},
		{"host" + strings.Repeat("1", 28), valid.ErrReserved},
	} {
		if got := valid.NewSlug(tc.slug); !errors.Is(got, tc.err) {
			t.Errorf("NewSlug(%q) = %v, want %v", tc.slug, got, tc.err)
		}
	}
}

// R-UL6P-DGAE, R-UMEL-R813.
func TestFileName(t *testing.T) {
	_ = [1]func(string) error{valid.FileName}
	const limit uint16 = valid.MaxFileName
	if limit != 255 {
		t.Fatalf("file name limit = %d, want 255", limit)
	}
	for _, name := range []string{
		"ledger", "ledger.v2", ".x", "...", "-x", "a b", "R&D <draft>", "café",
		"a\nb", "a\xff", strings.Repeat("a", 255), strings.Repeat("é", 127) + "a",
	} {
		if err := valid.FileName(name); err != nil {
			t.Errorf("FileName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{
		"", ".", "..", "/", "a/b", "/a", "a/", "../x", "\x00", "a\x00b",
		strings.Repeat("a", 256), strings.Repeat("é", 128),
	} {
		if err := valid.FileName(name); !errors.Is(err, valid.ErrName) {
			t.Errorf("FileName(%q) = %v, want ErrName", name, err)
		}
	}
	for value := range 256 {
		name := string([]byte{'a', byte(value), 'b'})
		var want error
		if value == 0 || value == '/' {
			want = valid.ErrName
		}
		if err := valid.FileName(name); !errors.Is(err, want) {
			t.Errorf("FileName(%q) = %v, want %v", name, err, want)
		}
	}
}
