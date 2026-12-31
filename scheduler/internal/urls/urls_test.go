package urls_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
)

// servicesFile lists one service.
func servicesFile(t *testing.T, name, address string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "services.json")
	body := `{"services":[{"name":"` + name + `","url":"` + address + `","description":"","socket":"/unused","enabled":true,"mcp":false}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func request(host, proto string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/owner?booking=a%20b&x=1", nil)
	r.Host = host
	if proto != "" {
		r.Header.Set("X-Forwarded-Proto", proto)
	}
	return r
}

// The tests below use every function the same requirement declares.
//
// R-7BQH-PY04
func TestCrossOrigin(t *testing.T) {
	const line string = urls.CrossOrigin
	if line == "" || strings.Contains(line, "\n") {
		t.Fatalf("%q", line)
	}
}

// R-7BQH-PY04 R-LPVO-SXKZ
func TestAuthAndSignIn(t *testing.T) {
	configured := servicesFile(t, "auth", "https://identity.example.test/")
	missing := filepath.Join(t.TempDir(), "missing")
	other := servicesFile(t, "scheduler", "https://scheduler.example.test")
	for _, tc := range []struct{ host, proto, path, origin, auth string }{
		{"scheduler.example.test:8443", "https", configured, "https://scheduler.example.test:8443", "https://identity.example.test"},
		{"scheduler.example.test:8443", "https", other, "https://scheduler.example.test:8443", "https://auth.example.test"},
		{"scheduler.example.test", "http", missing, "http://scheduler.example.test", "http://auth.example.test"},
		{"example.test", "", missing, "https://example.test", "https://auth.example.test"},
	} {
		r := request(tc.host, tc.proto)
		if got := urls.Auth(r, tc.path); got != tc.auth {
			t.Errorf("%s: %q, want %q", tc.host, got, tc.auth)
		}
		want := tc.auth + "/?return=" + url.QueryEscape(tc.origin+"/owner?booking=a%20b&x=1")
		if got := urls.SignIn(r, tc.path); got != want {
			t.Errorf("%s: %q, want %q", tc.host, got, want)
		}
	}
}

// R-7BQH-PY04 R-LR3L-6PBO
func TestSameOrigin(t *testing.T) {
	const own = "https://scheduler.example.test:8443"
	for _, tc := range []struct {
		proto   string
		origins []string
		want    bool
	}{
		{"https", []string{own}, true},
		{"", []string{own}, true},
		{"http", []string{"http://scheduler.example.test:8443"}, true},
		{"http", []string{own}, false},
		{"https", nil, false},
		{"https", []string{"null"}, false},
		{"https", []string{"https://sites.example.test:8443"}, false},
		{"https", []string{"https://scheduler.example.test"}, false},
		{"https", []string{own, own}, false},
	} {
		r := request("scheduler.example.test:8443", tc.proto)
		for _, o := range tc.origins {
			r.Header.Add("Origin", o)
		}
		if got := urls.SameOrigin(r); got != tc.want {
			t.Errorf("%q %q: %v", tc.proto, tc.origins, got)
		}
	}
}

// R-7BQH-PY04 R-LONS-F5UA
func TestSiteAddresses(t *testing.T) {
	const site = "https://example.com/schedule/"
	for _, tc := range []struct{ got, want string }{
		{urls.SiteCalendar(site, ""), site},
		{urls.SiteCalendar(site, "Etc/GMT+5"), site + "?zone=Etc%2FGMT%2B5"},
		{urls.SiteDetails(site, "2027-01-04T16:00:00Z", "", ""), site + "#time=2027-01-04T16%3A00%3A00Z"},
		{urls.SiteDetails(site, "2027-01-04T16:00:00Z", "America/Chicago", "a&b"), site + "?zone=America%2FChicago#time=2027-01-04T16%3A00%3A00Z&fix=a%26b"},
		{urls.SiteConfirm(site, "a&b"), site + "confirm/#k=a%26b"},
		{urls.SiteCancel(site, "a&b"), site + "cancel/#k=a%26b"},
		{urls.SiteEntry(site, "a&b"), site + "calendar/#k=a%26b"},
		{urls.SiteFailed(site), site + "calendar/#failed"},
	} {
		if tc.got != tc.want {
			t.Errorf("%q, want %q", tc.got, tc.want)
		}
	}
}
