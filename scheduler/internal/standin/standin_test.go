package standin_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/standin"
)

const (
	events    = google.CalendarURL + "/calendars/primary/events"
	inserting = events + "?sendUpdates=none"
	messages  = google.GmailURL + "/users/me/messages/send"
	grantType = "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer&assertion=made-up"
	hour      = `"start":{"dateTime":"2027-01-07T16:00:00Z"},"end":{"dateTime":"2027-01-07T17:00:00Z"}`
	id        = "madeupid0123"
)

func list() string {
	return events + "?" + url.Values{
		"singleEvents": {"true"}, "maxResults": {"250"}, "maxAttendees": {"1"},
		"timeMin": {"2027-01-01T00:00:00Z"}, "timeMax": {"2027-01-02T00:00:00Z"}, "fields": {"nextPageToken,items(id)"},
	}.Encode()
}

func event(id string) string { return `{"id":"` + id + `",` + hour + `}` }

func message(raw []byte) string {
	return `{"raw":"` + base64.URLEncoding.EncodeToString(raw) + `"}`
}

// rig is the stand-in under test and the folder it answers from.
type rig struct {
	t      *testing.T
	dir    string
	client *http.Client
	token  string
}

// newRig has a token, so that the folders are there.
func newRig(t *testing.T) *rig {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state", "stand-in")
	r := &rig{t: t, dir: dir, client: standin.Client(dir)}
	status, body := r.ask(http.MethodPost, google.AccessURL, grantType)
	r.token, _ = body["access_token"].(string)
	if status != 200 || r.token == "" {
		t.Fatalf("no token: %d %v", status, body)
	}
	return r
}

// ask makes a request with the rig's token and returns the answer's object.
func (r *rig) ask(method, target, body string) (int, map[string]any) {
	r.t.Helper()
	request, err := http.NewRequestWithContext(context.Background(), method, target, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	if r.token != "" {
		request.Header.Set("Authorization", "Bearer "+r.token)
	}
	return r.do(request)
}

func (r *rig) do(request *http.Request) (int, map[string]any) {
	r.t.Helper()
	response, err := r.client.Do(request)
	if err != nil {
		r.t.Error(err)
		return 0, nil
	}
	data, err := io.ReadAll(response.Body)
	if err = errors.Join(err, response.Body.Close()); err != nil {
		r.t.Error(err)
	}
	var object map[string]any
	if len(data) > 0 {
		if err := json.Unmarshal(data, &object); err != nil {
			r.t.Errorf("answered %q", data)
		}
	}
	// R-NP2O-XPL4: no refusal, of any test here, holds the token.
	if response.StatusCode >= 400 && r.token != "" {
		if said := fmt.Sprint(object); tells(said, r.token) {
			r.t.Errorf("the refusal %q tells the token", said)
		}
	}
	return response.StatusCode, object
}

// tells reports whether said holds token, or 20 bytes of it in a row.
func tells(said, token string) bool {
	for i := 0; i+20 <= len(token); i++ {
		if strings.Contains(said, token[i:i+20]) {
			return true
		}
	}
	return strings.Contains(said, token)
}

func (r *rig) want(status int, method, target, body string) map[string]any {
	r.t.Helper()
	got, object := r.ask(method, target, body)
	if got != status {
		r.t.Errorf("%s %.200s answered %d, want %d", method, target, got, status)
	}
	return object
}

func (r *rig) path(name string) string { return filepath.Join(r.dir, filepath.FromSlash(name)) }

func (r *rig) write(name, body string) {
	r.t.Helper()
	if err := os.WriteFile(r.path(name), []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) remove(name string) {
	r.t.Helper()
	if err := os.RemoveAll(r.path(name)); err != nil {
		r.t.Fatal(err)
	}
}

// files returns every file under the folder with what it holds, and every
// folder.
func (r *rig) files() map[string]string {
	r.t.Helper()
	all := map[string]string{}
	folder := os.DirFS(r.dir)
	err := fs.WalkDir(folder, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			all[name] = "folder"
			return err
		}
		data, err := fs.ReadFile(folder, name)
		all[name] = string(data)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return all
}

// listed returns the events the list gives, by id.
func (r *rig) listed() map[string]any {
	r.t.Helper()
	page := r.want(200, http.MethodGet, list(), "")
	if page["nextPageToken"] != nil {
		r.t.Error("another page")
	}
	items, ok := page["items"].([]any)
	if !ok {
		r.t.Fatalf("listed %v", page)
	}
	all := map[string]any{}
	for _, item := range items {
		one, _ := item.(map[string]any)
		name, _ := one["id"].(string)
		if _, twice := all[name]; twice || name == "" {
			r.t.Errorf("listed %v", item)
		}
		all[name] = one
	}
	return all
}

func reason(object map[string]any) any {
	fault, _ := object["error"].(map[string]any)
	list, _ := fault["errors"].([]any)
	if len(list) == 0 {
		return nil
	}
	first, _ := list[0].(map[string]any)
	return first["reason"]
}

func TestDeclarations(t *testing.T) {
	// R-V6KD-FP9R
	const eventsMost, mailsMost, fileMost int = standin.MaxEvents, standin.MaxMails, standin.MaxFile
	if eventsMost != 50 || mailsMost != 50 || fileMost != 65536 {
		t.Error(eventsMost, mailsMost, fileMost)
	}
	for _, client := range []func(string) *http.Client{standin.Client} {
		if client(t.TempDir()) == nil {
			t.Error("no client")
		}
	}
}

func TestNothingIsSent(t *testing.T) {
	// R-V6KD-FP9R
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	reached := make(chan struct{}, 10)
	server := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached <- struct{}{} })}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	r := newRig(t)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		r.want(400, method, "http://"+listener.Addr().String()+"/", "")
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		t.Error(err)
	}
	if len(reached) != 0 {
		t.Error("a request left the stand-in")
	}
}

func TestFolders(t *testing.T) {
	// R-B8XM-VGO5
	r := newRig(t)
	if got, want := r.files(), (map[string]string{".": "folder", "events": "folder", "mails": "folder"}); !reflect.DeepEqual(got, want) {
		t.Errorf("made %v", got)
	}
	r.want(200, http.MethodPost, inserting, event(id))
	r.want(200, http.MethodPost, messages, message([]byte("made-up")))
	for name, mode := range map[string]fs.FileMode{
		".": 0o700, "events": 0o700, "mails": 0o700, "events/" + id + ".json": 0o600, "mails/000001.eml": 0o600,
	} {
		info, err := os.Stat(r.path(name))
		if err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v, want %v (%v)", name, info.Mode(), mode, err)
		}
	}

	// A refused first request makes them too, beside what is there.
	early := &rig{t: t, dir: t.TempDir(), client: standin.Client("")}
	early.client = standin.Client(early.dir)
	early.write("refuse", "outage")
	if err := os.Mkdir(early.path("events"), 0o700); err != nil {
		t.Fatal(err)
	}
	early.write("events/byhand.json", `{}`)
	early.want(503, http.MethodPost, google.AccessURL, grantType)
	want := map[string]string{".": "folder", "events": "folder", "mails": "folder", "refuse": "outage", "events/byhand.json": `{}`}
	if got := early.files(); !reflect.DeepEqual(got, want) {
		t.Errorf("made %v", got)
	}
}

func TestFolderIsReadEachTime(t *testing.T) {
	// R-B8XM-VGO5
	r := newRig(t)
	r.want(200, http.MethodPost, inserting, event(id))
	r.want(200, http.MethodPost, messages, message([]byte("made-up")))
	before := r.files()

	r.client = standin.Client(r.dir) // as after a restart
	r.want(200, http.MethodGet, events+"/"+id, "")
	if got := r.files(); !reflect.DeepEqual(got, before) {
		t.Errorf("a restart changed %v to %v", before, got)
	}
	r.write("events/byhand.json", `{`+hour+`}`)
	if got := r.listed(); len(got) != 2 || got["byhand"] == nil {
		t.Errorf("listed %v", got)
	}
	r.remove("events/" + id + ".json")
	if got := r.listed(); len(got) != 1 || got["byhand"] == nil {
		t.Errorf("listed %v", got)
	}
	r.want(200, http.MethodPost, messages, message([]byte("second")))
	if got := r.files()["mails/000002.eml"]; got != "second" {
		t.Errorf("the second message is %q", got)
	}
	r.write("refuse", "outage")
	r.want(503, http.MethodGet, list(), "")
	r.remove("refuse")
	r.want(200, http.MethodGet, list(), "")
}

// R-NP2O-XPL4: what the scheduler's own client makes of a refusal is what the
// stand-in said, with nothing hidden.
func TestRefusalsReadWhole(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t)
	now := func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }
	client := google.New(google.Config{
		HTTP: r.client, Key: google.Key{Email: "scheduler@example.com", ID: "made-up", Private: private}, Account: "owner@example.com",
		Telemetry: telemetry.New(telemetry.Config{Service: "scheduler", Sink: new(telemetry.Capture), Now: now}), Now: now,
	})
	busy := func() error {
		_, err := client.Busy(context.Background(), now(), now().Add(time.Hour), time.UTC)
		return err
	}
	send := func() error { return client.Send(context.Background(), []byte("made up")) }
	for _, x := range []struct {
		word           string
		call           func() error
		method, target string
		body           string
	}{
		{"calendar", busy, http.MethodGet, list(), ""},
		{"gmail", send, http.MethodPost, messages, message([]byte("made up"))},
		// The client has a token by now, so that its request is refused first.
		{"token", busy, http.MethodGet, list(), ""},
		// It threw that token away, so that asking for another is refused.
		{"token", busy, http.MethodPost, google.AccessURL, grantType},
	} {
		if err := busy(); x.word != "token" && err != nil {
			t.Fatal(err)
		}
		r.write("refuse", x.word)
		_, answer := r.ask(x.method, x.target, x.body)
		code, _ := answer["error"].(string)
		description, _ := answer["error_description"].(string)
		if fault, ok := answer["error"].(map[string]any); ok {
			code, _ = reason(answer).(string)
			description, _ = fault["message"].(string)
		}
		var denied *google.DeniedError
		if err := x.call(); !errors.As(err, &denied) {
			t.Fatalf("%s: %v", x.word, err)
		}
		if code == "" || description == "" || denied.Code != code || denied.Description != description {
			t.Errorf("%s: %q %q, want %q %q", x.word, denied.Code, denied.Description, code, description)
		}
		if x.word != "token" {
			r.remove("refuse")
		}
	}
}

func TestTokensAndStrangers(t *testing.T) {
	// R-NP2O-XPL4
	r := newRig(t)
	for _, body := range []string{grantType, "assertion=other", ""} {
		got := r.want(200, http.MethodPost, google.AccessURL, body)
		if token, _ := got["access_token"].(string); token == "" || got["expires_in"] != 3600.0 {
			t.Errorf("gave %v", got)
		}
	}
	for _, target := range []string{list(), events + "/" + id, messages, google.CalendarURL + "/unknown"} {
		for _, header := range []string{"", "Bearer ", "Bearer other", r.token, "Bearer " + r.token + "x"} {
			request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", header)
			if status, body := r.do(request); status != 401 || reason(body) != "authError" {
				t.Errorf("%s with %q: %d %v", target, header, status, body)
			}
		}
	}
	for _, ask := range [][3]string{
		{http.MethodGet, google.CalendarURL + "/calendars/primary", ""},
		{http.MethodGet, google.CalendarURL + "/calendars/other/events/" + id, ""},
		{http.MethodGet, events, ""},
		{http.MethodGet, strings.Replace(list(), "singleEvents=true", "singleEvents=false", 1), ""},
		{http.MethodGet, list() + "&pageToken=two", ""},
		{http.MethodGet, events + "/", ""},
		{http.MethodGet, events + "/a/b", ""},
		{http.MethodPut, events + "/" + id, event(id)},
		{http.MethodDelete, events + "/" + id, ""},
		{http.MethodDelete, events + "/" + id + "?sendUpdates=none", ""},
		{http.MethodPost, events, event(id)},
		{http.MethodPost, events + "?sendUpdates=all", event(id)},
		{http.MethodPost, inserting, "words"},
		{http.MethodPost, inserting, "null"},
		{http.MethodGet, messages, ""},
		{http.MethodPost, messages, "words"},
		{http.MethodPost, messages, "{}"},
		{http.MethodPost, messages, `{"raw":"!"}`},
		{http.MethodPost, messages, `{"raw":"","threadId":"x"}`},
		{http.MethodPost, google.GmailURL + "/users/me/drafts", message(nil)},
		{http.MethodGet, google.AccessURL, ""},
		{http.MethodGet, "https://elsewhere.example.com/", ""},
	} {
		r.want(400, ask[0], ask[1], ask[2])
	}
	if got := r.files(); len(got) != 3 {
		t.Errorf("left %v", got)
	}
}

func TestEvents(t *testing.T) {
	// R-V7M9-R9F1
	r := newRig(t)
	r.want(404, http.MethodGet, events+"/"+id, "")
	r.want(410, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	if got := r.listed(); len(got) != 0 {
		t.Errorf("listed %v", got)
	}

	r.want(200, http.MethodPost, inserting, event(id))
	r.write("events/By hand.json", `{"id":"other","summary":"<&>",`+hour+`}`)
	var span map[string]any
	if err := json.Unmarshal([]byte(`{`+hour+`}`), &span); err != nil {
		t.Fatal(err)
	}
	stored := map[string]any{"id": id, "start": span["start"], "end": span["end"]}
	byHand := map[string]any{"id": "By hand", "summary": "<&>", "start": span["start"], "end": span["end"]}
	if got := r.listed(); !reflect.DeepEqual(got, map[string]any{id: stored, "By hand": byHand}) {
		t.Errorf("listed %v", got)
	}
	if got := r.want(200, http.MethodGet, events+"/"+id, ""); !reflect.DeepEqual(got, stored) {
		t.Errorf("got %v", got)
	}
	if got := r.want(200, http.MethodGet, events+"/By%20hand", ""); !reflect.DeepEqual(got, byHand) {
		t.Errorf("got %v", got)
	}

	r.want(409, http.MethodPost, inserting, `{"id":"`+id+`"}`)
	r.want(409, http.MethodPost, inserting, `{"id":"By hand"}`)
	if got := r.want(200, http.MethodGet, events+"/"+id, ""); !reflect.DeepEqual(got, stored) {
		t.Errorf("the second insert left %v", got)
	}
	r.want(204, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	r.want(410, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	r.want(404, http.MethodGet, events+"/"+id, "")
	if _, there := r.files()["events/"+id+".json"]; there {
		t.Error("the file is still there")
	}
}

func TestEventsShowTheirLinks(t *testing.T) {
	// R-92VL-HQEX
	const (
		link       = `"hangoutLink":"https://meet.example.com/abc-defg-hij"`
		conference = `"conferenceData":{"createRequest":{"requestId":"made-up","status":{"statusCode":"success"}},"entryPoints":[{"entryPointType":"video","uri":"https://meet.example.com/abc-defg-hij?a=1&b=<2>"},{"entryPointType":"phone","uri":"tel:+1-218-555-0100"}],"unknown":[1,null]}`
	)
	r := newRig(t)
	for _, told := range []string{link, conference, link + "," + conference} {
		var want map[string]any
		if err := json.Unmarshal([]byte("{"+told+"}"), &want); err != nil {
			t.Fatal(err)
		}
		r.write("events/"+id+".json", "{"+hour+","+told+"}")
		got := r.want(200, http.MethodGet, events+"/"+id, "")
		for _, name := range []string{"hangoutLink", "conferenceData"} {
			if !reflect.DeepEqual(got[name], want[name]) {
				t.Errorf("%s: %v, want %v", name, got[name], want[name])
			}
		}
	}
}

func TestInsertLimits(t *testing.T) {
	// R-V7M9-R9F1
	r := newRig(t)
	for _, bad := range []string{"", "abcd", strings.Repeat("a", 65), "abcdw", "ABCDE", "abc-de", "../mails/x", "../../x", "abcde/", "a\\u0000bcde"} {
		r.want(400, http.MethodPost, inserting, `{"id":"`+bad+`"}`)
	}
	r.want(400, http.MethodPost, inserting, `{"id":12345}`)
	r.want(400, http.MethodPost, inserting, `{`+hour+`}`)

	sized := func(id string, n int) string {
		const frame = `{"id":"","summary":""}`
		return `{"id":"` + id + `","summary":"` + strings.Repeat("<", n-len(frame)-len(id)) + `"}`
	}
	r.want(413, http.MethodPost, inserting, sized("toolong", standin.MaxFile+1))
	if got := r.files(); len(got) != 3 {
		t.Fatalf("left %v", got)
	}
	ids := []string{"abcde", strings.Repeat("v", 64)}
	for i := len(ids); i < standin.MaxEvents; i++ {
		ids = append(ids, fmt.Sprintf("event%02d", i))
	}
	for _, id := range ids {
		r.want(200, http.MethodPost, inserting, sized(id, standin.MaxFile))
	}
	// The fullest calendar still fits one page.
	client := standin.Client(r.dir)
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, list(), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+r.token)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	size, err := io.Copy(io.Discard, response.Body)
	if err = errors.Join(err, response.Body.Close()); err != nil || response.StatusCode != 200 || size > google.MaxPage {
		t.Errorf("a full list: %d of %d bytes, %v", response.StatusCode, size, err)
	}
	if got := r.listed(); len(got) != standin.MaxEvents {
		t.Errorf("listed %d", len(got))
	}
	if got := r.want(403, http.MethodPost, inserting, event(id)); reason(got) != "quotaExceeded" {
		t.Errorf("refused with %v", got)
	}
	r.want(409, http.MethodPost, inserting, event(ids[0]))
	r.write("events/onemore.json", `{}`)
	r.want(500, http.MethodGet, list(), "")
	r.want(204, http.MethodDelete, events+"/onemore?sendUpdates=all", "")
	r.want(204, http.MethodDelete, events+"/"+ids[0]+"?sendUpdates=all", "")
	r.want(200, http.MethodPost, inserting, event(id))
}

func TestFilesThatAreNoEvents(t *testing.T) {
	// R-V7M9-R9F1
	r := newRig(t)
	for name, body := range map[string]string{
		"empty.json": "", "words.json": "words", "null.json": "null", "array.json": "[]", "two.json": "{}{}",
		"long.json": `{}` + strings.Repeat(" ", standin.MaxFile-1), "notes.txt": `{}`, ".json": `{}`,
	} {
		r.write("events/"+name, body)
		r.want(500, http.MethodGet, list(), "")
		if id := strings.TrimSuffix(name, ".json"); id != "" {
			r.want(404, http.MethodGet, events+"/"+id, "")
		}
		// It is in the way of its id, also of one that is otherwise refused.
		if id, named := strings.CutSuffix(name, ".json"); named && id != "" {
			r.want(500, http.MethodPost, inserting, event(id))
			r.want(500, http.MethodPost, inserting, `{"id":"`+id+`","summary":"`+strings.Repeat("a", standin.MaxFile)+`"}`)
			if r.files()["events/"+name] != body {
				t.Errorf("%s was changed", name)
			}
		}
		r.remove("events/" + name)
		r.listed()
	}
	r.write("events/most.json", `{}`+strings.Repeat(" ", standin.MaxFile-2))
	if got := r.listed(); got["most"] == nil {
		t.Errorf("listed %v", got)
	}
}

func TestIdsStayInTheFolder(t *testing.T) {
	// R-V6KD-FP9R R-V7M9-R9F1
	r := newRig(t)
	outside := filepath.Join(filepath.Dir(r.dir), "outside.json")
	if err := os.WriteFile(outside, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.write("inside.json", `{}`)
	for _, id := range []string{"..%2Finside", "..%2F..%2Foutside", "x%2F..%2F..%2Finside", url.PathEscape(strings.TrimSuffix(outside, ".json")), "a%00", strings.Repeat("a", 300)} {
		r.want(404, http.MethodGet, events+"/"+id, "")
		r.want(410, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error(err)
	}
	if r.files()["inside.json"] != `{}` {
		t.Error("a file beside the events was removed")
	}
	// A link out of the folder is not followed.
	if err := os.Symlink(outside, r.path("events/linked.json")); err != nil {
		t.Fatal(err)
	}
	r.want(404, http.MethodGet, events+"/linked", "")
	r.want(500, http.MethodGet, list(), "")
}

func TestOnlyRegularFilesAreEvents(t *testing.T) {
	// R-V7M9-R9F1
	for name, put := range map[string]func(path string) error{
		"dangling link": func(path string) error { return os.Symlink("nowhere.json", path) },
		"folder":        func(path string) error { return os.Mkdir(path, 0o700) },
		"pipe":          func(path string) error { return syscall.Mkfifo(path, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			path := r.path("events/" + id + ".json")
			if err := put(path); err != nil {
				t.Fatal(err)
			}
			within(t, func() {
				r.want(500, http.MethodGet, list(), "")
				r.want(404, http.MethodGet, events+"/"+id, "")
				r.want(500, http.MethodPost, inserting, event(id))
				r.want(410, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
			})
			if _, err := os.Lstat(path); err != nil {
				t.Error(err)
			}
		})
	}
}

// within fails the test when what is run does not end.
func within(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a request never ended")
	}
}

func TestPipesHoldUpNothing(t *testing.T) {
	// R-VA22-ISWF
	for name, ask := range map[string][3]string{
		"refuse": {http.MethodPost, google.AccessURL, grantType},
		"events": {http.MethodGet, list(), ""},
		"mails":  {http.MethodPost, messages, message([]byte("made-up"))},
	} {
		r := newRig(t)
		r.remove(name)
		if err := syscall.Mkfifo(r.path(name), 0o600); err != nil {
			t.Fatal(err)
		}
		within(t, func() { r.want(500, ask[0], ask[1], ask[2]) })
	}
}

func TestFullListIsHeldOnce(t *testing.T) {
	// R-VA22-ISWF
	r := newRig(t)
	const frame = `{"summary":""}`
	full := `{"summary":"` + strings.Repeat("a", standin.MaxFile-len(frame)) + `"}`
	for n := range standin.MaxEvents {
		r.write(fmt.Sprintf("events/event%02d.json", n), full)
	}
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, list(), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+r.token)
	held := func() uint64 {
		var stats runtime.MemStats
		// Twice, because a pool lets go of what it keeps at the second.
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before, most := held(), uint64(0)
	var response *http.Response
	done := make(chan struct{})
	go func() {
		defer close(done)
		response, err = r.client.Do(request)
	}()
	for listing := true; listing; {
		select {
		case <-done:
			listing = false
		default:
			most = max(most, held())
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	after := held()
	size, err := io.Copy(io.Discard, response.Body)
	if err = errors.Join(err, response.Body.Close()); err != nil {
		t.Fatal(err)
	}
	const events = standin.MaxEvents * standin.MaxFile
	// An eighth more leaves room for the ids and what the runtime does.
	if size < events || after > before+events+events/8 {
		t.Errorf("held %d bytes, and %d with a list of %d", before, after, size)
	}
	if most > before+4*events {
		t.Errorf("held %d bytes, and %d while listing", before, most)
	}
}

func TestInsertsAtOnce(t *testing.T) {
	// R-V7M9-R9F1
	r := newRig(t)
	// Two clients, as two processes over one folder would be.
	other := &rig{t: t, dir: r.dir, client: standin.Client(r.dir), token: r.token}
	const rounds = 30
	for range rounds {
		var group sync.WaitGroup
		statuses := make([]int, 8)
		begin := make(chan struct{})
		for i := range statuses {
			group.Go(func() {
				<-begin
				statuses[i], _ = []*rig{r, other}[i%2].ask(http.MethodPost, inserting, event(id))
			})
		}
		close(begin)
		group.Wait()
		made := 0
		for _, status := range statuses {
			switch status {
			case 200:
				made++
			case 409:
			default:
				t.Errorf("answered %d", status)
			}
		}
		if made != 1 {
			t.Fatalf("%d inserts made the event", made)
		}
		r.want(204, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	}
}

func TestReadsDuringWrites(t *testing.T) {
	// R-V7M9-R9F1
	r := newRig(t)
	other := &rig{t: t, dir: r.dir, client: standin.Client(r.dir), token: r.token}
	body := `{"id":"` + id + `","summary":"` + strings.Repeat("a", 32<<10) + `",` + hour + `}`
	var whole map[string]any
	if err := json.Unmarshal([]byte(body), &whole); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var group sync.WaitGroup
	for _, reader := range []*rig{r, other} {
		group.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				status, page := reader.ask(http.MethodGet, list(), "")
				items, _ := page["items"].([]any)
				if status != 200 || len(items) > 1 || len(items) == 1 && !reflect.DeepEqual(items[0], any(whole)) {
					t.Errorf("listed %d events with status %d", len(items), status)
				}
				status, one := reader.ask(http.MethodGet, events+"/"+id, "")
				if status != 404 && (status != 200 || !reflect.DeepEqual(one, whole)) {
					t.Errorf("got an event with status %d", status)
				}
			}
		})
	}
	for range 100 {
		r.want(200, http.MethodPost, inserting, body)
		r.want(204, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	}
	close(stop)
	group.Wait()
}

func TestMessages(t *testing.T) {
	// R-BHGX-JUV0
	r := newRig(t)
	raw := []byte("Subject: made-up\r\n\r\n>>>???\xfb\xff https://scheduler.example.test/confirm?k=x\r\n")
	r.want(200, http.MethodPost, messages, message(raw))
	if got := r.files()["mails/000001.eml"]; got != string(raw) {
		t.Errorf("wrote %q", got)
	}
	most := strings.Repeat("a", standin.MaxFile)
	before := r.files()
	r.want(413, http.MethodPost, messages, message([]byte(most+"a")))
	if got := r.files(); !reflect.DeepEqual(got, before) {
		t.Errorf("a message too long left %d files", len(got))
	}
	r.want(200, http.MethodPost, messages, message([]byte(most)))

	// The next follows the highest there, whatever is missing.
	r.write("mails/000041.eml", "by hand")
	r.write("mails/notes.txt", "by hand")
	r.want(200, http.MethodPost, messages, message([]byte("after")))
	if got := r.files()["mails/000042.eml"]; got != "after" {
		t.Errorf("wrote %q", got)
	}
}

func TestOldMessagesGo(t *testing.T) {
	// R-BHGX-JUV0
	r := newRig(t)
	for n := range standin.MaxMails + 3 {
		r.want(200, http.MethodPost, messages, message(fmt.Append(nil, n+1)))
	}
	require := func(lowest, highest int) {
		t.Helper()
		got := r.files()
		count := 0
		for name := range got {
			if strings.HasPrefix(name, "mails/") {
				count++
			}
		}
		if count != standin.MaxMails {
			t.Errorf("%d messages left", count)
		}
		for n := lowest; n <= highest; n++ {
			if got[fmt.Sprintf("mails/%06d.eml", n)] == "" {
				t.Errorf("message %d is gone", n)
			}
		}
	}
	require(4, standin.MaxMails+3)
	for n := 100; n < 100+standin.MaxMails+10; n++ {
		r.write(fmt.Sprintf("mails/%06d.eml", n), "by hand")
	}
	r.want(200, http.MethodPost, messages, message([]byte("newest")))
	require(111, 160)
}

func TestRefuse(t *testing.T) {
	// R-E40K-WE6O
	r := newRig(t)
	r.want(200, http.MethodPost, inserting, event("standing1"))
	r.want(200, http.MethodPost, messages, message([]byte("made-up")))
	asks := []struct {
		kind, method, target, body string
		ok                         int
	}{
		{"token", http.MethodPost, google.AccessURL, grantType, 200},
		{"calendar", http.MethodGet, list(), "", 200},
		{"calendar", http.MethodGet, events + "/standing1", "", 200},
		{"calendar", http.MethodPost, inserting, event(id), 200},
		{"calendar", http.MethodDelete, events + "/standing1?sendUpdates=all", "", 204},
		{"gmail", http.MethodPost, messages, message([]byte("second")), 200},
	}
	for refuse, by := range map[string]map[string]string{
		"outage":                    {"token": "outage", "calendar": "outage", "gmail": "outage"},
		"token\n":                   {"token": "token", "calendar": "token", "gmail": "token"},
		"calendar":                  {"calendar": "calendar"},
		"gmail":                     {"gmail": "gmail"},
		"\tcalendar\n\n gmail  ":    {"calendar": "calendar", "gmail": "gmail"},
		"gmail calendar token":      {"token": "token", "calendar": "token", "gmail": "token"},
		"calendar other token":      {"token": "token", "calendar": "token", "gmail": "token"},
		"gmail token outage":        {"token": "outage", "calendar": "outage", "gmail": "outage"},
		"Token calendars outage. x": {},
		"":                          {},
		"gmail" + strings.Repeat(" ", standin.MaxFile-5) + "outage": {"gmail": "gmail"},
	} {
		r.write("refuse", refuse)
		before := r.files()
		for _, ask := range asks {
			word := by[ask.kind]
			if word == "" {
				continue
			}
			status, body := r.ask(ask.method, ask.target, ask.body)
			fault, _ := body["error"].(map[string]any)
			said, _ := fault["message"].(string)
			description, _ := body["error_description"].(string)
			var good bool
			switch {
			case word == "outage":
				good = status == 503
			case word == "token" && ask.kind == "token":
				good = status == 401 && body["error"] == "unauthorized_client" && description != ""
			case word == "token":
				good = status == 401 && reason(body) == "authError"
			default:
				good = status == 403 && reason(body) == "accessNotConfigured" && said != ""
			}
			if !good {
				t.Errorf("%.40q: %s %s answered %d %v", refuse, ask.method, ask.target, status, body)
			}
		}
		if got := r.files(); !reflect.DeepEqual(got, before) {
			t.Errorf("%.40q: a refused request changed something", refuse)
		}
		// What it does not name is answered as ever.
		for _, ask := range asks[:3] {
			if by[ask.kind] == "" {
				r.want(ask.ok, ask.method, ask.target, ask.body)
			}
		}
	}
	r.write("refuse", "calendar")
	r.want(200, http.MethodPost, messages, message([]byte("third")))
	r.write("refuse", "gmail")
	r.want(200, http.MethodPost, inserting, event(id))
}

func TestRefuseAnAddress(t *testing.T) {
	// R-E40K-WE6O
	to := func(field string) string {
		return message([]byte("From: a@example.com\r\n" + field + "Subject: made-up\r\n\r\nTo: body@example.com\r\n"))
	}
	r := newRig(t)
	for _, x := range []struct {
		refuse, field string
		refused       bool
	}{
		{"dana@example.com", "To: dana@example.com\r\n", true},
		{"dana@example.com", "To: \"Made Up, Dana\" <dana@example.com>\r\n", true},
		{"Dana@Example.com", "To: <dANA@example.COM>\r\n", true},
		{"dana@example.com", "To: =?utf-8?b?Wm/Dqw==?=\r\n <dana@example.com>\r\n", true},
		{"dana@example.com", "To: b@example.com, dana@example.com\r\n", true},
		{"other\n b@example.com\tdana@example.com ", "To: dana@example.com\r\n", true},
		{"calendar dana@example.com", "To: dana@example.com\r\n", true},
		{"dana@example.com", "To: b@example.com\r\n", false},
		{"dana@example.com", "To: xdana@example.com\r\n", false},
		{"dana@example.com", "To: \"dana@example.com\" <b@example.com>\r\n", false},
		{"dana@example.com", "To: b@example.com\r\nReply-To: dana@example.com\r\n", false},
		{"a@example.com body@example.com", "To: b@example.com\r\n", false},
		{"dana example.com @example.com dana@", "To: dana@example.com\r\n", false},
		{strings.Repeat(" ", standin.MaxFile) + "dana@example.com", "To: dana@example.com\r\n", false},
	} {
		r.write("refuse", x.refuse)
		before := r.files()
		status, body := r.ask(http.MethodPost, messages, to(x.field))
		if !x.refused {
			if status != 200 {
				t.Errorf("%.40q refused %q: %d %v", x.refuse, x.field, status, body)
			}
			continue
		}
		fault, _ := body["error"].(map[string]any)
		if said, _ := fault["message"].(string); status != 400 || reason(body) != "invalidArgument" || said == "" {
			t.Errorf("%.40q: %q answered %d %v", x.refuse, x.field, status, body)
		}
		if got := r.files(); !reflect.DeepEqual(got, before) {
			t.Errorf("%.40q: a refused message changed something", x.refuse)
		}
	}

	// The words come first, and an address refuses nothing but messages.
	for word, want := range map[string]int{"outage": 503, "token": 401, "gmail": 403} {
		r.write("refuse", "dana@example.com "+word)
		r.want(want, http.MethodPost, messages, to("To: dana@example.com\r\n"))
	}
	r.write("refuse", "dana@example.com")
	r.want(200, http.MethodPost, google.AccessURL, grantType)
	r.want(200, http.MethodPost, inserting, `{"id":"`+id+`","summary":"dana@example.com",`+hour+`}`)
	r.want(200, http.MethodGet, list(), "")
	r.want(200, http.MethodGet, events+"/"+id, "")
	r.want(204, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
}

// counted counts the bytes read of an endless body.
type counted struct{ n int }

func (c *counted) Read(p []byte) (int, error) {
	c.n += len(p)
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestBodyLimit(t *testing.T) {
	// R-VA22-ISWF
	r := newRig(t)
	for _, target := range []string{google.AccessURL, inserting, messages} {
		body := &counted{}
		// One byte at a time, so that nothing is read ahead of the count.
		request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, iotest.OneByteReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+r.token)
		if status, _ := r.do(request); status != 413 {
			t.Errorf("%s answered %d to an endless body", target, status)
		}
		// One more byte tells a longer body from one of the most.
		if body.n > 2*standin.MaxFile+1 {
			t.Errorf("%s: %d bytes read", target, body.n)
		}
	}
	r.want(200, http.MethodPost, google.AccessURL, strings.Repeat("a", 2*standin.MaxFile))
	r.want(413, http.MethodPost, google.AccessURL, strings.Repeat("a", 2*standin.MaxFile+1))
	if got := r.files(); len(got) != 3 {
		t.Errorf("left %d files", len(got))
	}
}

func TestUnusableFolder(t *testing.T) {
	// R-VA22-ISWF
	inTheWay := func(name string) *rig {
		r := newRig(t)
		r.remove(name)
		r.write(name, "")
		return r
	}
	r := inTheWay("events")
	r.want(500, http.MethodGet, list(), "")
	r.want(500, http.MethodGet, events+"/"+id, "")
	r.want(500, http.MethodPost, inserting, event(id))
	r.want(500, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	r = inTheWay("mails")
	r.want(500, http.MethodPost, messages, message([]byte("made-up")))

	r = newRig(t)
	if err := os.Mkdir(r.path("refuse"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.want(500, http.MethodPost, google.AccessURL, grantType)

	r = newRig(t)
	r.remove(".")
	if err := os.WriteFile(r.dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.want(500, http.MethodPost, google.AccessURL, grantType)
}
