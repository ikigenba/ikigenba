package pages_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/pages"
)

const (
	_        = pages.ServiceName
	_ string = pages.Description
)

// banner is the config's: it shows the user it was given, and has a trail that no
// page keeps.
func banner(u page.User) page.Banner {
	return page.Banner{
		Service: "mailbox", Release: "a release", Commit: "a commit", Home: "https://home.example.test",
		Email: u.Email, ProfileURL: u.ProfileURL, LogoutURL: u.LogoutURL,
		Trail: []page.Level{{Name: "elsewhere", URL: "/elsewhere"}},
	}
}

func render(t *testing.T, name string, data any) string {
	t.Helper()
	templates, err := page.Templates().ParseFS(mailbox.Assets(), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, name, data); err != nil {
		t.Fatal(err)
	}
	return body.String()
}

func do(h http.Handler, method, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = "mailbox.example.test"
	r.Header.Set("X-User-Email", "ann@example.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// shown is the banner of a page for the user of do.
func shown(trail ...page.Level) page.Banner {
	b := banner(page.User{Email: "ann@example.test", ProfileURL: "https://auth.example.test/", LogoutURL: "https://auth.example.test/logout"})
	b.Trail = trail
	return b
}

// R-5HNR-F28B
func TestConstants(t *testing.T) {
	if pages.ServiceName != "mailbox" {
		t.Errorf("ServiceName is %q", pages.ServiceName)
	}
	if pages.Description == "" || strings.ContainsFunc(pages.Description, func(c rune) bool { return c == '"' || c == '\\' || unicode.IsControl(c) }) {
		t.Errorf("Description is %q", pages.Description)
	}
}

// R-5IVN-STZ0, R-5LBG-KDGE
func TestSurface(t *testing.T) {
	_ = struct {
		handler func(pages.Config) http.Handler
	}{pages.Handler}
	type field struct {
		name string
		typ  reflect.Type
	}
	shownBy := field{"Banner", reflect.TypeFor[page.Banner]()}
	for typ, want := range map[reflect.Type][]field{
		reflect.TypeFor[pages.LandingData](): {shownBy},
		reflect.TypeFor[pages.AboutData]():   {shownBy, {"Description", reflect.TypeFor[string]()}},
		reflect.TypeFor[pages.NoticeData]():  {shownBy},
		reflect.TypeFor[pages.Config]():      {{"Banner", reflect.TypeFor[func(page.User) page.Banner]()}, {"ServicesPath", reflect.TypeFor[string]()}},
	} {
		var got []field
		for i := range typ.NumField() {
			got = append(got, field{typ.Field(i).Name, typ.Field(i).Type})
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v has the fields %v; want %v", typ, got, want)
		}
	}
}

// R-6165-JE3F
func TestPages(t *testing.T) {
	h := pages.Handler(pages.Config{Banner: banner})
	for path, want := range map[string]string{
		"/":      render(t, "landing", pages.LandingData{Banner: shown()}),
		"/about": render(t, "about", pages.AboutData{Banner: shown(page.Level{Name: "about", URL: "/about"}), Description: pages.Description}),
	} {
		get := do(h, http.MethodGet, path)
		if get.Code != http.StatusOK || get.Header().Get("Content-Type") != "text/html; charset=utf-8" || get.Body.String() != want {
			t.Errorf("GET %s = %d %v %s", path, get.Code, get.Header(), get.Body)
		}
		head := do(h, http.MethodHead, path)
		if head.Code != get.Code || !reflect.DeepEqual(head.Header(), get.Header()) || head.Body.Len() != 0 {
			t.Errorf("HEAD %s = %d %v %s", path, head.Code, head.Header(), head.Body)
		}
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
			w := do(h, method, path)
			if w.Code != http.StatusMethodNotAllowed || !reflect.DeepEqual(w.Header().Values("Allow"), []string{"GET, HEAD"}) {
				t.Errorf("%s %s = %d %v", method, path, w.Code, w.Header())
			}
		}
	}
}

func writeServices(t *testing.T, path string, urls map[string]string) {
	t.Helper()
	entries := []map[string]any{}
	for name, url := range urls {
		entries = append(entries, map[string]any{"name": name, "url": url, "description": "a service", "socket": "/a/socket", "enabled": true, "mcp": false})
	}
	content, err := json.Marshal(map[string]any{"services": entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// R-62E1-X5U4
func TestUser(t *testing.T) {
	var got page.User
	path := filepath.Join(t.TempDir(), "services.json")
	h := pages.Handler(pages.Config{ServicesPath: path, Banner: func(u page.User) page.Banner {
		got = u
		return banner(u)
	}})
	check := func(host, proto, auth string) {
		t.Helper()
		for _, target := range []string{"/", "/about", "/nowhere"} {
			r := httptest.NewRequest(http.MethodGet, target, nil)
			r.Host = host
			r.Header.Set("X-User-Email", "bob@example.test")
			if proto != "" {
				r.Header.Set("X-Forwarded-Proto", proto)
			}
			got = page.User{}
			h.ServeHTTP(httptest.NewRecorder(), r)
			if want := (page.User{Email: "bob@example.test", ProfileURL: auth + "/", LogoutURL: auth + "/logout"}); got != want {
				t.Errorf("%s at %q by %q: user %+v; want %+v", target, host, proto, got, want)
			}
		}
	}
	byHost := func() {
		t.Helper()
		check("mailbox.example.test", "https", "https://auth.example.test")
		check("mailbox.example.test:8443", "http", "http://auth.example.test")
		check("mailbox.example.test", "", "https://auth.example.test")
		check("mailbox.example.test", "ftp", "https://auth.example.test")
		check("example.test:80", "https", "https://auth.example.test")
		check("my.mailbox.example.test", "https", "https://auth.my.mailbox.example.test")
		check("mailbox.mailbox.test", "https", "https://auth.mailbox.test")
	}
	byHost() // There is no file.
	writeServices(t, path, map[string]string{"home": "https://home.example.test"})
	byHost()
	for _, auth := range []string{"https://accounts.example.test", "http://127.0.0.1:9999"} {
		writeServices(t, path, map[string]string{"home": "https://home.example.test", "auth": auth})
		check("mailbox.example.test", "https", auth)
		check("mailbox.example.test", "http", auth)
	}
}

// R-64TU-OPBI
func TestOtherPaths(t *testing.T) {
	h := pages.Handler(pages.Config{Banner: banner})
	for _, path := range []string{"theme.css", "feedback.js", "nowhere", ""} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
			got, want := do(h, method, page.StaticPrefix+path), do(page.Static(), method, page.StaticPrefix+path)
			if got.Code != want.Code || !reflect.DeepEqual(got.Header(), want.Header()) || !bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) {
				t.Errorf("%s %s%s = %d %v", method, page.StaticPrefix, path, got.Code, got.Header())
			}
		}
	}
	notice := render(t, "notfound", pages.NoticeData{Banner: shown()})
	for _, path := range []string{"/nowhere", "/about/", "//", "//about", "/mcp", "/events", "/declarations", "/api/", "/_appkit"} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions} {
			want := notice
			if method == http.MethodHead {
				want = ""
			}
			w := do(h, method, path)
			if w.Code != http.StatusNotFound || w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Body.String() != want {
				t.Errorf("%s %s = %d %v %s", method, path, w.Code, w.Header(), w.Body)
			}
		}
	}
}
