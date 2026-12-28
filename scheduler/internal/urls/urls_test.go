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

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// servicesFile lists services, each given as its name, a space and its address.
func servicesFile(t *testing.T, list ...string) string {
	t.Helper()
	var entries []string
	for _, item := range list {
		name, address, _ := strings.Cut(item, " ")
		entries = append(entries, `{"name":"`+name+`","url":"`+address+`","description":"","socket":"/unused","enabled":true,"mcp":false}`)
	}
	path := filepath.Join(t.TempDir(), "services.json")
	write(t, path, `{"services":[`+strings.Join(entries, ",")+`]}`)
	return path
}

func request(host string, proto ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/owner?booking=a%20b&x=1", nil)
	r.Host = host
	for _, p := range proto {
		r.Header.Add("X-Forwarded-Proto", p)
	}
	return r
}

// R-RBFY-71II
func TestDeclarations(t *testing.T) {
	const line string = urls.CrossOrigin
	if line == "" || strings.Contains(line, "\n") {
		t.Fatalf("%q", line)
	}
	onRequest := []func(*http.Request, string) string{urls.Auth, urls.SignIn}
	onServices := []func(string) string{urls.Own}
	onTwo := []func(string, string) string{urls.Calendar, urls.Confirm, urls.Cancel, urls.Entry}

	path := servicesFile(t, "auth https://auth.example.test", "scheduler https://scheduler.example.test")
	r := request("scheduler.example.test")
	for _, f := range onRequest {
		if !strings.HasPrefix(f(r, path), "https://auth.example.test") {
			t.Fatal(f(r, path))
		}
	}
	if urls.SameOrigin(r) {
		t.Fatal("no origin")
	}
	for _, f := range onServices {
		if f(path) == "" {
			t.Fatal("empty address")
		}
	}
	for _, f := range onTwo {
		if !strings.HasPrefix(f("https://a.test", "b"), "https://a.test/") {
			t.Fatal(f("https://a.test", "b"))
		}
	}
	if !strings.HasPrefix(urls.Details("https://a.test", "b", "c", "d"), "https://a.test/") {
		t.Fatal("details")
	}
	for _, address := range []string{urls.SiteEntry("https://a.test/", "b"), urls.SiteFailed("https://a.test/")} {
		if !strings.HasPrefix(address, "https://a.test/") {
			t.Fatal(address)
		}
	}
}

// R-FWGJ-QAE7
func TestAuthAndSignIn(t *testing.T) {
	unusable := []string{
		"",
		filepath.Join(t.TempDir(), "missing"),
		servicesFile(t, "scheduler https://scheduler.example.test"),
		servicesFile(t, "auth "),
	}
	configured := servicesFile(t, "auth https://identity.example.test/")
	for _, tc := range []struct {
		host, scheme, auth string
		proto              []string
	}{
		{"scheduler.example.test", "https", "https://auth.example.test", []string{"https"}},
		{"scheduler.example.test:8443", "http", "http://auth.example.test", []string{"HTTP"}},
		{"SCHEDULER.example.test", "http", "http://auth.example.test", []string{"http", "https"}},
		{"scheduler.example.test", "https", "https://auth.example.test", []string{"https", "http"}},
		{"scheduler.example.test", "https", "https://auth.example.test", nil},
		{"scheduler.example.test", "https", "https://auth.example.test", []string{"ftp"}},
		{"example.test:80", "https", "https://auth.example.test", nil},
		{"myscheduler.example.test", "https", "https://auth.myscheduler.example.test", nil},
	} {
		r := request(tc.host, tc.proto...)
		back := "/?return=" + url.QueryEscape(tc.scheme+"://"+tc.host+"/owner?booking=a%20b&x=1")
		for _, path := range unusable {
			if got := urls.Auth(r, path); got != tc.auth {
				t.Errorf("%s %v: %q, want %q", tc.host, tc.proto, got, tc.auth)
			}
			if got := urls.SignIn(r, path); got != tc.auth+back {
				t.Errorf("%s %v: %q", tc.host, tc.proto, got)
			}
		}
		if got := urls.Auth(r, configured); got != "https://identity.example.test" {
			t.Errorf("configured: %q", got)
		}
		if got := urls.SignIn(r, configured); got != "https://identity.example.test"+back {
			t.Errorf("configured: %q", got)
		}
	}
}

// R-FXOG-424W
func TestSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		proto   string
		origins []string
		want    bool
	}{
		{"https", []string{"https://scheduler.example.test:8443"}, true},
		{"HTTP", []string{"http://scheduler.example.test:8443"}, true},
		{"", []string{"https://scheduler.example.test:8443"}, true},
		{"https", nil, false},
		{"https", []string{""}, false},
		{"https", []string{"null"}, false},
		{"https", []string{"https://sites.example.test:8443"}, false},
		{"https", []string{"https://scheduler.example.test"}, false},
		{"https", []string{"http://scheduler.example.test:8443"}, false},
		{"https", []string{"https://Scheduler.example.test:8443"}, false},
		{"https", []string{"https://scheduler.example.test:8443/"}, false},
		{"https", []string{"https://scheduler.example.test:8443", "https://scheduler.example.test:8443"}, false},
		{"https", []string{"https://scheduler.example.test:8443", "https://sites.example.test"}, false},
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

// R-4Y28-94TB
func TestOwn(t *testing.T) {
	path := servicesFile(t, "scheduler https://scheduler.example.test/")
	if got := urls.Own(path); got != "https://scheduler.example.test" {
		t.Fatal(got)
	}
	// The same path is read again at each call.
	write(t, path, `{"services":[{"name":"scheduler","url":"https://moved.example.test","description":"","socket":"/unused","enabled":true,"mcp":true}]}`)
	if got := urls.Own(path); got != "https://moved.example.test" {
		t.Fatal(got)
	}
	write(t, path, `{bad`)
	for _, p := range []string{path, "", filepath.Join(t.TempDir(), "missing"), servicesFile(t, "auth https://auth.example.test")} {
		if urls.Own(p) != "" {
			t.Fatalf("%q answers", p)
		}
	}
}

// R-G048-VLMA
func TestPageAddresses(t *testing.T) {
	const base = "https://scheduler.example.test"
	for _, tc := range []struct{ got, want string }{
		{urls.Calendar(base, ""), base + "/"},
		{urls.Calendar(base, "America/Chicago"), base + "/?zone=America%2FChicago"},
		{urls.Calendar("", "Etc/GMT+5"), "/?zone=Etc%2FGMT%2B5"},
		{urls.Details(base, "2027-01-04T16:00:00Z", "America/Chicago", ""), base + "/details?time=2027-01-04T16%3A00%3A00Z&zone=America%2FChicago"},
		{urls.Details("", "a&b", "c d", "e=f"), "/details?time=a%26b&zone=c+d&fix=e%3Df"},
		{urls.Confirm(base, "a&b c"), base + "/confirm?k=a%26b+c"},
		{urls.Cancel(base, "a&b c"), base + "/cancel?k=a%26b+c"},
	} {
		if tc.got != tc.want {
			t.Errorf("%q, want %q", tc.got, tc.want)
		}
	}
}

// R-C8Y3-V0EH
func TestEntryAddress(t *testing.T) {
	const base = "https://scheduler.example.test"
	for _, tc := range []struct{ got, want string }{
		{urls.Entry(base, "a&b c"), base + "/video-call.ics?k=a%26b+c"},
		{urls.Entry("", "plain"), "/video-call.ics?k=plain"},
	} {
		if tc.got != tc.want {
			t.Errorf("%q, want %q", tc.got, tc.want)
		}
	}
}

// R-TCLX-5A06
func TestSiteAddresses(t *testing.T) {
	const site = "https://example.com/schedule/"
	for _, tc := range []struct{ got, want string }{
		{urls.SiteEntry(site, "plain"), site + "calendar/#k=plain"},
		{urls.SiteEntry(site, "a&b c"), site + "calendar/#k=a%26b+c"},
		{urls.SiteFailed(site), site + "calendar/#failed"},
	} {
		if tc.got != tc.want {
			t.Errorf("%q, want %q", tc.got, tc.want)
		}
	}
}
