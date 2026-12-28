package apps_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/opsctl/internal/apps"
)

const (
	pagesOriginError  = "'pages.origin' must be https:// and a lowercase host name, with no port, path, or wildcard"
	pagesPathError    = "'pages.path' must begin and end with /, with only letters, digits, - and _ between slashes, and not be / or be under /api/ or /mcp/"
	pagesMissingError = "'pages' must have both origin and path"
	pagesGuestsError  = "'pages' needs 'guests' to be true"
)

// Each form writes an origin value and a path value as TOML.
var pagesForms = []string{
	"guests = true\n[pages]\norigin = %s\npath = %s",
	"guests = true\npages.origin = %s\npages.path = %s",
	"guests = true\npages = {origin = %s, path = %s}",
}

// R-IATV-TATD
func TestPagesFields(t *testing.T) {
	pages := apps.Pages{"https://example.com", "/visitor/"}
	fields := []string{pages.Origin, pages.Path}
	if fields[0] != "https://example.com" || fields[1] != "/visitor/" {
		t.Fatalf("Pages = %#v", pages)
	}
}

// R-I12O-R4VT
func TestParseManifestWithoutPagesKeysHasNoPages(t *testing.T) {
	for _, guests := range []string{"", "guests = false\n", "guests = true\n"} {
		for _, data := range []string{"", "[pages]", "pages = {}"} {
			manifest, err := apps.ParseManifest([]byte(guests + data))
			if err != nil || manifest.Pages != nil {
				t.Errorf("ParseManifest(%q) = %#v, %v; want nil Pages", guests+data, manifest.Pages, err)
			}
		}
	}
}

// R-IC1S-72K2 R-I12O-R4VT
func TestParseManifestPagesOrigin(t *testing.T) {
	for _, origin := range []string{"https://example.com", "https://www.example.com", "https://localhost", "https://xn--bcher-kva.de"} {
		assertPagesAccepted(t, origin, "/visitor/")
	}
	rejected := []string{"1", "true", "1.0", "1979-05-27", "[]", "{}", "['https://example.com']"}
	for _, origin := range []string{
		"http://example.com", "https://example.com/", "https://example.com:443", "https://*.example.com",
		"https://Example.com", "https://example.com https://example.org", "https://1.2.3.4", "https://",
		"example.com", "*", "null", "",
		"HTTPS://example.com", " https://example.com", "https://example.com ", "https://example.com\n",
		"https://user@example.com", "https://example.com?x", "https://example.com#x", "https://example.com.",
		"https://exa_mple.com", "https://https://example.com",
	} {
		rejected = append(rejected, fmt.Sprintf("%q", origin))
	}
	for _, value := range rejected {
		for _, form := range pagesForms {
			assertHomeError(t, fmt.Sprintf(form, value, "'/visitor/'"), pagesOriginError)
		}
	}
	for _, data := range []string{"[pages.origin]", "[[pages.origin]]", "pages.origin.nested = 1", "[pages]\norigin.nested = 1"} {
		assertHomeError(t, data, pagesOriginError)
	}
}

// R-ID9O-KUAR R-I12O-R4VT
func TestParseManifestPagesPath(t *testing.T) {
	for _, path := range []string{
		"/visitor/", "/v1/open_calls/", "/apix/", "/x/api/",
		"/mcpx/", "/x/mcp/", "/API/", "/Mcp/", "/a-B_9/", "/-/", "/_/",
	} {
		assertPagesAccepted(t, "https://example.com", path)
	}
	rejected := []string{"1", "true", "1.0", "1979-05-27", "[]", "{}", "['/visitor/']"}
	for _, path := range []string{
		"/", "//", "/visitor", "visitor/", "/visitor//x/", "/visitor/../", "/visitor/%2e/", "/visitor/*/",
		"/visitor /", "/api/", "/api/visitor/", "/mcp", "/mcp/", "/mcp/x/", "",
		"/api", "//visitor/", "/visitor//", "/./", "/a.b/", "/é/", "/visitor/?x/", "/visitor/\n", "\n/visitor/",
	} {
		rejected = append(rejected, fmt.Sprintf("%q", path))
	}
	for _, value := range rejected {
		for _, form := range pagesForms {
			assertHomeError(t, fmt.Sprintf(form, "'https://example.com'", value), pagesPathError)
		}
	}
	for _, data := range []string{"[pages.path]", "[[pages.path]]", "pages.path.nested = 1", "[pages]\npath.nested = 1"} {
		assertHomeError(t, data, pagesPathError)
	}
}

// R-IEHK-YM1G
func TestParseManifestPagesNeedsBothKeysAndGuests(t *testing.T) {
	for _, guests := range []string{"", "guests = false\n", "guests = true\n"} {
		for _, key := range []string{"origin = 'https://example.com'", "path = '/visitor/'"} {
			for _, form := range []string{"[pages]\n%s", "pages.%s", "pages = {%s}"} {
				assertHomeError(t, guests+fmt.Sprintf(form, key), pagesMissingError)
			}
		}
	}
	const pages = "pages = {origin = 'https://example.com', path = '/visitor/'}\n"
	for _, data := range []string{
		pages, "guests = false\n" + pages, pages + "guests = false",
		"[pages]\norigin = 'https://example.com'\npath = '/visitor/'",
		"pages.origin = 'https://example.com'\npages.path = '/visitor/'",
	} {
		assertHomeError(t, data, pagesGuestsError)
	}
	manifest, err := apps.ParseManifest([]byte(pages + "guests = true"))
	if err != nil || manifest.Pages == nil {
		t.Fatalf("guests after pages: %#v, %v", manifest, err)
	}
}

// R-IFPH-CDS5
func TestParseManifestRejectsUnknownPagesKeys(t *testing.T) {
	const unknown = "'pages.%s' is not allowed; the pages keys are origin and path"
	for _, key := range []string{"credentials", "paths", "Origin", "Unknown Key"} {
		for _, value := range []string{"'x'", "1", "true", "[]", "{}", "{nested = 1}"} {
			for _, form := range []string{
				"guests = true\n[pages]\norigin = 'https://example.com'\npath = '/visitor/'\n%q = %s",
				"guests = true\npages.origin = 'https://example.com'\npages.path = '/visitor/'\npages.%q = %s",
				"guests = true\npages = {origin = 'https://example.com', path = '/visitor/', %q = %s}",
				"pages = {%q = %s}",
			} {
				assertHomeError(t, fmt.Sprintf(form, key, value), fmt.Sprintf(unknown, key))
			}
		}
	}
	for _, data := range []string{"[pages.credentials]", "[[pages.credentials]]", "pages.credentials.nested = 1", "[pages]\ncredentials.nested = 1"} {
		assertHomeError(t, data, fmt.Sprintf(unknown, "credentials"))
	}
}

// R-IGXD-Q5IU
func TestPagesErrorOrder(t *testing.T) {
	const (
		origin = "origin = 'https://example.com'"
		path   = "path = '/visitor/'"
		aa     = "'pages.aa' is not allowed; the pages keys are origin and path"
	)
	for _, test := range []struct {
		keys []string
		want string
	}{
		{[]string{"origin = '*'", "path = '/'"}, pagesOriginError},
		{[]string{"origin = '*'"}, pagesOriginError},
		{[]string{"origin = '*'", "zz = 1"}, pagesOriginError},
		{[]string{"origin = '*'", path}, pagesOriginError},
		{[]string{"path = '/'"}, pagesPathError},
		{[]string{"path = '/'", "zz = 1"}, pagesPathError},
		{[]string{origin, "path = '/'"}, pagesPathError},
		{[]string{origin, "zz = 1"}, pagesMissingError},
		{[]string{path, "zz = 1"}, pagesMissingError},
		{[]string{origin}, pagesMissingError},
		{[]string{origin, path, "zz = 1", "aa = 1"}, aa},
		{[]string{origin, path, "aa = 1", "Z = 1"}, "'pages.Z' is not allowed; the pages keys are origin and path"},
		{[]string{origin, path, "aa = 1"}, aa},
	} {
		forward, backward := "[pages]", "[pages]"
		for index, key := range test.keys {
			forward += "\n" + key
			backward += "\n" + test.keys[len(test.keys)-1-index]
		}
		assertHomeError(t, forward, test.want)
		assertHomeError(t, backward, test.want)
	}
}

// Every one of these is a fault in a manifest that does not set guests.
var pagesFaults = []struct{ data, want string }{
	{"pages = {origin = '*'}", pagesOriginError},
	{"pages = {origin = 'https://example.com', path = '/'}", pagesPathError},
	{"pages = {origin = 'https://example.com'}", pagesMissingError},
	{"pages = {origin = 'https://example.com', path = '/visitor/', zz = 1}", "'pages.zz' is not allowed; the pages keys are origin and path"},
	{"pages = {origin = 'https://example.com', path = '/visitor/'}", pagesGuestsError},
}

// R-IGXD-Q5IU
func TestOtherErrorsPrecedePagesErrors(t *testing.T) {
	for _, other := range []string{
		"port = 1", "app = 'host'", "app = 3", "description = 3", "description = \"\\n\"", "description = \"\\t\"",
		"default = 'yes'", "mcp = 3", "guests = 3", "secrets = 3", "secrets = [3]", "env = {MODE = 3}",
		"resources = 1", "home = 1",
	} {
		_, baseline := apps.ParseManifest([]byte(other))
		if baseline == nil {
			t.Fatalf("fault fixture %q accepted", other)
		}
		for _, pages := range pagesFaults {
			for _, data := range []string{other + "\n" + pages.data, pages.data + "\n" + other} {
				manifest, combined := apps.ParseManifest([]byte(data))
				assertEmptyResourceFailure(t, manifest)
				if combined == nil || manifestErrorDetail(combined.Error()) != manifestErrorDetail(baseline.Error()) {
					t.Errorf("ParseManifest(%q) = %v; want %v", data, combined, baseline)
				}
			}
		}
	}
}

// R-IGXD-Q5IU
func TestPagesErrorsPrecedeLaterErrors(t *testing.T) {
	for _, later := range []string{
		"database = {engine = 'postgres', path = 'state/db'}", "database = {}",
		"database = 1", "database = [{engine = 'sqlite', path = 'state/db'}]",
		"database = {engine = 'sqlite', path = '../db'}", "database = {engine = 'sqlite', path = 3}",
		"resources = {slice = 'edge'}", "resources = {memory_max = 'bad'}", "resources = {go_memory_limit = 'bad'}",
		"resources = {go_memory_limit = '129M'}", "resources = {cpu_weight = 0}", "resources = {delegate = 1}",
		"resources = {oom_policy = 'stop'}", "resources = {unknown = 1}",
		"home = {group = 'apps'}", "home = {title = 1}", "mcp = true",
	} {
		if _, err := apps.ParseManifest([]byte(later)); err == nil {
			t.Fatalf("fault fixture %q accepted", later)
		}
		for _, pages := range pagesFaults {
			assertHomeError(t, later+"\n"+pages.data, pages.want)
			assertHomeError(t, pages.data+"\n"+later, pages.want)
		}
	}
	const database = "[database]\nengine = 'sqlite'\npath = 'state/db'\n"
	for _, later := range []string{
		"[[database]]", "[[database]]\nengine = 'sqlite'\npath = 'state/db'", "[[database.path]]", "[[database.engine]]",
		database + "[[database]]", database + "[[database.path]]", database + "[[database.engine]]",
	} {
		if _, err := apps.ParseManifest([]byte(later)); err == nil {
			t.Fatalf("fault fixture %q accepted", later)
		}
		for _, pages := range pagesFaults {
			// A key after a table header belongs to that table, so [pages] needs its own.
			keys := strings.TrimSuffix(strings.TrimPrefix(pages.data, "pages = {"), "}")
			table := "[pages]\n" + strings.ReplaceAll(keys, ", ", "\n")
			assertHomeError(t, later+"\n"+table, pages.want)
			assertHomeError(t, table+"\n"+later, pages.want)
		}
	}
}

func assertPagesAccepted(t *testing.T, origin, path string) {
	t.Helper()
	for _, form := range pagesForms {
		data := fmt.Sprintf(form, fmt.Sprintf("%q", origin), fmt.Sprintf("%q", path))
		manifest, err := apps.ParseManifest([]byte(data))
		if err != nil || manifest.Pages == nil || *manifest.Pages != (apps.Pages{Origin: origin, Path: path}) {
			t.Errorf("ParseManifest(%q) = %#v, %v", data, manifest.Pages, err)
		}
	}
}
