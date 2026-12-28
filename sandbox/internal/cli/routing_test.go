package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type nginxNode struct {
	words    []string
	block    bool
	children []nginxNode
}

// parseRoutingConfig implements nginx's lexical rules for the generated
// configuration, rather than depending on its spelling or indentation.
func parseRoutingConfig(t *testing.T, text string) []nginxNode {
	t.Helper()
	pos := 0
	space := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }
	var parse func(bool) []nginxNode
	parse = func(nested bool) []nginxNode {
		var nodes []nginxNode
		var words []string
		for pos < len(text) {
			c := text[pos]
			if space(c) {
				pos++
				continue
			}
			if c == '#' {
				for pos < len(text) && text[pos] != '\n' {
					pos++
				}
				continue
			}
			if c == '}' {
				if !nested || len(words) != 0 {
					t.Fatal("unexpected closing block")
				}
				pos++
				return nodes
			}
			if c == ';' || c == '{' {
				if len(words) == 0 {
					t.Fatal("empty directive")
				}
				pos++
				node := nginxNode{words: words, block: c == '{'}
				words = nil
				if node.block {
					node.children = parse(true)
				}
				nodes = append(nodes, node)
				continue
			}
			var word strings.Builder
			var quote byte
			if c == '"' || c == '\'' {
				quote = c
				pos++
			}
			closed := quote == 0
			for pos < len(text) {
				c = text[pos]
				if quote != 0 && c == quote {
					pos++
					closed = true
					if pos < len(text) && !space(text[pos]) && text[pos] != ';' && text[pos] != '{' {
						t.Fatal("quoted word not followed by delimiter")
					}
					break
				}
				if quote == 0 && (space(c) || c == ';' || (c == '{' && (word.Len() == 0 || text[pos-1] != '$'))) {
					break
				}
				if c == '\\' {
					pos++
					if pos == len(text) {
						t.Fatal("unfinished escape")
					}
					c = text[pos]
					switch c {
					case 't':
						word.WriteByte('\t')
					case 'r':
						word.WriteByte('\r')
					case 'n':
						word.WriteByte('\n')
					case '"', '\'', '\\':
						word.WriteByte(c)
					default:
						word.WriteByte('\\')
						word.WriteByte(c)
					}
				} else {
					word.WriteByte(c)
				}
				pos++
			}
			if !closed {
				t.Fatal("unclosed quote")
			}
			words = append(words, word.String())
		}
		if nested || len(words) > 0 {
			t.Fatal("unfinished configuration")
		}
		return nodes
	}
	nodes := parse(false)
	var checkSyntax func([]nginxNode)
	checkSyntax = func(nodes []nginxNode) {
		for _, node := range nodes {
			key := node.words[0]
			wantBlock := key == "map" || key == "if" || key == "events" || key == "http" || key == "upstream" || key == "location" || (key == "server" && len(node.words) == 1)
			if node.block != wantBlock {
				t.Fatalf("%q: block syntax %t, want %t", node.words, node.block, wantBlock)
			}
			checkSyntax(node.children)
		}
	}
	checkSyntax(nodes)
	return nodes
}

func routingFind(t *testing.T, nodes []nginxNode, words ...string) nginxNode {
	t.Helper()
	var found []nginxNode
	for _, n := range nodes {
		if reflect.DeepEqual(n.words, words) {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		t.Fatalf("wanted exactly one %q, found %d in %+v", words, len(found), nodes)
	}
	return found[0]
}

func routingKeys(t *testing.T, nodes []nginxNode, keys ...string) {
	t.Helper()
	got := make(map[string]int)
	want := make(map[string]int)
	for _, n := range nodes {
		got[n.words[0]]++
	}
	for _, k := range keys {
		want[k]++
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("directives: got %v want %v", got, want)
	}
}

func routingServer(t *testing.T, http nginxNode, names ...string) nginxNode {
	t.Helper()
	var found []nginxNode
	for _, n := range http.children {
		if !reflect.DeepEqual(n.words, []string{"server"}) {
			continue
		}
		for _, d := range n.children {
			if reflect.DeepEqual(d.words, append([]string{"server_name"}, names...)) {
				found = append(found, n)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("server names %v: got %d matches", names, len(found))
	}
	return found[0]
}

func routingHeaders(t *testing.T, loc nginxNode, id, email string) {
	t.Helper()
	for _, pair := range [][2]string{{"Host", "$http_host"}, {"X-Real-IP", "$remote_addr"}, {"X-Forwarded-For", "$remote_addr"}, {"X-Forwarded-Proto", "http"}, {"X-Request-Id", "$request_id"}, {"X-User-Id", id}, {"X-User-Email", email}} {
		routingFind(t, loc.children, "proxy_set_header", pair[0], pair[1])
		count := 0
		for _, n := range loc.children {
			if len(n.words) > 1 && n.words[0] == "proxy_set_header" && n.words[1] == pair[0] {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("header %s set %d times", pair[0], count)
		}
	}
}

// routingPagesServer checks everything a server holds for its app's pages and
// the order nginx reads it in.
func routingPagesServer(t *testing.T, server nginxNode, app, origin, path string) {
	t.Helper()
	sets := 0
	for _, node := range server.children {
		if node.words[0] == "set" {
			sets++
		}
	}
	if sets != 2 {
		t.Fatalf("server holds %d set directives, want 2", sets)
	}
	allowed := []string{"set", "$sandbox_pages_allowed", origin}
	preflight := []string{"set", "$sandbox_preflight", "$request_method$uri"}
	condition := []string{"if", "($sandbox_preflight", "~", "^OPTIONS(?!" + path + ")/)"}
	location := []string{"location", "~", "^" + path}
	routingFind(t, server.children, allowed...)
	routingFind(t, server.children, preflight...)
	routingOptionsBlock(t, server.children, condition...)
	loc := routingFind(t, server.children, location...)
	routingBefore(t, server.children, allowed, condition)
	routingBefore(t, server.children, preflight, condition)
	for _, node := range server.children {
		if node.words[0] == "include" {
			routingBefore(t, server.children, condition, node.words)
			routingBefore(t, server.children, node.words, location)
		}
		if node.words[0] == "location" && strings.HasPrefix(node.words[1], "~") && !reflect.DeepEqual(node.words, location) {
			routingBefore(t, server.children, location, node.words)
		}
	}
	keys := []string{"if", "proxy_pass"}
	for range 5 {
		keys = append(keys, "add_header")
	}
	for range 6 {
		keys = append(keys, "proxy_hide_header")
	}
	for range 10 {
		keys = append(keys, "proxy_set_header")
	}
	routingKeys(t, loc.children, keys...)
	for _, header := range [][2]string{
		{"Access-Control-Allow-Origin", "$sandbox_pages_origin"},
		{"Access-Control-Allow-Methods", "$sandbox_pages_methods"},
		{"Access-Control-Allow-Headers", "$sandbox_pages_headers"},
		{"Access-Control-Max-Age", "$sandbox_pages_max_age"},
		{"Vary", "Origin"},
	} {
		routingFind(t, loc.children, "add_header", header[0], header[1], "always")
	}
	options := []string{"if", "($request_method", "=", "OPTIONS)"}
	routingOptionsBlock(t, loc.children, options...)
	routingFind(t, loc.children, "proxy_pass", "http://app_"+app)
	routingBefore(t, loc.children, options, []string{"proxy_pass", "http://app_" + app})
	for _, header := range []string{
		"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Access-Control-Allow-Methods",
		"Access-Control-Allow-Headers", "Access-Control-Max-Age", "Access-Control-Expose-Headers",
	} {
		routingFind(t, loc.children, "proxy_hide_header", header)
	}
	routingHeaders(t, loc, "", "")
	routingFind(t, loc.children, "proxy_set_header", "Cookie", "")
	routingFind(t, loc.children, "proxy_set_header", "Authorization", "")
	routingFind(t, loc.children, "proxy_set_header", "Origin", "$http_origin")
}

func routingOptionsBlock(t *testing.T, nodes []nginxNode, words ...string) {
	t.Helper()
	block := routingFind(t, nodes, words...)
	routingKeys(t, block.children, "return")
	routingFind(t, block.children, "return", "204")
}

func routingBefore(t *testing.T, nodes []nginxNode, first, second []string) {
	t.Helper()
	index := func(words []string) int {
		return slices.IndexFunc(nodes, func(node nginxNode) bool { return slices.Equal(node.words, words) })
	}
	if i, j := index(first), index(second); i < 0 || j < 0 || i >= j {
		t.Fatalf("%q at %d does not precede %q at %d", first, i, second, j)
	}
}

func TestRoutingRuntimeAndContexts(t *testing.T) {
	// R-SWXP-LN7R R-4O92-QDQB R-XKZH-R9GD R-SY5L-ZEYG
	// R-YRNZ-58EO R-4QOV-HX7P R-4T4O-9GP3
	// R-4UCK-N8FS R-4VKH-106H R-4WSD-ERX6
	data := "/tmp/a b%c$d/ikigenba/sandbox/wip"
	config := string(renderNginxConfig(data, "/checkout", "wip", 7001, 1234, []appInfo{{Name: "auth"}, {Name: "dummy"}}))
	nodes := parseRoutingConfig(t, config)
	routingKeys(t, nodes, "pid", "error_log", "events", "http")
	routingFind(t, nodes, "pid", data+"/nginx/nginx.pid")
	routingFind(t, nodes, "error_log", "stderr")
	if len(routingFind(t, nodes, "events").children) != 0 {
		t.Fatal("events is not empty")
	}
	http := routingFind(t, nodes, "http")
	routingFind(t, http.children, "access_log", "off")
	routingFind(t, http.children, "server_names_hash_bucket_size", "256")
	for _, pair := range [][2]string{{"client_body_temp_path", "client_body"}, {"proxy_temp_path", "proxy"}, {"fastcgi_temp_path", "fastcgi"}, {"uwsgi_temp_path", "uwsgi"}, {"scgi_temp_path", "scgi"}} {
		routingFind(t, http.children, pair[0], data+"/nginx/"+pair[1])
		if !strings.Contains(config, pair[0]+` "`+data+"/nginx/"+pair[1]+`";`) {
			t.Fatalf("path not quoted for %s", pair[0])
		}
	}
	if !strings.Contains(config, `pid "/tmp/a b%c$d/ikigenba/sandbox/wip/nginx/nginx.pid";`) {
		t.Fatal("pid path not quoted unchanged")
	}
	for _, name := range []string{"auth", "dummy"} {
		up := routingFind(t, http.children, "upstream", "app_"+name)
		routingKeys(t, up.children, "server")
		routingFind(t, up.children, "server", "unix:/run/user/1234/sandbox/7001/"+name+".sock")
	}
	var inspect func([]nginxNode)
	inspect = func(ns []nginxNode) {
		for _, n := range ns {
			if (n.words[0] == "access_log" || n.words[0] == "error_log") && len(n.words) != 2 {
				t.Fatal("extra log argument")
			}
			if n.words[0] == "access_log" && !reflect.DeepEqual(n.words, []string{"access_log", "off"}) {
				t.Fatal("extra access log")
			}
			if n.words[0] == "error_log" && !reflect.DeepEqual(n.words, []string{"error_log", "stderr"}) {
				t.Fatal("extra error log")
			}
			inspect(n.children)
		}
	}
	inspect(nodes)
}

func TestRoutingServersAndUngated(t *testing.T) {
	// R-4Y09-SJNV R-T0LE-QYFU R-T1TB-4Q6J R-OPFV-ANMB
	// R-ROEF-QXBZ R-52VV-BMMN R-T5H0-A1EM R-RLYM-ZDUL
	// R-56JK-GXUQ R-XPXO-CMJ2 R-XSDH-460G R-XM9Z-7BAZ R-5A79-M92T R-GPR8-TLS0
	for _, auth := range []bool{false, true} {
		for _, defaultApp := range []bool{false, true} {
			for _, mode := range []string{"none", "guests", "pages"} {
				guests, pages := mode != "none", mode == "pages"
				t.Run(fmt.Sprintf("auth=%t,default=%t,%s", auth, defaultApp, mode), func(t *testing.T) {
					f := newUpFixture(t, "dummy")
					setting := ""
					if guests {
						setting = "guests = true\n"
					}
					if pages {
						setting += "[pages]\n" + pagesPair
					}
					f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), fmt.Sprintf("app = \"dummy\"\ndefault = %t\n", defaultApp)+setting, 0644)
					if auth {
						f.put(filepath.Join(f.worktree, "auth", "etc", "manifest.toml"), "app = \"auth\"\n"+setting, 0644)
					}
					if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" {
						t.Fatalf("up: %d %q", code, diagnostic)
					}
					nodes := parseRoutingConfig(t, upRead(t, filepath.Join(f.data, "nginx", "nginx.conf")))
					http := routingFind(t, nodes, "http")
					defaults := 0
					for _, n := range http.children {
						if n.words[0] != "server" {
							continue
						}
						listens := 0
						for _, d := range n.children {
							if d.words[0] != "listen" {
								continue
							}
							listens++
							if reflect.DeepEqual(d.words, []string{"listen", "127.0.0.1:7400", "default_server"}) {
								defaults++
								routingKeys(t, n.children, "listen", "return")
								routingFind(t, n.children, "return", "404")
							} else if !reflect.DeepEqual(d.words, []string{"listen", "127.0.0.1:7400"}) {
								t.Fatalf("unexpected listen %v", d.words)
							}
						}
						if listens != 1 {
							t.Fatalf("server holds %d listens", listens)
						}
					}
					if defaults != 1 {
						t.Fatalf("default servers %d", defaults)
					}
					var checkListen func([]nginxNode, string)
					checkListen = func(ns []nginxNode, parent string) {
						for _, n := range ns {
							if n.words[0] == "listen" && parent != "server" {
								t.Fatal("listen outside server")
							}
							checkListen(n.children, n.words[0])
						}
					}
					checkListen(nodes, "")
					if auth {
						local := routingServer(t, http, "localhost")
						routingKeys(t, local.children, "listen", "server_name", "return")
						routingFind(t, local.children, "return", "302", "$sandbox_callback_origin$request_uri")
					} else {
						for _, n := range http.children {
							for _, d := range n.children {
								if d.words[0] == "server_name" {
									for _, v := range d.words[1:] {
										if v == "localhost" {
											t.Fatal("localhost server without auth")
										}
									}
								}
							}
						}
					}
					names := []string{"dummy.wip.localhost"}
					if defaultApp {
						names = append(names, "wip.localhost")
					}
					dummy := routingServer(t, http, names...)
					if !defaultApp {
						for _, n := range http.children {
							for _, d := range n.children {
								if d.words[0] == "server_name" {
									for _, v := range d.words[1:] {
										if v == "wip.localhost" {
											t.Fatal("bare sandbox name without default")
										}
									}
								}
							}
						}
					}
					var ungated nginxNode
					if auth {
						ungated = routingServer(t, http, "auth.wip.localhost")
						routingFind(t, dummy.children, "location", "=", "/_sandbox/auth")
					} else {
						ungated = dummy
					}
					keys := []string{"listen", "server_name", "include", "if", "add_header", "add_header", "add_header", "add_header", "add_header", "add_header", "add_header", "location"}
					if auth {
						keys = append(keys, "location", "location")
						check := routingFind(t, ungated.children, "location", "=", "/check")
						routingKeys(t, check.children, "return")
						routingFind(t, check.children, "return", "404")
						open := routingFind(t, ungated.children, "location", "=", "/check/open")
						routingKeys(t, open.children, "return")
						routingFind(t, open.children, "return", "404")
					}
					condition := []string{"if", "($request_method", "=", "OPTIONS)"}
					if pages && !auth {
						keys = append(keys, "set", "set", "location")
						routingPagesServer(t, ungated, "dummy", "https://www.example.com", "/visitor/")
						condition = []string{"if", "($sandbox_preflight", "~", "^OPTIONS(?!/visitor/)/)"}
					}
					routingKeys(t, ungated.children, keys...)
					routingCrossOriginHeaders(t, ungated.children, true)
					routingOptionsBlock(t, ungated.children, condition...)
					loc := routingFind(t, ungated.children, "location", "/")
					locationKeys := []string{"proxy_pass", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header"}
					if !auth {
						locationKeys = append(locationKeys, "proxy_set_header")
						routingFind(t, loc.children, "proxy_set_header", "Origin", "$sandbox_upstream_origin")
					}
					routingKeys(t, loc.children, locationKeys...)
					appName := "dummy"
					if auth {
						appName = "auth"
					}
					routingFind(t, loc.children, "proxy_pass", "http://app_"+appName)
					routingHeaders(t, loc, "", "")
				})
			}
		}
	}
}

func TestRoutingCallbackMapAndHTTPContext(t *testing.T) {
	// R-OQNR-OFD0 R-SCBY-XQLV R-XIMA-202W
	for _, setting := range []struct {
		name string
		port int
	}{
		{"wip", 7400}, {"dev-2", 7411},
	} {
		for _, apps := range [][]appInfo{
			nil, {{Name: "dummy"}}, {{Name: "auth"}}, {{Name: "dummy"}, {Name: "auth"}, {Name: "sites"}},
			{{Name: "auth"}, {Name: "dummy", Guests: true, PagesOrigin: "https://www.example.com", PagesPath: "/visitor/"}},
		} {
			t.Run(fmt.Sprintf("%s/apps=%v", setting.name, apps), func(t *testing.T) {
				nodes := parseRoutingConfig(t, string(renderNginxConfig("/data", "/checkout", setting.name, setting.port, 1234, apps)))
				http := routingFind(t, nodes, "http")
				keys := []string{"access_log", "client_body_temp_path", "proxy_temp_path", "fastcgi_temp_path", "uwsgi_temp_path", "scgi_temp_path", "server_names_hash_bucket_size", "server"}
				for _, args := range [][]string{
					{"$http_origin", "$sandbox_cors_origin"},
					{"$sandbox_cors_origin", "$sandbox_cors_credentials"},
					{"$sandbox_cors_origin", "$sandbox_upstream_origin"},
					{"$request_method $sandbox_cors_credentials", "$sandbox_cors_methods"},
					{"$request_method $sandbox_cors_credentials", "$sandbox_cors_headers"},
					{"$request_method $sandbox_cors_credentials", "$sandbox_cors_max_age"},
					{"$request_method $sandbox_cors_credentials", "$sandbox_cors_expose"},
				} {
					keys = append(keys, "map")
					routingFind(t, http.children, append([]string{"map"}, args...)...)
				}
				hasAuth, pages := false, false
				for _, app := range apps {
					pages = pages || app.PagesPath != ""
					hasAuth = hasAuth || app.Name == "auth"
					keys = append(keys, "upstream", "server")
					routingFind(t, http.children, "upstream", "app_"+app.Name)
					routingServer(t, http, app.Name+"."+setting.name+".localhost")
				}
				if pages {
					keys = append(keys, "map", "map", "map", "map")
					routingPagesMaps(t, http)
				}
				var callbackMaps []nginxNode
				var inspect func([]nginxNode)
				inspect = func(children []nginxNode) {
					for _, node := range children {
						if node.words[0] == "map" && len(node.words) >= 3 && node.words[2] == "$sandbox_callback_origin" {
							callbackMaps = append(callbackMaps, node)
						}
						inspect(node.children)
					}
				}
				inspect(nodes)
				if hasAuth {
					keys = append(keys, "map", "server")
					if len(callbackMaps) != 1 {
						t.Fatalf("callback maps: got %d, want 1", len(callbackMaps))
					}
					callback := routingFind(t, http.children, "map", "$arg_state", "$sandbox_callback_origin")
					routingKeys(t, callback.children, "default", `~^([a-z0-9-]+)\.`)
					routingFind(t, callback.children, "default", fmt.Sprintf("http://auth.%s.localhost:%d", setting.name, setting.port))
					routingFind(t, callback.children, `~^([a-z0-9-]+)\.`, fmt.Sprintf("http://$1.%s.localhost:%d", setting.name, setting.port))
					routingServer(t, http, "localhost")
				} else if len(callbackMaps) != 0 {
					t.Fatalf("callback map without auth: %+v", callbackMaps)
				}
				routingKeys(t, http.children, keys...)
			})
		}
	}
}

func TestRoutingFragmentEscaping(t *testing.T) {
	// R-40PK-FUYY R-SWXP-LN7R
	root := t.TempDir()
	worktree := root + `/a"b'c*d?e[f]g$h\i j;{#`
	wantTree := root + `/a"b'c\*d\?e\[f]g$h\\i j;{#`
	for _, apps := range [][]appInfo{{{Name: "dummy"}}, {{Name: "auth"}, {Name: "dummy", Default: true}}} {
		http := routingFind(t, parseRoutingConfig(t, string(renderNginxConfig("/data", worktree, "wip", 7002, 100, apps))), "http")
		for _, app := range apps {
			names := []string{app.Name + ".wip.localhost"}
			if app.Default {
				names = append(names, "wip.localhost")
			}
			server := routingServer(t, http, names...)
			routingFind(t, server.children, "include", wantTree+"/"+app.Name+"/etc/nginx.conf*")
			includes := 0
			locationSeen := false
			for _, n := range server.children {
				if n.words[0] == "location" {
					locationSeen = true
				}
				if n.words[0] == "include" {
					includes++
					if locationSeen {
						t.Fatal("fragment after location")
					}
				}
			}
			if includes != 1 {
				t.Fatalf("fragment count %d", includes)
			}
		}
	}
}

func TestRoutingGatedLocations(t *testing.T) {
	// R-XTLD-HXR5 R-XNHV-L31O R-XUT9-VPHU R-ZUHI-G1GF R-WL7Y-EMM0 R-XW16-9H8J R-GKVN-AIT8 R-XEYK-WOUT
	// R-8JN0-I3HC R-8KUW-VV81 R-Y0WR-SK7B R-07WE-NIM2 R-094B-1ACR R-Y24O-6BY0
	// R-5GAR-J3SA R-TF87-C7C6 R-XX92-N8Z8 R-XZOV-ESGM R-56JK-GXUQ R-XPXO-CMJ2
	for _, setting := range []struct {
		name, manifest     string
		guests, defaultApp bool
		pages              bool
	}{
		{"unset", "", false, false, false}, {"false", "mcp = false\n", false, false, false}, {"true", "mcp = true\n", false, false, false},
		{"guests-false", "guests = false\n", false, false, false},
		{"guests-true", "guests = true\n", true, false, false},
		{"guests-mcp-false", "guests = true\nmcp = false\n", true, false, false},
		{"guests-mcp-true", "guests = true\nmcp = true\n", true, false, false},
		{"guests-default", "guests = true\ndefault = true\n", true, true, false},
		{"pages", "guests = true\n[pages]\n" + pagesPair, true, false, true},
		{"pages-default", "guests = true\ndefault = true\n[pages]\n" + pagesPair, true, true, true},
	} {
		t.Run(setting.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), "app = \"dummy\"\ndescription = \"Demo\"\n"+setting.manifest, 0644)
			if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" {
				t.Fatalf("up: code %d, diagnostic %q", code, diagnostic)
			}
			http := routingFind(t, parseRoutingConfig(t, upRead(t, filepath.Join(f.data, "nginx", "nginx.conf"))), "http")
			names := []string{"dummy.wip.localhost"}
			if setting.defaultApp {
				names = append(names, "wip.localhost")
			}
			server := routingServer(t, http, names...)
			keys := []string{"listen", "server_name", "include", "if", "add_header", "add_header", "add_header", "add_header", "add_header", "add_header", "add_header", "location", "location", "location", "location", "location", "location", "location", "location", "location", "location", "location", "location", "location", "location", "location", "location"}
			if setting.guests {
				keys = append(keys, "location")
			}
			condition := []string{"if", "($request_method", "=", "OPTIONS)"}
			if setting.pages {
				keys = append(keys, "set", "set", "location")
				routingPagesServer(t, server, "dummy", "https://www.example.com", "/visitor/")
				condition = []string{"if", "($sandbox_preflight", "~", "^OPTIONS(?!/visitor/)/)"}
			}
			routingKeys(t, server.children, keys...)
			routingCrossOriginHeaders(t, server.children, true)
			routingOptionsBlock(t, server.children, condition...)
			routingFind(t, server.children, "listen", "127.0.0.1:7400")
			routingFind(t, server.children, "include", filepath.Join(f.worktree, "dummy", "etc", "nginx.conf*"))
			checks := [][2]string{{"/_sandbox/auth", "/check"}}
			if setting.guests {
				checks = append(checks, [2]string{"/_sandbox/auth_open", "/check/open"})
			}
			for _, pair := range checks {
				check := routingFind(t, server.children, "location", "=", pair[0])
				routingKeys(t, check.children, "internal", "proxy_pass", "proxy_pass_request_body", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header")
				routingFind(t, check.children, "internal")
				routingFind(t, check.children, "proxy_pass", "http://app_auth"+pair[1])
				routingFind(t, check.children, "proxy_pass_request_body", "off")
				routingFind(t, check.children, "proxy_set_header", "Content-Length", "")
				routingFind(t, check.children, "proxy_set_header", "X-Original-Method", "$request_method")
				routingFind(t, check.children, "proxy_set_header", "X-Original-Host", "$host")
				routingFind(t, check.children, "proxy_set_header", "X-Original-URI", "$request_uri")
				routingHeaders(t, check, "", "")
				routingFind(t, check.children, "proxy_set_header", "Origin", "$sandbox_upstream_origin")
			}
			for _, spec := range []struct {
				args    []string
				handler string
			}{{[]string{"location", "/"}, "signin"}, {[]string{"location", "=", "/mcp"}, "bearer"}, {[]string{"location", "^~", "/mcp/"}, "bearer"}, {[]string{"location", "=", "/api"}, "api"}, {[]string{"location", "^~", "/api/"}, "api"}, {[]string{"location", "~", "/(info/refs|git-upload-pack|git-receive-pack)$"}, "git"}} {
				loc := routingFind(t, server.children, spec.args...)
				open := setting.guests && spec.handler == "signin"
				keys := []string{"auth_request", "auth_request_set", "auth_request_set", "proxy_pass", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header", "proxy_set_header"}
				checkPath := "/_sandbox/auth"
				if open {
					checkPath = "/_sandbox/auth_open"
				} else {
					keys = append(keys, "error_page")
				}
				if spec.handler == "bearer" {
					keys = append(keys, "error_page")
				}
				routingKeys(t, loc.children, keys...)
				routingFind(t, loc.children, "auth_request", checkPath)
				routingFind(t, loc.children, "auth_request_set", "$sandbox_user_id", "$upstream_http_x_user_id")
				routingFind(t, loc.children, "auth_request_set", "$sandbox_user_email", "$upstream_http_x_user_email")
				if !open {
					routingFind(t, loc.children, "error_page", "401", "=", "@sandbox_"+spec.handler)
				}
				if spec.handler == "bearer" {
					routingFind(t, loc.children, "error_page", "403", "=", "@sandbox_invalid_token")
				}
				routingFind(t, loc.children, "proxy_pass", "http://app_dummy")
				routingHeaders(t, loc, "$sandbox_user_id", "$sandbox_user_email")
				routingFind(t, loc.children, "proxy_set_header", "Origin", "$sandbox_upstream_origin")
			}
			for _, handler := range []string{"signin", "bearer", "git", "api"} {
				loc := routingFind(t, server.children, "location", "@sandbox_"+handler)
				routingKeys(t, loc.children, "satisfy", "allow", "try_files")
				routingFind(t, loc.children, "satisfy", "any")
				routingFind(t, loc.children, "allow", "all")
				routingFind(t, loc.children, "try_files", "/.sandbox-none", "@sandbox_"+handler+"_reply")
			}
			signin := routingFind(t, server.children, "location", "@sandbox_signin_reply")
			routingKeys(t, signin.children, "return")
			routingFind(t, signin.children, "return", "302", "http://auth.wip.localhost:7400/?return=$scheme://$http_host$request_uri")
			bearer := routingFind(t, server.children, "location", "@sandbox_bearer_reply")
			routingKeys(t, bearer.children, "default_type", "add_header", "add_header", "add_header", "add_header", "add_header", "return")
			routingCrossOriginHeaders(t, bearer.children, false)
			routingFind(t, bearer.children, "default_type", "text/plain")
			routingFind(t, bearer.children, "add_header", "WWW-Authenticate", `Bearer realm="ikigenba", resource_metadata="http://mcp.wip.localhost:7400/.well-known/oauth-protected-resource"`, "always")
			routingFind(t, bearer.children, "return", "401", "authentication required: send Authorization: Bearer <token>\n")
			invalid := routingFind(t, server.children, "location", "@sandbox_invalid_token")
			routingKeys(t, invalid.children, "default_type", "add_header", "add_header", "add_header", "add_header", "add_header", "return")
			routingCrossOriginHeaders(t, invalid.children, false)
			routingFind(t, invalid.children, "default_type", "text/plain")
			routingFind(t, invalid.children, "add_header", "WWW-Authenticate", `Bearer error="invalid_token", resource_metadata="http://mcp.wip.localhost:7400/.well-known/oauth-protected-resource"`, "always")
			routingFind(t, invalid.children, "return", "401", "authentication required: send Authorization: Bearer <token>\n")
			git := routingFind(t, server.children, "location", "@sandbox_git_reply")
			routingKeys(t, git.children, "default_type", "add_header", "add_header", "add_header", "add_header", "add_header", "return")
			routingCrossOriginHeaders(t, git.children, false)
			routingFind(t, git.children, "default_type", "text/plain")
			routingFind(t, git.children, "add_header", "WWW-Authenticate", `Basic realm="ikigenba"`, "always")
			routingFind(t, git.children, "return", "401", "authentication required: send your token as the password\n")
			api := routingFind(t, server.children, "location", "@sandbox_api_reply")
			routingKeys(t, api.children, "default_type", "add_header", "add_header", "add_header", "add_header", "add_header", "return")
			routingCrossOriginHeaders(t, api.children, false)
			routingFind(t, api.children, "default_type", "text/plain")
			routingFind(t, api.children, "add_header", "WWW-Authenticate", `Bearer realm="ikigenba"`, "always")
			routingFind(t, api.children, "return", "401", "authentication required: sign in or send Authorization: Bearer <token>\n")
		})
	}
}

func TestRoutingBearerMetadataWithMCPApp(t *testing.T) {
	// R-XX92-N8Z8 R-XZOV-ESGM
	apps := []appInfo{{Name: "auth"}, {Name: "dummy"}, {Name: "mcp"}}
	http := routingFind(t, parseRoutingConfig(t, string(renderNginxConfig("/data", "/worktree", "dev", 7411, 100, apps))), "http")
	server := routingServer(t, http, "dummy.dev.localhost")
	for _, reply := range []struct{ location, challenge string }{
		{"@sandbox_bearer_reply", `Bearer realm="ikigenba", resource_metadata="http://mcp.dev.localhost:7411/.well-known/oauth-protected-resource"`},
		{"@sandbox_invalid_token", `Bearer error="invalid_token", resource_metadata="http://mcp.dev.localhost:7411/.well-known/oauth-protected-resource"`},
	} {
		loc := routingFind(t, server.children, "location", reply.location)
		routingKeys(t, loc.children, "default_type", "add_header", "add_header", "add_header", "add_header", "add_header", "return")
		routingCrossOriginHeaders(t, loc.children, false)
		routingFind(t, loc.children, "default_type", "text/plain")
		routingFind(t, loc.children, "add_header", "WWW-Authenticate", reply.challenge, "always")
		routingFind(t, loc.children, "return", "401", "authentication required: send Authorization: Bearer <token>\n")
	}
}

func TestRoutingNginxUnit(t *testing.T) {
	// R-5DLC-QFHT R-GNWE-DBPF R-ZVXT-SZ9R R-XPV3-ACF5 R-XON6-WKOG R-ZZLI-YAHU
	data := "/tmp/a b%c$d/ikigenba/sandbox/wip"
	text := string(renderNginxUnit(data, "wip"))
	sections := make(map[string][]string)
	var section string
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = line
			if _, exists := sections[section]; exists {
				t.Fatal("duplicate section")
			}
			sections[section] = nil
			continue
		}
		sections[section] = append(sections[section], line)
	}
	if len(sections) != 2 || len(sections["[Unit]"]) != 1 || sections["[Unit]"][0] != "Description=sandbox wip: nginx" {
		t.Fatalf("unit sections: %v", sections)
	}
	settings := make(map[string][]string)
	for _, line := range sections["[Service]"] {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("invalid setting: %s", line)
		}
		settings[key] = append(settings[key], value)
	}
	if len(settings) != 5 {
		t.Fatalf("service keys: %v", settings)
	}
	for key, want := range map[string]string{"Type": "forking", "Slice": "sandbox-wip-core.slice", "PIDFile": "/tmp/a b%%c$d/ikigenba/sandbox/wip/nginx/nginx.pid"} {
		if !reflect.DeepEqual(settings[key], []string{want}) {
			t.Fatalf("%s: %v", key, settings[key])
		}
	}
	if len(settings["ExecStart"]) != 1 {
		t.Fatalf("start settings: %v", settings["ExecStart"])
	}
	start := settings["ExecStart"][0]
	words := parseRoutingConfig(t, "exec "+start+";")[0].words[1:]
	if len(words) != 7 || words[0] != "nginx" {
		t.Fatalf("start command: %v", words)
	}
	pairs := make(map[string]string)
	for n := 1; n < len(words); n += 2 {
		if _, exists := pairs[words[n]]; exists {
			t.Fatal("duplicate start flag")
		}
		pairs[words[n]] = words[n+1]
	}
	wantPairs := map[string]string{"-p": "/tmp/a b%%c$$d/ikigenba/sandbox/wip/nginx", "-c": "/tmp/a b%%c$$d/ikigenba/sandbox/wip/nginx/nginx.conf", "-e": "stderr"}
	if !reflect.DeepEqual(pairs, wantPairs) {
		t.Fatalf("start pairs got %v want %v", pairs, wantPairs)
	}
	for _, path := range []string{wantPairs["-p"], wantPairs["-c"]} {
		if !strings.Contains(start, `"`+path+`"`) {
			t.Fatalf("unit path not quoted: %s", path)
		}
	}
	if !reflect.DeepEqual(settings["ExecReload"], []string{start + " -t", start + " -s reload"}) {
		t.Fatalf("reload order/commands: %v", settings["ExecReload"])
	}
}

func TestRoutingCrossOriginMaps(t *testing.T) {
	// R-ZZD3-Z4F7 R-01SW-QNWL R-030T-4FNA R-048P-I7DZ
	for _, setting := range []struct {
		name string
		port int
		apps []appInfo
	}{
		{"wip", 7400, []appInfo{{Name: "auth"}, {Name: "dummy"}}},
		{"wip", 7400, []appInfo{{Name: "dummy"}}},
		{"dev", 7411, []appInfo{{Name: "auth"}, {Name: "dummy"}, {Name: "sites"}}},
	} {
		t.Run(fmt.Sprintf("%s/%d/%d", setting.name, setting.port, len(setting.apps)), func(t *testing.T) {
			http := routingFind(t, parseRoutingConfig(t, string(renderNginxConfig("/data", "/tree", setting.name, setting.port, 100, setting.apps))), "http")
			origin := routingFind(t, http.children, "map", "$http_origin", "$sandbox_cors_origin")
			pattern := fmt.Sprintf(`~^http://sites\.%s\.localhost:%d$`, setting.name, setting.port)
			routingKeys(t, origin.children, "default", pattern)
			routingFind(t, origin.children, "default", "")
			routingFind(t, origin.children, pattern, "$http_origin")
			credentials := routingFind(t, http.children, "map", "$sandbox_cors_origin", "$sandbox_cors_credentials")
			routingKeys(t, credentials.children, "", "default")
			routingFind(t, credentials.children, "", "")
			routingFind(t, credentials.children, "default", "true")
			for _, header := range [][2]string{
				{"methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS"},
				{"headers", "Content-Type, Accept, Mcp-Session-Id, Mcp-Protocol-Version, Last-Event-ID"},
				{"max_age", "600"},
			} {
				mapping := routingFind(t, http.children, "map", "$request_method $sandbox_cors_credentials", "$sandbox_cors_"+header[0])
				routingKeys(t, mapping.children, "default", "OPTIONS true")
				routingFind(t, mapping.children, "default", "")
				routingFind(t, mapping.children, "OPTIONS true", header[1])
			}
			expose := routingFind(t, http.children, "map", "$request_method $sandbox_cors_credentials", "$sandbox_cors_expose")
			routingKeys(t, expose.children, "default", "OPTIONS true", "~ true$")
			routingFind(t, expose.children, "default", "")
			routingFind(t, expose.children, "OPTIONS true", "")
			routingFind(t, expose.children, "~ true$", "Mcp-Session-Id, WWW-Authenticate")
		})
	}
}

func TestRoutingUpstreamOriginMap(t *testing.T) {
	// R-XL22-TJKA
	for _, apps := range [][]appInfo{
		{{Name: "auth"}, {Name: "dummy"}},
		{{Name: "dummy"}},
		{{Name: "auth"}, {Name: "dummy", Default: true, Guests: true}, {Name: "sites"}},
		{{Name: "auth"}, {Name: "dummy", Guests: true, PagesOrigin: "https://www.example.com", PagesPath: "/visitor/"}},
	} {
		nodes := parseRoutingConfig(t, string(renderNginxConfig("/data", "/tree", "wip", 7400, 100, apps)))
		http := routingFind(t, nodes, "http")
		mapping := routingFind(t, http.children, "map", "$sandbox_cors_origin", "$sandbox_upstream_origin")
		routingKeys(t, mapping.children, "", "default")
		routingFind(t, mapping.children, "", "$http_origin")
		routingFind(t, mapping.children, "default", "")
		var inspect func([]nginxNode, string)
		inspect = func(nodes []nginxNode, origin string) {
			for _, node := range nodes {
				if len(node.words) > 1 && node.words[0] == "proxy_set_header" && node.words[1] == "Origin" && !reflect.DeepEqual(node.words, []string{"proxy_set_header", "Origin", origin}) {
					t.Fatalf("unexpected origin header: %v", node.words)
				}
				childOrigin := "$sandbox_upstream_origin"
				if reflect.DeepEqual(node.words, []string{"location", "~", "^/visitor/"}) {
					childOrigin = "$http_origin"
				}
				inspect(node.children, childOrigin)
			}
		}
		inspect(nodes, "$sandbox_upstream_origin")
	}
}

func routingCrossOriginHeaders(t *testing.T, nodes []nginxNode, preflight bool) {
	t.Helper()
	headers := [][2]string{
		{"Access-Control-Allow-Origin", "$sandbox_cors_origin"},
		{"Access-Control-Allow-Credentials", "$sandbox_cors_credentials"},
		{"Access-Control-Expose-Headers", "$sandbox_cors_expose"},
		{"Vary", "Origin"},
	}
	if preflight {
		headers = append(headers, [2]string{"Access-Control-Allow-Methods", "$sandbox_cors_methods"}, [2]string{"Access-Control-Allow-Headers", "$sandbox_cors_headers"}, [2]string{"Access-Control-Max-Age", "$sandbox_cors_max_age"})
	}
	var got []nginxNode
	for _, node := range nodes {
		if node.words[0] == "add_header" && (len(node.words) < 2 || node.words[1] != "WWW-Authenticate") {
			got = append(got, node)
		}
	}
	if len(got) != len(headers) {
		t.Fatalf("cross-origin headers: got %v, want %d", got, len(headers))
	}
	for _, header := range headers {
		routingFind(t, got, "add_header", header[0], header[1], "always")
	}
}

func TestRoutingCrossOriginServersAndReplies(t *testing.T) {
	// R-05GL-VZ4O R-XJU6-FRTL R-XOPR-YUSD
	for _, setting := range []struct {
		name string
		apps []appInfo
	}{
		{"gated", []appInfo{{Name: "auth"}, {Name: "dummy", Default: true}}},
		{"guests", []appInfo{{Name: "auth", Guests: true}, {Name: "dummy", Default: true, Guests: true}}},
		{"ungated", []appInfo{{Name: "dummy", Default: true, Guests: true}}},
		{"pages", []appInfo{{Name: "auth"}, {Name: "dummy", Default: true, Guests: true, PagesOrigin: "https://www.example.com", PagesPath: "/visitor/"}}},
		{"pages-ungated", []appInfo{{Name: "dummy", Default: true, Guests: true, PagesOrigin: "https://www.example.com", PagesPath: "/visitor/"}}},
	} {
		t.Run(setting.name, func(t *testing.T) {
			nodes := parseRoutingConfig(t, string(renderNginxConfig("/data", "/tree", "wip", 7400, 100, setting.apps)))
			http := routingFind(t, nodes, "http")
			wantIfs := len(setting.apps)
			for _, app := range setting.apps {
				names := []string{app.Name + ".wip.localhost"}
				if app.Default {
					names = append(names, "wip.localhost")
				}
				server := routingServer(t, http, names...)
				// At server level these seven directives also prove exactly one
				// value for each header, with no challenge header beside them.
				routingCrossOriginHeaders(t, server.children, true)
				count := 0
				for _, node := range server.children {
					if node.words[0] == "add_header" {
						count++
					}
				}
				if count != 7 {
					t.Fatalf("server has %d add_header directives", count)
				}
				if app.PagesPath == "" {
					routingOptionsBlock(t, server.children, "if", "($request_method", "=", "OPTIONS)")
				} else {
					wantIfs++
					routingPagesServer(t, server, app.Name, app.PagesOrigin, app.PagesPath)
				}
				includeSeen := false
				for _, node := range server.children {
					if node.words[0] == "include" {
						includeSeen = true
					}
					if node.words[0] == "if" && includeSeen {
						t.Fatal("OPTIONS block follows fragment include")
					}
				}
			}
			ifCount := 0
			var inspect func([]nginxNode, bool)
			inspect = func(nodes []nginxNode, ifAllowed bool) {
				for _, node := range nodes {
					if node.words[0] == "if" {
						if !ifAllowed {
							t.Fatal("if block outside an app server and a pages location")
						}
						ifCount++
					}
					pagesLocation := reflect.DeepEqual(node.words, []string{"location", "~", "^/visitor/"})
					if node.words[0] == "location" && !pagesLocation {
						reply := len(node.words) == 2 && (node.words[1] == "@sandbox_bearer_reply" || node.words[1] == "@sandbox_invalid_token" || node.words[1] == "@sandbox_git_reply" || node.words[1] == "@sandbox_api_reply")
						if reply {
							routingCrossOriginHeaders(t, node.children, false)
							count := 0
							for _, directive := range node.children {
								if directive.words[0] == "add_header" {
									count++
								}
							}
							if count != 5 {
								t.Fatalf("reply has %d add_header directives", count)
							}
						} else {
							for _, directive := range node.children {
								if directive.words[0] == "add_header" {
									t.Fatalf("unexpected location header: %v", node.words)
								}
							}
						}
					}
					childIfAllowed := pagesLocation
					if reflect.DeepEqual(node.words, []string{"server"}) {
						for _, directive := range node.children {
							if directive.words[0] == "server_name" && strings.HasSuffix(directive.words[1], ".wip.localhost") {
								childIfAllowed = true
							}
						}
					}
					inspect(node.children, childIfAllowed)
				}
			}
			inspect(nodes, false)
			if ifCount != wantIfs {
				t.Fatalf("OPTIONS blocks: %d, want %d", ifCount, wantIfs)
			}
		})
	}
}

func routingPagesMaps(t *testing.T, http nginxNode) {
	t.Helper()
	origin := routingFind(t, http.children, "map", "$sandbox_pages_allowed $http_origin", "$sandbox_pages_origin")
	routingKeys(t, origin.children, "default", `~^(\S+) \1$`)
	routingFind(t, origin.children, "default", "")
	routingFind(t, origin.children, `~^(\S+) \1$`, "$http_origin")
	for _, header := range [][2]string{{"methods", "GET, POST"}, {"headers", "Content-Type"}, {"max_age", "600"}} {
		mapping := routingFind(t, http.children, "map", "$request_method $sandbox_pages_origin", "$sandbox_pages_"+header[0])
		routingKeys(t, mapping.children, "default", "~^OPTIONS .")
		routingFind(t, mapping.children, "default", "")
		routingFind(t, mapping.children, "~^OPTIONS .", header[1])
	}
	count := 0
	for _, node := range http.children {
		if node.words[0] == "map" && strings.HasPrefix(node.words[2], "$sandbox_pages_") {
			count++
		}
	}
	if count != 4 {
		t.Fatalf("pages maps: %d, want 4", count)
	}
}

func TestRoutingPages(t *testing.T) {
	// R-YANY-UQ4V R-YBVV-8HVK R-YD3R-M9M9 R-YEBO-01CY
	type pages struct{ origin, path string }
	site := pages{"https://www.example.com", "/visitor/"}
	for _, setting := range []struct {
		name  string
		port  int
		apps  []string
		pages map[string]pages
	}{
		{"wip", 7400, []string{"auth", "dummy"}, map[string]pages{"dummy": site}},
		{"wip", 7400, []string{"dummy"}, map[string]pages{"dummy": site}},
		{"dev", 7411, []string{"auth", "dummy"}, map[string]pages{"dummy": site}},
		{"wip", 7400, []string{"auth", "dummy", "notes"}, map[string]pages{"dummy": site}},
		{"wip", 7400, []string{"auth", "dummy", "notes"}, map[string]pages{"dummy": site, "notes": {"https://other.example.org", "/v1/open_calls/"}}},
	} {
		t.Run(fmt.Sprintf("%s/%v/%d", setting.name, setting.apps, len(setting.pages)), func(t *testing.T) {
			f := newUpFixture(t)
			f.worktree = filepath.Join(f.root, setting.name)
			f.data = filepath.Join(f.state, "ikigenba", "sandbox", setting.name)
			record, err := json.Marshal(registry{Sandboxes: []registryEntry{{Name: setting.name, Port: setting.port, Worktree: f.worktree, Apps: []registryApp{}}}})
			if err != nil {
				t.Fatal(err)
			}
			f.put(filepath.Join(f.state, "ikigenba", "sandbox", "registry.json"), string(record), 0600)
			config := func(withPages bool) nginxNode {
				t.Helper()
				for _, app := range setting.apps {
					manifest := fmt.Sprintf("app = %q\n", app)
					if grant, ok := setting.pages[app]; ok && withPages {
						manifest += fmt.Sprintf("guests = true\n[pages]\norigin = %q\npath = %q\n", grant.origin, grant.path)
					}
					f.put(filepath.Join(f.worktree, app, "etc", "manifest.toml"), manifest, 0644)
				}
				return routingFind(t, parseRoutingConfig(t, routingUp(t, f)), "http")
			}
			without, with := config(false), config(true)
			routingNoPages(t, without)
			routingPagesMaps(t, with)
			for _, app := range setting.apps {
				host := app + "." + setting.name + ".localhost"
				server := routingServer(t, with, host)
				if grant, ok := setting.pages[app]; ok {
					routingPagesServer(t, server, app, grant.origin, grant.path)
				} else if !reflect.DeepEqual(server, routingServer(t, without, host)) {
					t.Fatalf("another app's pages changed %s's server", app)
				}
			}
			// Servers of no app: the default server and bare localhost.
			plain := func(http nginxNode) []nginxNode {
				var servers []nginxNode
				for _, node := range http.children {
					if node.words[0] == "server" && !slices.ContainsFunc(node.children, func(d nginxNode) bool { return d.words[0] == "include" }) {
						servers = append(servers, node)
					}
				}
				return servers
			}
			if !reflect.DeepEqual(plain(with), plain(without)) {
				t.Fatal("pages changed a server of no app")
			}
		})
	}
}

func TestRoutingPagesIgnoredForAuth(t *testing.T) {
	// R-YANY-UQ4V
	f := newUpFixture(t, "auth", "dummy")
	before := routingUp(t, f)
	f.put(filepath.Join(f.worktree, "auth", "etc", "manifest.toml"), "app = \"auth\"\nguests = true\n[pages]\n"+pagesPair, 0644)
	after := routingUp(t, f)
	if after != before {
		t.Fatal("auth's guests and pages changed the configuration")
	}
	routingNoPages(t, nginxNode{children: parseRoutingConfig(t, after)})
	f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), "app = \"dummy\"\nguests = true\n[pages]\n", 0644)
	routingNoPages(t, nginxNode{children: parseRoutingConfig(t, routingUp(t, f))})
}

func routingUp(t *testing.T, f *upFixture) string {
	t.Helper()
	if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" {
		t.Fatalf("up: %d %q", code, diagnostic)
	}
	return upRead(t, filepath.Join(f.data, "nginx", "nginx.conf"))
}

// routingNoPages checks that nothing below a node belongs to a pages grant.
func routingNoPages(t *testing.T, parent nginxNode) {
	t.Helper()
	for _, node := range parent.children {
		if node.words[0] == "set" || node.words[0] == "proxy_hide_header" {
			t.Fatalf("directive without pages: %q", node.words)
		}
		for _, word := range node.words {
			if strings.Contains(word, "$sandbox_pages_") || strings.Contains(word, "$sandbox_preflight") {
				t.Fatalf("variable without pages: %q", node.words)
			}
		}
		routingNoPages(t, node)
	}
}
