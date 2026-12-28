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

// R-30TP-DVWH
func TestDeclarations(t *testing.T) {
	const line string = urls.CrossOrigin
	if line == "" || strings.Contains(line, "\n") {
		t.Fatalf("%q", line)
	}
	onRequest := []func(*http.Request, string) string{urls.Auth, urls.SignIn}
	onTwo := []func(string, string) string{urls.Calendar, urls.SiteCalendar, urls.SiteConfirm, urls.SiteCancel, urls.SiteEntry}
	onOne := []func(string) string{urls.SiteFailed}

	path := servicesFile(t, "auth https://auth.example.test")
	r := request("scheduler.example.test")
	for _, f := range onRequest {
		if !strings.HasPrefix(f(r, path), "https://auth.example.test") {
			t.Fatal(f(r, path))
		}
	}
	if urls.SameOrigin(r) {
		t.Fatal("no origin")
	}
	for _, f := range onTwo {
		if !strings.HasPrefix(f("https://a.test/", "b"), "https://a.test/") {
			t.Fatal(f("https://a.test/", "b"))
		}
	}
	for _, f := range onOne {
		if !strings.HasPrefix(f("https://a.test/"), "https://a.test/") {
			t.Fatal(f("https://a.test/"))
		}
	}
	for _, f := range []func(string, string, string, string) string{urls.Details} {
		if !strings.HasPrefix(f("https://a.test", "b", "c", "d"), "https://a.test/") {
			t.Fatal(f("https://a.test", "b", "c", "d"))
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

// R-321L-RNN6
func TestPageAddresses(t *testing.T) {
	const base = "https://scheduler.example.test"
	for _, tc := range []struct{ got, want string }{
		{urls.Calendar(base, ""), base + "/"},
		{urls.Calendar(base, "America/Chicago"), base + "/?zone=America%2FChicago"},
		{urls.Calendar("", "Etc/GMT+5"), "/?zone=Etc%2FGMT%2B5"},
		{urls.Details(base, "2027-01-04T16:00:00Z", "America/Chicago", ""), base + "/details?time=2027-01-04T16%3A00%3A00Z&zone=America%2FChicago"},
		{urls.Details("", "a&b", "c d", "e=f"), "/details?time=a%26b&zone=c+d&fix=e%3Df"},
	} {
		if tc.got != tc.want {
			t.Errorf("%q, want %q", tc.got, tc.want)
		}
	}
}

// R-339I-5FDV
func TestSitePages(t *testing.T) {
	const site = "https://example.com/schedule/"
	for _, tc := range []struct{ got, want string }{
		{urls.SiteCalendar(site, ""), site},
		{urls.SiteCalendar(site, "America/Chicago"), site + "?zone=America%2FChicago"},
		{urls.SiteCalendar(site, "Etc/GMT+5"), site + "?zone=Etc%2FGMT%2B5"},
		{urls.SiteConfirm(site, "plain"), site + "confirm/#k=plain"},
		{urls.SiteConfirm(site, "a&b c"), site + "confirm/#k=a%26b+c"},
		{urls.SiteCancel(site, "plain"), site + "cancel/#k=plain"},
		{urls.SiteCancel(site, "a&b c"), site + "cancel/#k=a%26b+c"},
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
