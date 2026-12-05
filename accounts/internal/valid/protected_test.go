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

// R-9430-M9MR.
func TestProtectedValidatorSignatures(t *testing.T) {
	_ = struct {
		Short, ProgramName func(string) error
		GroupName          func(string, string) (string, error)
		SourcePath         func(string, string) error
	}{valid.Short, valid.ProgramName, valid.GroupName, valid.SourcePath}
	const limit uint16 = valid.MaxSourcePath
	if limit != 512 {
		t.Fatalf("source path limit = %d", limit)
	}
}

// R-95AX-01DG R-97QP-RKUU
func TestProtectedNameFormats(t *testing.T) {
	for _, name := range []string{"books", "b", "2fa", "ledger-viewers", "7z", "a--b", "root", strings.Repeat("a", 30)} {
		if valid.Short(name) != nil || valid.ProgramName(name) != nil {
			t.Errorf("both validators must accept %q", name)
		}
	}
	for _, name := range []string{"", "-books", "books-", "Books", "bo_oks", "bo.oks", "bo oks", "bo/oks", "..", "é"} {
		if !errors.Is(valid.Short(name), valid.ErrName) || !errors.Is(valid.ProgramName(name), valid.ErrName) {
			t.Errorf("both validators must refuse %q with ErrName", name)
		}
	}
	for _, length := range []int{31, 32} {
		name := strings.Repeat("a", length)
		if !errors.Is(valid.Short(name), valid.ErrName) || valid.ProgramName(name) != nil {
			t.Errorf("only ProgramName must accept a %d byte name", length)
		}
	}
	if !errors.Is(valid.ProgramName(strings.Repeat("a", 33)), valid.ErrName) {
		t.Error("ProgramName accepted a 33 byte name")
	}
}

// R-69OR-ZRQJ
func TestGroupName(t *testing.T) {
	slug26 := strings.Repeat("a", 26)
	for _, tc := range []struct {
		slug, short, name string
		err               error
	}{
		{"acme", "books", "acme_books", nil},
		{"mg", "ledger-viewer", "mg_ledger-viewer", nil},
		{"a", strings.Repeat("b", 30), "a_" + strings.Repeat("b", 30), nil},
		{slug26, "books", slug26 + "_books", nil},
		{slug26, "books2", "", valid.ErrName},
		{"acme", "Books", "", valid.ErrName},
		{"acme", "bo_oks", "", valid.ErrName},
		{"Acme", "books", "", valid.ErrSlug},
		{"www", "books", "", valid.ErrReserved},
		{"www", "Books", "", valid.ErrReserved},
		{strings.Repeat("a", 32), "b", "", valid.ErrName},
	} {
		if name, err := valid.GroupName(tc.slug, tc.short); name != tc.name || !errors.Is(err, tc.err) {
			t.Errorf("GroupName(%q, %q) = %q, %v, want %q, %v", tc.slug, tc.short, name, err, tc.name, tc.err)
		}
	}
}

// R-98YM-5CLJ
func TestSourcePath(t *testing.T) {
	const home = "/home/bugs/"
	ascii := home + strings.Repeat("a", 510-len(home))
	escaped := home + strings.Repeat("&", 83) + "a"
	for _, path := range []string{"/home/bugs/build/ledger", "/home/bugs/a b/R&D", home + "café", ascii, escaped} {
		if err := valid.SourcePath("bugs", path); err != nil {
			t.Errorf("SourcePath refused valid fixture %q: %v", path, err)
		}
	}
	for _, path := range []string{
		"", "/home/bugs", "/home/bugs/", "/home/bugsy/x", "/home/daffy/x", "home/bugs/x",
		"/home/bugs/../daffy/x", "/home/bugs//x", "/home/bugs/./x", "/home/bugs/x/",
		"/etc/passwd", home + "x\n", home + "x\t", home + "x\x00", home + "x\x7f",
		home + "x\xff", ascii + "a", escaped + "a",
	} {
		if err := valid.SourcePath("bugs", path); !errors.Is(err, valid.ErrPath) {
			t.Errorf("SourcePath(%q) = %v, want ErrPath", path, err)
		}
	}
	for _, user := range []string{"Bugs", "root", "_acme", "protected"} {
		if err := valid.SourcePath(user, "/home/"+user+"/x"); !errors.Is(err, valid.ErrPath) {
			t.Errorf("SourcePath(%q, ...) = %v, want ErrPath", user, err)
		}
	}
}
