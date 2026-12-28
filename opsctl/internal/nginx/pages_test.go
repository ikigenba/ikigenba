package nginx_test

import (
	"context"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/domain"
	"github.com/ikigenba/ikigenba/opsctl/internal/host"
	"github.com/ikigenba/ikigenba/opsctl/internal/nginx"
)

const (
	pagesHostName = "space.example.test"
	pageOrigin    = "https://www.example.com"
	gitLocation   = "~ /(info/refs|git-upload-pack|git-receive-pack)$"
)

const expectedPagesMaps = `
map "$ikigenba_pages_allowed $http_origin" $ikigenba_pages_origin {
    default        "";
    "~^(\S+) \1$" $http_origin;
}

map "$request_method $ikigenba_pages_origin" $ikigenba_pages_methods {
    default       "";
    "~^OPTIONS ." "GET, POST";
}

map "$request_method $ikigenba_pages_origin" $ikigenba_pages_headers {
    default       "";
    "~^OPTIONS ." "Content-Type";
}

map "$request_method $ikigenba_pages_origin" $ikigenba_pages_max_age {
    default       "";
    "~^OPTIONS ." "600";
}
`

const expectedPagesPreflight = `    set $ikigenba_pages_allowed {PO};
    set $ikigenba_preflight     $request_method$uri;

    if ($ikigenba_preflight ~ ^OPTIONS(?!{PP})/) {
`

const expectedPagesProxy = `    location ~ ^{PP} {
        add_header Access-Control-Allow-Origin  $ikigenba_pages_origin always;
        add_header Access-Control-Allow-Methods $ikigenba_pages_methods always;
        add_header Access-Control-Allow-Headers $ikigenba_pages_headers always;
        add_header Access-Control-Max-Age       $ikigenba_pages_max_age always;
        add_header Vary                         Origin always;

        if ($request_method = OPTIONS) {
            return 204;
        }

        proxy_pass        http://unix:/run/ikigenba/{N}.sock:;
        proxy_hide_header Access-Control-Allow-Origin;
        proxy_hide_header Access-Control-Allow-Credentials;
        proxy_hide_header Access-Control-Allow-Methods;
        proxy_hide_header Access-Control-Allow-Headers;
        proxy_hide_header Access-Control-Max-Age;
        proxy_hide_header Access-Control-Expose-Headers;
        proxy_set_header  Host              $host;
        proxy_set_header  X-Real-IP         $remote_addr;
        proxy_set_header  X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header  X-Forwarded-Proto $scheme;
        proxy_set_header  X-Request-Id      $request_id;
        proxy_set_header  Origin            $http_origin;
        proxy_set_header  X-User-Id         "";
        proxy_set_header  X-User-Email      "";
        proxy_set_header  Cookie            "";
        proxy_set_header  Authorization     "";
    }

`

const expectedPagesUnavailable = `    if ($uri !~ ^{PP}) {
        return 503;
    }

    location ~ ^{PP} {
        add_header Access-Control-Allow-Origin  $ikigenba_pages_origin always;
        add_header Access-Control-Allow-Methods $ikigenba_pages_methods always;
        add_header Access-Control-Allow-Headers $ikigenba_pages_headers always;
        add_header Access-Control-Max-Age       $ikigenba_pages_max_age always;
        add_header Vary                         Origin always;

        if ($request_method = OPTIONS) {
            return 204;
        }

        return 503;
    }
`

func pagesTable(origin, path string) string {
	return "[pages]\norigin = '" + origin + "'\npath = '" + path + "'\n"
}

func renderManifests(t *testing.T, manifests map[string]string, apexApp string, disabled ...string) string {
	t.Helper()
	root := t.TempDir()
	for name, manifest := range manifests {
		writeManifest(t, root, name, manifest)
	}
	return renderRoot(t, root, apexApp, disabled...)
}

func renderRoot(t *testing.T, root, apexApp string, disabled ...string) string {
	t.Helper()
	env := host.Env{Root: root, Execute: func(_ context.Context, command host.Command) (host.Result, error) {
		for _, name := range disabled {
			if command.Args[3] == "ikigenba-"+name+".socket" {
				return host.Result{Stdout: []byte("LoadState=loaded\nUnitFileState=disabled\n")}, nil
			}
		}
		return host.Result{}, nil
	}}
	candidate, err := nginx.Render(context.Background(), env, pagesHostName, apexApp)
	if err != nil {
		t.Fatal(err)
	}
	return string(candidate)
}

// pagesServiceBlock applies the stated changes to the block the service would
// have without its table.
func pagesServiceBlock(t *testing.T, block, name, origin, path string) string {
	t.Helper()
	fill := strings.NewReplacer("{PO}", origin, "{PP}", path, "{N}", name)
	replace := func(old, next string) {
		if strings.Count(block, old) != 1 {
			t.Fatalf("fixture must hold %q once: %s", old, block)
		}
		block = strings.Replace(block, old, fill.Replace(next), 1)
	}
	replace("    if ($request_method = OPTIONS) {\n", expectedPagesPreflight)
	unavailable := "    return              503;\n"
	if strings.Contains(block, unavailable) {
		replace(unavailable, expectedPagesUnavailable)
		return block
	}
	include := "    include /opt/" + name + "/etc/nginx.conf*;\n\n"
	replace(include, include+expectedPagesProxy)
	return block
}

// R-I5YA-A7UL R-I3IH-IOD7 R-Q576-9IAE R-Q8UV-ETIH R-QA2R-SL96 R-QCIK-K4QK R-PZ3O-CNKX
func TestRenderPagesExactMapsAndBlocks(t *testing.T) {
	const otherOrigin, otherPath = "https://example.org", "/v1/open_calls/"
	for _, authState := range []string{"absent", "unrouted", "enabled", "disabled"} {
		t.Run(authState, func(t *testing.T) {
			root := t.TempDir()
			writeManifest(t, root, "alpha", "app = 'alpha'\nguests = true\n")
			writeManifest(t, root, "calls", "app = 'calls'\ndefault = true\nguests = true\n"+pagesTable(pageOrigin, "/visitor/"))
			writeManifest(t, root, "closed", "app = 'closed'\nguests = true\n"+pagesTable(otherOrigin, otherPath))
			writeManifest(t, root, "diary", "app = 'diary'\nguests = true\n"+pagesTable(otherOrigin, "/x/api/"))
			writeManifest(t, root, "notes", "app = 'notes'\n")
			disabled := []string{"closed"}
			switch authState {
			case "unrouted":
				writeManifest(t, root, "auth", "guests = true\n"+pagesTable(pageOrigin, "/visitor/"))
			case "enabled", "disabled":
				writeManifest(t, root, "auth", "app = 'auth'\nguests = true\n"+pagesTable(pageOrigin, "/visitor/"))
			}
			if authState == "disabled" {
				disabled = append(disabled, "auth")
			}
			custom := domain.Domain{Name: "custom.example"}
			if err := domain.Save(config.Store{Root: root}, []domain.Domain{custom}); err != nil {
				t.Fatal(err)
			}

			wired := authState == "enabled" || authState == "disabled"
			guest := func(name string, isDefault bool, apexName string) string {
				if wired {
					return guestsServiceBlock(name, isDefault, pagesHostName, apexName)
				}
				return serviceBlock(name, 0, isDefault, pagesHostName, apexName)
			}
			strict := serviceBlock("notes", 0, false, pagesHostName, "")
			if wired {
				strict = wiredServiceBlock("notes", 0, false, pagesHostName, "", 0)
			}
			want := baseForHost(pagesHostName, true) + expectedPagesMaps + guest("alpha", false, "")
			switch authState {
			case "enabled":
				want += unwiredServiceBlock(false, pagesHostName, "")
			case "disabled":
				want += disabledServiceBlock("auth", "")
			}
			want += pagesServiceBlock(t, guest("calls", true, "example.test"), "calls", pageOrigin, "/visitor/") +
				pagesServiceBlock(t, disabledServiceBlock("closed", ""), "closed", otherOrigin, otherPath) +
				pagesServiceBlock(t, guest("diary", false, ""), "diary", otherOrigin, "/x/api/") +
				strict + "\n" + customBlock(custom, "absent")
			if got := renderRoot(t, root, "calls", disabled...); got != want {
				t.Fatalf("configuration mismatch\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// R-I3IH-IOD7
func TestRenderPagesMapsForDisabledServiceAlone(t *testing.T) {
	got := renderManifests(t, map[string]string{"calls": "app = 'calls'\nguests = true\n" + pagesTable(pageOrigin, "/visitor/")}, "", "calls")
	want := baseForHost(pagesHostName, false) + expectedPagesMaps +
		pagesServiceBlock(t, disabledServiceBlock("calls", ""), "calls", pageOrigin, "/visitor/")
	if got != want {
		t.Fatalf("configuration mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// R-I5YA-A7UL
func TestRenderIgnoresPagesOfAuthenticatorAndUnroutedService(t *testing.T) {
	table := pagesTable(pageOrigin, "/visitor/")
	for _, disabled := range [][]string{nil, {"auth"}} {
		manifests := map[string]string{
			"auth":   "app = 'auth'\nguests = true\n",
			"hidden": "guests = true\n",
			"notes":  "app = 'notes'\nguests = true\n",
		}
		without := renderManifests(t, manifests, "", disabled...)
		manifests["auth"] += table
		manifests["hidden"] += table
		with := renderManifests(t, manifests, "", disabled...)
		if with != without {
			t.Fatalf("ignored tables changed the configuration\nwith:\n%s\nwithout:\n%s", with, without)
		}
		for _, variable := range []string{"$ikigenba_pages_", "$ikigenba_preflight"} {
			if strings.Contains(with, variable) {
				t.Fatalf("no pages service, yet the configuration contains %q", variable)
			}
		}
	}
}

// outcome is what the rendered bytes make of one request. A zero status is a
// proxied request; location is empty when the server level answers.
type outcome struct {
	status   int
	location string
	headers  []string
}

var (
	pagesAllowed     = regexp.MustCompile(`(?m)^    set \$ikigenba_pages_allowed (\S+);$`)
	pagesPreflight   = regexp.MustCompile(`(?m)^    if \(\$ikigenba_preflight ~ \^OPTIONS\(\?!([^)]+)\)/\) \{\n        return 204;$`)
	pagesUnavailable = regexp.MustCompile(`(?m)^    if \(\$uri !~ \^(\S+)\) \{\n        return 503;$`)
	locationLine     = regexp.MustCompile(`(?m)^    location (= |\^~ |~ )?(\S+) \{$`)
	locationReturn   = regexp.MustCompile(`(?m)^        return (\d+);$`)
	addedHeader      = regexp.MustCompile(`^\s*add_header\s+(\S+)\s+(\S+) always;$`)
	hiddenHeader     = regexp.MustCompile(`(?m)^\s*proxy_hide_header\s+(\S+);$`)
	upstreamHeader   = regexp.MustCompile(`(?m)^\s*proxy_set_header\s+(\S+)\s+(\S+);$`)
)

// answerFor evaluates the rendered block as nginx reads it: the server level's
// tests in order, then location selection, then the location's own directives.
// upstream holds the response headers of the app a proxied request reaches.
func answerFor(t *testing.T, config, block, method, target, origin string, upstream []string) outcome {
	t.Helper()
	path, _, _ := strings.Cut(target, "?")
	server, _, _ := strings.Cut(block, "    location ")
	if status := serverStatus(t, server, method, path); status != 0 {
		return outcome{status: status, headers: responseHeaders(t, config, server, server, method, origin)}
	}
	location := selectLocation(t, block, path)
	section := locationFor(t, block, location)
	result := outcome{location: location, headers: responseHeaders(t, config, server, section, method, origin)}
	returned := locationReturn.FindStringSubmatch(section)
	switch {
	case strings.Contains(section, "        internal;\n"):
		result.status = 404
	case method == "OPTIONS" && strings.Contains(section, "        if ($request_method = OPTIONS) {\n            return 204;\n        }\n"):
		result.status = 204
	case returned != nil:
		status, err := strconv.Atoi(returned[1])
		if err != nil {
			t.Fatal(err)
		}
		result.status = status
	default:
		var hidden []string
		for _, match := range hiddenHeader.FindAllStringSubmatch(section, -1) {
			hidden = append(hidden, match[1])
		}
		for _, header := range upstream {
			name, _, _ := strings.Cut(header, ":")
			if !slices.Contains(hidden, name) {
				result.headers = append(result.headers, header)
			}
		}
	}
	slices.Sort(result.headers)
	return result
}

// serverStatus is the status the server level returns before a location is
// chosen, or zero. Go's regexp has no lookahead, so the preflight pattern is
// evaluated by its meaning: OPTIONS, then a path that does not begin with the
// excluded prefix.
func serverStatus(t *testing.T, server, method, path string) int {
	t.Helper()
	preflight := pagesPreflight.FindStringSubmatch(server)
	switch {
	case preflight != nil:
		if !strings.Contains(server, "    set $ikigenba_preflight     $request_method$uri;\n") {
			t.Fatalf("preflight variable is not the method and path: %s", server)
		}
		rest, isOptions := strings.CutPrefix(method+path, "OPTIONS")
		if isOptions && !strings.HasPrefix(rest, preflight[1]) && strings.HasPrefix(rest, "/") {
			return 204
		}
	case !strings.Contains(server, "    if ($request_method = OPTIONS) {\n        return 204;\n    }\n"):
		t.Fatalf("block answers no preflight: %s", server)
	case method == "OPTIONS":
		return 204
	}
	if strings.Contains(server, "    return              503;\n") {
		return 503
	}
	if unavailable := pagesUnavailable.FindStringSubmatch(server); unavailable != nil && !strings.HasPrefix(path, unavailable[1]) {
		return 503
	}
	return 0
}

// selectLocation follows nginx's order: an exact match, the longest prefix when
// it is protected by ^~, the first matching expression, then that prefix.
func selectLocation(t *testing.T, block, path string) string {
	t.Helper()
	longest, prefix, protected, expression := -1, "", false, ""
	for _, match := range locationLine.FindAllStringSubmatch(block, -1) {
		kind, pattern := match[1], match[2]
		switch kind {
		case "= ":
			if path == pattern {
				return kind + pattern
			}
		case "~ ":
			if expression == "" && regexp.MustCompile(pattern).MatchString(path) {
				expression = kind + pattern
			}
		default:
			if !strings.HasPrefix(pattern, "@") && strings.HasPrefix(path, pattern) && len(pattern) > longest {
				longest, prefix, protected = len(pattern), kind+pattern, kind != ""
			}
		}
	}
	if expression != "" && !protected {
		return expression
	}
	if prefix == "" {
		t.Fatalf("no location for %q: %s", path, block)
	}
	return prefix
}

// responseHeaders evaluates the section's add_header lines, or the server
// level's when it has none of its own. An empty value sends no header.
func responseHeaders(t *testing.T, config, server, section, method, origin string) []string {
	t.Helper()
	if !strings.Contains(section, "add_header") {
		section = server
	}
	request := map[string]string{"$http_origin": origin}
	granted := mappedValue(t, config, "$ikigenba_cors_origin", origin, request)
	credentials := mappedValue(t, config, "$ikigenba_cors_credentials", granted, nil)
	values := map[string]string{"Origin": "Origin", "$ikigenba_cors_origin": granted, "$ikigenba_cors_credentials": credentials}
	for _, variable := range []string{"$ikigenba_cors_methods", "$ikigenba_cors_headers", "$ikigenba_cors_max_age", "$ikigenba_cors_expose"} {
		values[variable] = mappedValue(t, config, variable, method+" "+credentials, nil)
	}
	if allowed := pagesAllowed.FindStringSubmatch(server); allowed != nil {
		page := mappedValue(t, config, "$ikigenba_pages_origin", allowed[1]+" "+origin, request)
		values["$ikigenba_pages_origin"] = page
		for _, variable := range []string{"$ikigenba_pages_methods", "$ikigenba_pages_headers", "$ikigenba_pages_max_age"} {
			values[variable] = mappedValue(t, config, variable, method+" "+page, nil)
		}
	}
	var headers []string
	for line := range strings.Lines(section) {
		if !strings.Contains(line, "add_header") {
			continue
		}
		match := addedHeader.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if match == nil {
			t.Fatalf("header not sent on every status: %q", line)
		}
		value, known := values[match[2]]
		if !known {
			t.Fatalf("header from unknown value: %q", line)
		}
		if value != "" {
			headers = append(headers, match[1]+": "+value)
		}
	}
	slices.Sort(headers)
	return headers
}

func suiteGrant(method, origin string) []string {
	if origin != "https://sites."+pagesHostName {
		return []string{"Vary: Origin"}
	}
	headers := []string{"Access-Control-Allow-Credentials: true"}
	if method == "OPTIONS" {
		headers = append(headers,
			"Access-Control-Allow-Headers: Content-Type, Accept, Mcp-Session-Id, Mcp-Protocol-Version, Last-Event-ID",
			"Access-Control-Allow-Methods: GET, POST, PUT, PATCH, DELETE, OPTIONS",
			"Access-Control-Allow-Origin: "+origin, "Access-Control-Max-Age: 600")
	} else {
		headers = append(headers, "Access-Control-Allow-Origin: "+origin, "Access-Control-Expose-Headers: Mcp-Session-Id, WWW-Authenticate")
	}
	return append(headers, "Vary: Origin")
}

func pagesGrant(method, origin, allowed string) []string {
	var headers []string
	if origin == allowed {
		if method == "OPTIONS" {
			headers = append(headers, "Access-Control-Allow-Headers: Content-Type", "Access-Control-Allow-Methods: GET, POST")
		}
		headers = append(headers, "Access-Control-Allow-Origin: "+origin)
		if method == "OPTIONS" {
			headers = append(headers, "Access-Control-Max-Age: 600")
		}
	}
	return append(headers, "Vary: Origin")
}

var pagesForms = []struct {
	name          string
	authenticated bool
	disabled      []string
}{
	{name: "plain"},
	{name: "guests", authenticated: true},
	{name: "disabled", disabled: []string{"calls"}},
	{name: "disabled behind auth", authenticated: true, disabled: []string{"calls"}},
}

// pagesAndBaseline renders one pages service with and without its table.
func pagesAndBaseline(t *testing.T, authenticated bool, disabled []string, origin, path string) (string, string) {
	t.Helper()
	manifests := map[string]string{"calls": "app = 'calls'\ndefault = true\nguests = true\n"}
	if authenticated {
		manifests["auth"] = "app = 'auth'\n"
	}
	baseline := renderManifests(t, manifests, "calls", disabled...)
	manifests["calls"] += pagesTable(origin, path)
	return renderManifests(t, manifests, "calls", disabled...), baseline
}

const callsNames = "calls.space.example.test space.example.test example.test;"

// R-Q6F2-NA13 R-PXVR-YVU8 R-Q2RD-HYT0 R-Q3Z9-VQJP R-PZ3O-CNKX
func TestPagesLocationGrantsItsOriginAndLeavesOtherPathsAlone(t *testing.T) {
	const allowed = "https://sites." + pagesHostName
	appHeaders := []string{
		"Access-Control-Allow-Credentials: true", "Access-Control-Allow-Headers: X-App", "Access-Control-Allow-Methods: PUT",
		"Access-Control-Allow-Origin: *", "Access-Control-Expose-Headers: X-App", "Access-Control-Max-Age: 1", "Vary: Accept",
	}
	origins := []string{
		pageOrigin, allowed, "", "https://WWW.example.com", "http://www.example.com", pageOrigin + "/", pageOrigin + ".example.org",
		"x" + pageOrigin, "https://wwwXexample.com", pageOrigin + ", " + pageOrigin, pageOrigin + " " + pageOrigin,
	}
	for _, form := range pagesForms {
		for _, tableOrigin := range []string{pageOrigin, allowed} {
			t.Run(form.name+"/"+tableOrigin, func(t *testing.T) {
				config, baseline := pagesAndBaseline(t, form.authenticated, form.disabled, tableOrigin, "/visitor/")
				block := serverBlockFor(t, config, callsNames)
				unchanged := serverBlockFor(t, baseline, callsNames)
				for _, method := range []string{"OPTIONS", "GET", "POST"} {
					for _, origin := range origins {
						for _, target := range []string{"/visitor/", "/visitor/times?day=1", "/visitor/x/info/refs"} {
							want := outcome{location: "~ ^/visitor/", headers: pagesGrant(method, origin, tableOrigin)}
							switch {
							case method == "OPTIONS":
								want.status = 204
							case form.disabled != nil:
								want.status = 503
							default:
								want.headers = append(want.headers, "Vary: Accept")
								slices.Sort(want.headers)
							}
							if got := answerFor(t, config, block, method, target, origin, appHeaders); !reflect.DeepEqual(got, want) {
								t.Fatalf("%s %s from %q = %+v, want %+v", method, target, origin, got, want)
							}
						}
						if !slices.Contains(origins[:3], origin) {
							continue
						}
						for _, target := range []string{"/", "/visitor", "/visitors", "/x/visitor/", "/api/visitor/", "/notes.git/info/refs", "/_ikigenba/check"} {
							got := answerFor(t, config, block, method, target, origin, nil)
							if without := answerFor(t, baseline, unchanged, method, target, origin, nil); !reflect.DeepEqual(got, without) {
								t.Fatalf("%s %s from %q = %+v, without the table %+v", method, target, origin, got, without)
							}
							if got.location != "" && locationFor(t, block, got.location) != locationFor(t, unchanged, got.location) {
								t.Fatalf("the table changed location %s", got.location)
							}
							if method == "OPTIONS" && got.status != 204 || !reflect.DeepEqual(got.headers, suiteGrant(method, origin)) {
								t.Fatalf("%s %s from %q = %+v", method, target, origin, got)
							}
						}
					}
				}
			})
		}
	}
}

// R-Q6F2-NA13 R-PXVR-YVU8 R-Q2RD-HYT0
func TestPagesPathOverInternalChecksLeavesThemInternal(t *testing.T) {
	const allowed = "https://sites." + pagesHostName
	const check, open = "= /_ikigenba/check", "= /_ikigenba/check/open"
	for _, test := range []struct {
		path, target, location string
		options, other         int
	}{
		{path: "/_ikigenba/", target: "/_ikigenba/check", location: check, options: 404, other: 404},
		{path: "/_ikigenba/", target: "/_ikigenba/check/open", location: open, options: 404, other: 404},
		{path: "/_ikigenba/", target: "/_ikigenba/check/other", location: "~ ^/_ikigenba/", options: 204},
		{path: "/_ikigenba/", target: "/_ikigenba/other", location: "~ ^/_ikigenba/", options: 204},
		{path: "/_ikigenba/check/", target: "/_ikigenba/check", location: check, options: 204, other: 404},
		{path: "/_ikigenba/check/", target: "/_ikigenba/check/open", location: open, options: 404, other: 404},
		{path: "/_ikigenba/check/", target: "/_ikigenba/check/other", location: "~ ^/_ikigenba/check/", options: 204},
	} {
		config, _ := pagesAndBaseline(t, true, nil, pageOrigin, test.path)
		block := serverBlockFor(t, config, callsNames)
		for _, method := range []string{"OPTIONS", "GET", "POST"} {
			for _, origin := range []string{pageOrigin, allowed, ""} {
				want := outcome{status: test.other, location: test.location, headers: suiteGrant(method, origin)}
				if method == "OPTIONS" {
					want.status = test.options
					if test.location == check && test.options == 204 {
						want.location = ""
					}
				}
				if strings.HasPrefix(test.location, "~") {
					want.headers = pagesGrant(method, origin, pageOrigin)
				}
				if got := answerFor(t, config, block, method, test.target, origin, nil); !reflect.DeepEqual(got, want) {
					t.Fatalf("path %s: %s %s from %q = %+v, want %+v", test.path, method, test.target, origin, got, want)
				}
			}
		}
	}

	// A block without the internal locations has no such exception.
	for _, form := range pagesForms {
		if form.name == "guests" {
			continue
		}
		config, _ := pagesAndBaseline(t, form.authenticated, form.disabled, pageOrigin, "/_ikigenba/")
		block := serverBlockFor(t, config, callsNames)
		for _, target := range []string{"/_ikigenba/check", "/_ikigenba/check/open"} {
			want := outcome{status: 204, location: "~ ^/_ikigenba/", headers: pagesGrant("OPTIONS", pageOrigin, pageOrigin)}
			if got := answerFor(t, config, block, "OPTIONS", target, pageOrigin, nil); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: %s = %+v, want %+v", form.name, target, got, want)
			}
		}
	}
}

func upstreamHeaders(t *testing.T, section string) map[string]string {
	t.Helper()
	headers := make(map[string]string)
	for _, match := range upstreamHeader.FindAllStringSubmatch(section, -1) {
		if _, repeated := headers[match[1]]; repeated {
			t.Fatalf("header %s set twice: %s", match[1], section)
		}
		headers[match[1]] = match[2]
	}
	return headers
}

// R-Q7MZ-11RS R-QEYD-BO7Y R-QDQG-XWH9 R-QJTY-UR6Q
func TestPagesLocationProxiesWithoutIdentityOrCheck(t *testing.T) {
	for _, form := range pagesForms {
		if form.disabled != nil {
			continue
		}
		t.Run(form.name, func(t *testing.T) {
			config, _ := pagesAndBaseline(t, form.authenticated, nil, pageOrigin, "/visitor/")
			block := serverBlockFor(t, config, callsNames)
			section := locationFor(t, block, "~ ^/visitor/")
			// An address without a path passes the request target as it was sent.
			if strings.Count(section, "proxy_pass ") != 1 || !strings.Contains(section, " http://unix:/run/ikigenba/calls.sock:;\n") {
				t.Fatalf("pages location does not proxy to the app: %s", section)
			}
			for _, forbidden := range []string{"auth_request", "error_page", "rewrite ", "proxy_method", "proxy_pass_request_"} {
				if strings.Contains(section, forbidden) {
					t.Fatalf("pages location carries %q: %s", forbidden, section)
				}
			}
			browser := upstreamHeaders(t, locationFor(t, block, "/"))
			want := map[string]string{
				"Origin": "$http_origin", "X-User-Id": `""`, "X-User-Email": `""`, "Cookie": `""`, "Authorization": `""`,
				"X-Request-Id": "$request_id",
			}
			for _, name := range []string{"Host", "X-Real-IP", "X-Forwarded-For", "X-Forwarded-Proto", "X-Request-Id"} {
				if browser[name] == "" {
					t.Fatalf("location / does not set %s", name)
				}
				want[name] = browser[name]
			}
			if got := upstreamHeaders(t, section); !reflect.DeepEqual(got, want) || got["X-Request-Id"] != "$request_id" {
				t.Fatalf("pages location sends %v, want %v", got, want)
			}

			proxies := 0
			for _, match := range locationLine.FindAllStringSubmatch(block, -1) {
				location := match[1] + match[2]
				other := locationFor(t, block, location)
				if location == "~ ^/visitor/" || !strings.Contains(other, "proxy_pass ") {
					continue
				}
				proxies++
				if got := upstreamHeaders(t, other)["Origin"]; got != "$ikigenba_upstream_origin" {
					t.Fatalf("%s sends Origin %q", location, got)
				}
				isCheck := strings.HasPrefix(location, "= /_ikigenba/check")
				if form.authenticated && !isCheck && !strings.Contains(other, "auth_request     /_ikigenba/check") {
					t.Fatalf("%s lost its check: %s", location, other)
				}
			}
			wantProxies := 1
			if form.authenticated {
				wantProxies = 8
			}
			if proxies != wantProxies {
				t.Fatalf("other proxying locations = %d, want %d", proxies, wantProxies)
			}
			for _, origin := range []string{pageOrigin, "https://sites." + pagesHostName, ""} {
				request := map[string]string{"$http_origin": origin}
				grant := mappedValue(t, config, "$ikigenba_cors_origin", origin, request)
				wantOrigin := origin
				if grant != "" {
					wantOrigin = ""
				}
				if got := mappedValue(t, config, "$ikigenba_upstream_origin", grant, request); got != wantOrigin {
					t.Fatalf("elsewhere Origin %q becomes %q", origin, got)
				}
			}
		})
	}
}

// R-QHE6-37PC R-QIM2-GZG1 R-HW73-81X1
func TestPagesPathTakesOnlyItsOwnFromReservedNeighbours(t *testing.T) {
	for _, test := range []struct {
		path    string
		targets map[string]string
	}{
		{path: "/mcpx/", targets: map[string]string{
			"/mcpx/": "~ ^/mcpx/", "/mcpx/y": "~ ^/mcpx/", "/mcpx": "/", "/mcp": "= /mcp", "/mcp/y": "^~ /mcp/", "/mcpx.git/info/refs": gitLocation,
		}},
		{path: "/apix/", targets: map[string]string{
			"/apix/": "~ ^/apix/", "/apix/y": "~ ^/apix/", "/apix": "/", "/api.json": "/", "/api": "= /api", "/api/y": "^~ /api/", "/api/apix/": "^~ /api/",
		}},
		{path: "/visitor/", targets: map[string]string{
			"/visitor/info/refs": "~ ^/visitor/", "/visitor/x.git/git-upload-pack": "~ ^/visitor/", "/visitor/x/git-receive-pack": "~ ^/visitor/",
			"/visitor.git/info/refs": gitLocation, "/x/visitor/info/refs": gitLocation, "/api/visitor/info/refs": "^~ /api/",
			"/mcp/visitor/info/refs": "^~ /mcp/", "/x.git/info/refsx": "/",
		}},
	} {
		config, _ := pagesAndBaseline(t, true, nil, pageOrigin, test.path)
		block := serverBlockFor(t, config, callsNames)
		for target, want := range test.targets {
			if got := answerFor(t, config, block, "GET", target, "", nil); got.location != want {
				t.Errorf("pages path %s: %s is answered by %q, want %q", test.path, target, got.location, want)
			}
		}
	}
}

// R-Q1JH-472B
func TestPagesOriginAndPathAloneMayNameReservedPaths(t *testing.T) {
	const origin, path = "https://api.example.com", "/x/api/mcp/info/refs/git-upload-pack/git-receive-pack/"
	for _, form := range pagesForms {
		config, _ := pagesAndBaseline(t, form.authenticated, form.disabled, origin, path)
		block := serverBlockFor(t, config, callsNames)
		if form.name == "guests" {
			for _, location := range []string{"@mcp_unauthorized", "@mcp_invalid_token", "@api_unauthorized", "@git_unauthorized", "= /mcp", "^~ /mcp/", "= /api", "^~ /api/", gitLocation} {
				locationFor(t, block, location)
			}
			continue
		}
		if !strings.Contains(block, origin) || !strings.Contains(block, path) {
			t.Fatalf("%s block lacks the table's values: %s", form.name, block)
		}
		rest := strings.NewReplacer(origin, "", path, "").Replace(block)
		for _, reserved := range []string{"/mcp", "/api", "@mcp_unauthorized", "@mcp_invalid_token", "@api_unauthorized", "@git_unauthorized", "info/refs", "git-upload-pack", "git-receive-pack"} {
			if strings.Contains(rest, reserved) {
				t.Fatalf("%s block carries reserved %q: %s", form.name, reserved, rest)
			}
		}
	}
}
