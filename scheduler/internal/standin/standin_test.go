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
	"slices"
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
	inserting = events + "?conferenceDataVersion=1&sendUpdates=none"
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

// asking is the member that asks for a conference with the request id.
func asking(request string) string {
	return `"conferenceData":{"createRequest":{"requestId":"` + request + `","conferenceSolutionKey":{"type":"hangoutsMeet"}}}`
}

// event is one to insert, asking for a conference with its id as the request's.
func event(id string) string { return `{"id":"` + id + `",` + hour + `,` + asking(id) + `}` }

func patching(id string) string {
	return events + "/" + id + "?conferenceDataVersion=1&sendUpdates=none"
}

func patch(description, request string) string {
	return `{"description":"` + description + `","location":null,` + asking(request) + `}`
}

// conference returns the members an event shows of the conference made for the
// request id, with that status code.
func conference(request, code string) string {
	made := `"conferenceData":{"createRequest":{"requestId":"` + request + `","conferenceSolutionKey":{"type":"hangoutsMeet"},"status":{"statusCode":"` + code + `"}}`
	if code != "success" {
		return made + `}`
	}
	link := "https://meet.example.com/" + request
	return made + `,"entryPoints":[{"entryPointType":"video","uri":"` + link + `"}]},"hangoutLink":"` + link + `"`
}

// object reads the JSON object text is.
func object(t *testing.T, text string) map[string]any {
	t.Helper()
	var all map[string]any
	if err := json.Unmarshal([]byte(text), &all); err != nil {
		t.Fatal(err)
	}
	return all
}

// with returns the object text with that id.
func with(t *testing.T, id, text string) map[string]any {
	t.Helper()
	all := object(t, text)
	all["id"] = id
	return all
}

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

// now is the time of every test here, which stands still.
func now() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

// google returns the scheduler's own client over the stand-in. It waits for
// nothing.
func (r *rig) google() *google.Client {
	r.t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		r.t.Fatal(err)
	}
	return google.New(google.Config{
		HTTP: r.client, Key: google.Key{Email: "scheduler@example.com", ID: "made-up", Private: private}, Account: "owner@example.com",
		Telemetry: telemetry.New(telemetry.Config{Service: "scheduler", Sink: new(telemetry.Capture), Now: now}), Now: now,
		After: func(time.Duration) <-chan time.Time {
			over := make(chan time.Time, 1)
			over <- now()
			return over
		},
	})
}

func TestInsertByTheScheduler(t *testing.T) {
	// R-411A-AN7C
	const standing = "https://meet.example.com/abc-defg-hij"
	r := newRig(t)
	client := r.google()
	call := func(id string) google.Event {
		return google.Event{ID: id, Summary: "made-up", Description: "sent", Start: now().Add(time.Hour), End: now().Add(2 * time.Hour)}
	}
	// linked inserts the call and wants the link its event then has.
	linked := func(id string) string {
		t.Helper()
		link, err := client.Insert(t.Context(), call(id))
		if shown := r.listed()[id].(map[string]any)["hangoutLink"]; err != nil || link == "" || shown != link {
			t.Errorf("%s: %q, %v, its event showing %v", id, link, err, shown)
		}
		return link
	}
	if one, two := linked("first"), linked("second"); one == two {
		t.Errorf("both have the link %q", one)
	}

	for _, meet := range []string{"pending", "failed", "none"} {
		r = newRig(t)
		client = r.google()
		r.write("meet", meet)
		for range 2 {
			if link, err := client.Insert(t.Context(), call(id)); link != "" || !errors.Is(err, google.ErrNoLink) {
				t.Errorf("%s: %q, %v", meet, link, err)
			}
		}
		r.remove("meet")
		linked(id)
		if got := r.listed(); len(got) != 1 {
			t.Errorf("%s: the calendar holds %v", meet, got)
		}
	}

	r = newRig(t)
	client = r.google()
	name := "events/" + id + ".json"
	r.write(name, `{ `+hour+`, "hangoutLink": "`+standing+`" }`)
	before := r.files()
	if link, err := client.Insert(t.Context(), call(id)); link != standing || err != nil {
		t.Errorf("one with a link gives %q, %v", link, err)
	}
	if got := r.files(); !reflect.DeepEqual(got, before) {
		t.Errorf("one with a link became %v", got)
	}

	r.write(name, `{`+hour+`,"description":"`+standing+`","location":"`+standing+`"}`)
	if link := linked(id); link == standing {
		t.Error("the link of its words is taken for its own")
	}
	if got, _ := r.listed()[id].(map[string]any); got["location"] != nil || got["description"] != "sent" {
		t.Errorf("left %v", got)
	}

	for _, link := range []string{"", `,"hangoutLink":"` + standing + `"`, "," + conference("made-up", "success"), "," + conference("made-up", "pending")} {
		r.write(name, `{`+hour+`,"status":"cancelled"`+link+`}`)
		before = r.files()
		if got, err := client.Insert(t.Context(), call(id)); got != "" || !errors.Is(err, google.ErrGone) {
			t.Errorf("a cancelled one gives %q, %v", got, err)
		}
		if got := r.files(); !reflect.DeepEqual(got, before) {
			t.Errorf("a cancelled one became %v", got)
		}
	}
}

// R-NP2O-XPL4: what the scheduler's own client makes of a refusal is what the
// stand-in said, with nothing hidden.
func TestRefusalsReadWhole(t *testing.T) {
	r := newRig(t)
	client := r.google()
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
		{http.MethodDelete, events + "/" + id + "?sendUpdates=externalOnly", ""},
		{http.MethodPost, events, event(id)},
		{http.MethodPost, events + "?sendUpdates=none", event(id)},
		{http.MethodPost, events + "?conferenceDataVersion=0&sendUpdates=none", event(id)},
		{http.MethodPost, events + "?conferenceDataVersion=1&sendUpdates=all", event(id)},
		{http.MethodPost, inserting, `{"id":"` + id + `",` + hour + `}`},
		{http.MethodPost, inserting, `{"id":"` + id + `","conferenceData":null}`},
		{http.MethodPost, inserting, `{"id":"` + id + `","conferenceData":{"createRequest":{"requestId":"made-up"}}}`},
		{http.MethodPost, inserting, `{"id":"` + id + `","conferenceData":{"createRequest":{"requestId":"made-up","conferenceSolutionKey":{"type":"eventHangout"}}}}`},
		{http.MethodPatch, events + "/" + id, patch("made-up", "made-up")},
		{http.MethodPatch, events + "/" + id + "?sendUpdates=none", patch("made-up", "made-up")},
		{http.MethodPatch, patching(id), ""},
		{http.MethodPatch, patching(id), `{"description":"made-up","location":null}`},
		{http.MethodPatch, patching(id), `{"description":"made-up",` + asking("made-up") + `}`},
		{http.MethodPatch, patching(id), `{"location":null,` + asking("made-up") + `}`},
		{http.MethodPatch, patching(id), `{"description":null,"location":null,` + asking("made-up") + `}`},
		{http.MethodPatch, patching(id), `{"description":"made-up","location":"there",` + asking("made-up") + `}`},
		{http.MethodPatch, patching(id), `{"summary":"made-up","description":"made-up","location":null,` + asking("made-up") + `}`},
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
	// R-5PLC-LPYK
	r := newRig(t)
	r.want(404, http.MethodGet, events+"/"+id, "")
	r.want(410, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	if got := r.listed(); len(got) != 0 {
		t.Errorf("listed %v", got)
	}

	stored := with(t, id, `{"summary":"<&>",`+hour+`,`+conference("made-up", "success")+`}`)
	sent := `{"id":"` + id + `","summary":"<&>",` + hour + `,` + asking("made-up") + `}`
	if got := r.want(200, http.MethodPost, inserting, sent); !reflect.DeepEqual(got, stored) {
		t.Errorf("inserted %v, want %v", got, stored)
	}
	r.write("events/By hand.json", `{"id":"other","summary":"<&>",`+hour+`}`)
	byHand := with(t, "By hand", `{"summary":"<&>",`+hour+`}`)
	if got := r.listed(); !reflect.DeepEqual(got, map[string]any{id: stored, "By hand": byHand}) {
		t.Errorf("listed %v", got)
	}
	if got := r.want(200, http.MethodGet, events+"/"+id, ""); !reflect.DeepEqual(got, stored) {
		t.Errorf("got %v", got)
	}
	if got := r.want(200, http.MethodGet, events+"/By%20hand", ""); !reflect.DeepEqual(got, byHand) {
		t.Errorf("got %v", got)
	}

	r.want(409, http.MethodPost, inserting, `{"id":"`+id+`",`+asking("another")+`}`)
	r.want(409, http.MethodPost, inserting, `{"id":"By hand",`+asking("another")+`}`)
	if got := r.want(200, http.MethodGet, events+"/"+id, ""); !reflect.DeepEqual(got, stored) {
		t.Errorf("the second insert left %v", got)
	}
	for _, tell := range []string{"all", "none"} {
		r.want(204, http.MethodDelete, events+"/"+id+"?sendUpdates="+tell, "")
		r.want(410, http.MethodDelete, events+"/"+id+"?sendUpdates="+tell, "")
		r.want(404, http.MethodGet, events+"/"+id, "")
		if _, there := r.files()["events/"+id+".json"]; there {
			t.Error("the file is still there")
		}
		r.want(200, http.MethodPost, inserting, event(id))
	}
}

func TestMeet(t *testing.T) {
	// R-MFTB-LYZ9
	const old = `"conferenceData":{"conferenceId":"old","createRequest":{"requestId":"old","status":{"statusCode":"success"}},"entryPoints":[{"entryPointType":"phone","uri":"tel:+1-218-555-0100"}]},"hangoutLink":"https://meet.example.com/old"`
	for meet, want := range map[string]string{
		"":                 conference("made-up", "success"),
		"other":            conference("made-up", "success"),
		"Pending":          conference("made-up", "success"),
		"pending failed":   conference("made-up", "success"),
		"nonesuch":         conference("made-up", "success"),
		"pend ing":         conference("made-up", "success"),
		"pending":          conference("made-up", "pending"),
		" \n\tpending\r\n": conference("made-up", "pending"),
		"failed\n":         conference("made-up", "failure"),
		"none":             "",
		"none" + strings.Repeat(" ", 2*standin.MaxFile):       "",
		"none" + strings.Repeat(" ", 2*standin.MaxFile) + "x": conference("made-up", "success"),
	} {
		r := newRig(t)
		r.write("meet", meet)
		inserted, patched := `{`+hour, `{"description":"new",`+hour
		if want != "" {
			inserted, patched = inserted+","+want, patched+","+want
		} else {
			patched += "," + old
		}
		if got, want := r.want(200, http.MethodPost, inserting, `{"id":"`+id+`",`+hour+`,`+asking("made-up")+`}`), with(t, id, inserted+"}"); !reflect.DeepEqual(got, want) {
			t.Errorf("%.20q: inserted %v, want %v", meet, got, want)
		}
		r.write("events/byhand.json", `{`+hour+`,`+old+`}`)
		if got, want := r.want(200, http.MethodPatch, patching("byhand"), patch("new", "made-up")), with(t, "byhand", patched+"}"); !reflect.DeepEqual(got, want) {
			t.Errorf("%.20q: patched to %v, want %v", meet, got, want)
		}
	}

	// With no file at all there is a link too.
	r := newRig(t)
	if got, want := r.want(200, http.MethodPost, inserting, event(id)), with(t, id, `{`+hour+`,`+conference(id, "success")+`}`); !reflect.DeepEqual(got, want) {
		t.Errorf("inserted %v, want %v", got, want)
	}
}

func TestPatch(t *testing.T) {
	// R-KV8F-J1HV
	r := newRig(t)
	r.want(404, http.MethodPatch, patching(id), patch("new", "made-up"))
	r.write("events/words.json", "words")
	r.want(404, http.MethodPatch, patching("words"), patch("new", "made-up"))
	r.remove("events/words.json")

	const rest = `"summary":"<&>","status":"confirmed","unknown":[1,null,{"a":"b"}],` + hour
	patched := func(description, request, want string) {
		t.Helper()
		expected := with(t, id, want)
		if got := r.want(200, http.MethodPatch, patching(id), patch(description, request)); !reflect.DeepEqual(got, expected) {
			t.Errorf("patched to %v, want %v", got, expected)
		}
		if got := r.listed()[id]; !reflect.DeepEqual(got, any(expected)) {
			t.Errorf("stored %v, want %v", got, expected)
		}
	}
	r.write("events/"+id+".json", `{"description":"old","location":"there",`+rest+`}`)
	patched("first", "one", `{"description":"first",`+rest+`,`+conference("one", "success")+`}`)
	// The same request again keeps the link, whatever would be made now.
	r.write("meet", "failed")
	patched("second", "one", `{"description":"second",`+rest+`,`+conference("one", "success")+`}`)
	r.remove("meet")
	patched("third", "two", `{"description":"third",`+rest+`,`+conference("two", "success")+`}`)
	info, err := os.Stat(r.path("events/" + id + ".json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("stored as %v, %v", info, err)
	}

	// One that would be too long changes nothing.
	r.want(200, http.MethodPatch, patching(id), patch("", "two"))
	room := standin.MaxFile - len(r.files()["events/"+id+".json"])
	before := r.files()
	r.want(413, http.MethodPatch, patching(id), patch(strings.Repeat("a", room+1), "two"))
	if got := r.files(); !reflect.DeepEqual(got, before) {
		t.Error("a patch too long changed something")
	}
	r.want(200, http.MethodPatch, patching(id), patch(strings.Repeat("a", room), "two"))

	// It changes nothing but the conference it settled first.
	r.write("events/"+id+".json", `{"description":"old","location":"there",`+hour+`,`+conference("one", "pending")+`}`)
	r.want(413, http.MethodPatch, patching(id), patch(strings.Repeat("a", standin.MaxFile), "two"))
	want := with(t, id, `{"description":"old","location":"there",`+hour+`,`+conference("one", "success")+`}`)
	if got := r.listed()[id]; !reflect.DeepEqual(got, any(want)) {
		t.Errorf("a patch too long left %v, want %v", got, want)
	}
}

func TestPendingIsSettled(t *testing.T) {
	// R-5ODG-7Y7V
	r := newRig(t)
	pending := `{` + hour + `,` + conference("one", "pending") + `}`
	shows := func(ask func() map[string]any, want string) {
		t.Helper()
		expected := with(t, id, want)
		if got := ask(); !reflect.DeepEqual(got, expected) {
			t.Errorf("answered %v, want %v", got, expected)
		}
		if got := r.listed()[id]; !reflect.DeepEqual(got, any(expected)) {
			t.Errorf("stored %v, want %v", got, expected)
		}
	}
	get := func() map[string]any { return r.want(200, http.MethodGet, events+"/"+id, "") }
	again := func() map[string]any { return r.want(200, http.MethodPatch, patching(id), patch("new", "one")) }
	for _, x := range []struct{ meet, code string }{
		{"pending", "pending"}, {"none", "pending"}, {"failed", "failure"}, {"", "success"},
	} {
		r.write("meet", x.meet)
		r.write("events/"+id+".json", pending)
		shows(get, `{`+hour+`,`+conference("one", x.code)+`}`)
		r.write("events/"+id+".json", pending)
		shows(again, `{"description":"new",`+hour+`,`+conference("one", x.code)+`}`)
	}

	// From the insert to the link, and no longer pending for good.
	r.remove("events/" + id + ".json")
	r.write("meet", "pending")
	r.want(200, http.MethodPost, inserting, event(id))
	shows(get, `{`+hour+`,`+conference(id, "pending")+`}`)
	r.remove("meet")
	if got, want := r.listed()[id], with(t, id, `{`+hour+`,`+conference(id, "pending")+`}`); !reflect.DeepEqual(got, any(want)) {
		t.Errorf("the list settled %v", got)
	}
	shows(get, `{`+hour+`,`+conference(id, "success")+`}`)
	r.write("meet", "failed")
	shows(get, `{`+hour+`,`+conference(id, "success")+`}`)
	r.remove("meet")

	// One that is too long once settled stays as it is.
	r.write("events/"+id+".json", pending)
	r.want(200, http.MethodGet, events+"/"+id, "")
	long := `{"summary":"` + strings.Repeat("a", standin.MaxFile-len(pending)-len(`"summary":"",`)) + `",` + pending[1:]
	r.write("events/"+id+".json", long)
	r.want(413, http.MethodGet, events+"/"+id, "")
	r.want(413, http.MethodPatch, patching(id), patch("", "two"))
	if got := r.files()["events/"+id+".json"]; got != long {
		t.Error("an event too long to settle was changed")
	}
}

func TestOtherGetsChangeNothing(t *testing.T) {
	// R-5ODG-7Y7V
	const (
		link    = `"hangoutLink":"https://meet.example.com/abc-defg-hij"`
		request = `"createRequest":{"requestId":"one","status":{"statusCode":"pending"}}`
		video   = `{"entryPointType":"video","uri":"https://meet.example.com/abc-defg-hij?a=1&b=<2>"}`
	)
	r := newRig(t)
	for name, more := range map[string]string{
		"no conference":  `"summary":"made-up"`,
		"null":           `"hangoutLink":null,"conferenceData":null`,
		"linked":         link + `,"conferenceData":{` + request + `}`,
		"linked by data": `"conferenceData":{` + request + `,"entryPoints":[{"entryPointType":"phone","uri":"tel:+1-218-555-0100"},` + video + `],"unknown":[1,null]}`,
		"cancelled":      `"status":"cancelled","conferenceData":{` + request + `}`,
		"failed":         conference("one", "failure"),
		"made":           conference("one", "success"),
		"no request id":  `"conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}`,
		"an empty id":    `"conferenceData":{"createRequest":{"requestId":"","status":{"statusCode":"pending"}}}`,
		"no code":        `"conferenceData":{"createRequest":{"requestId":"one"}}`,
	} {
		body := `{ ` + hour + `, ` + more + ` }`
		r.write("events/"+id+".json", body)
		before := r.files()
		if got, want := r.want(200, http.MethodGet, events+"/"+id, ""), with(t, id, body); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
		r.listed()
		if got := r.files(); !reflect.DeepEqual(got, before) {
			t.Errorf("%s: a read changed the event", name)
		}
	}
	// A video entry that has no address is no link, whatever follows it.
	r.write("events/"+id+".json", `{`+hour+`,"conferenceData":{`+request+`,"entryPoints":[{"entryPointType":"video","uri":""},`+video+`]}}`)
	if got, want := r.want(200, http.MethodGet, events+"/"+id, ""), with(t, id, `{`+hour+`,`+conference("one", "success")+`}`); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestPatchSettlesNoOther(t *testing.T) {
	// R-5ODG-7Y7V
	const (
		request = `"createRequest":{"requestId":"one","status":{"statusCode":"pending"}}`
		link    = `"https://meet.example.com/abc-defg-hij"`
	)
	r := newRig(t)
	for name, kept := range map[string]string{
		"cancelled":      `"status":"cancelled","conferenceData":{` + request + `}`,
		"linked":         `"hangoutLink":` + link + `,"conferenceData":{` + request + `}`,
		"linked by data": `"conferenceData":{` + request + `,"entryPoints":[{"entryPointType":"video","uri":` + link + `}]}`,
	} {
		r.write("events/"+id+".json", `{"description":"old","location":"there",`+hour+`,`+kept+`}`)
		// The same request again makes no conference either.
		want := with(t, id, `{"description":"new",`+hour+`,`+kept+`}`)
		if got := r.want(200, http.MethodPatch, patching(id), patch("new", "one")); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: patched to %v, want %v", name, got, want)
		}
		if got := r.listed()[id]; !reflect.DeepEqual(got, any(want)) {
			t.Errorf("%s: stored %v, want %v", name, got, want)
		}
	}
}

func TestInsertLimits(t *testing.T) {
	// R-5PLC-LPYK
	r := newRig(t)
	for _, bad := range []string{"", "abcd", strings.Repeat("a", 65), "abcdw", "ABCDE", "abc-de", "../mails/x", "../../x", "abcde/", "a\\u0000bcde"} {
		r.want(400, http.MethodPost, inserting, `{"id":"`+bad+`",`+asking("made-up")+`}`)
	}
	r.want(400, http.MethodPost, inserting, `{"id":12345,`+asking("made-up")+`}`)
	r.want(400, http.MethodPost, inserting, `{`+hour+`,`+asking("made-up")+`}`)

	filled := func(id string, n int) string {
		return `{"id":"` + id + `","summary":"` + strings.Repeat("<", n) + `",` + asking("made-up") + `}`
	}
	// What an event takes in its file beside its id and its summary.
	r.want(200, http.MethodPost, inserting, filled("probe", 0))
	frame := len(r.files()["events/probe.json"]) - len("probe")
	r.remove("events/probe.json")
	// sized is an event whose file is n bytes long.
	sized := func(id string, n int) string { return filled(id, n-frame-len(id)) }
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
	// What else is wrong is said before that.
	r.want(409, http.MethodPost, inserting, event(ids[0]))
	r.want(400, http.MethodPost, inserting, event("abcdw"))
	r.want(413, http.MethodPost, inserting, sized("toolong", standin.MaxFile+1))
	r.write("events/onemore.json", `{}`)
	r.want(500, http.MethodGet, list(), "")
	r.want(204, http.MethodDelete, events+"/onemore?sendUpdates=all", "")
	r.want(204, http.MethodDelete, events+"/"+ids[0]+"?sendUpdates=all", "")
	r.want(200, http.MethodPost, inserting, event(id))
}

func TestFilesThatAreNoEvents(t *testing.T) {
	// R-5PLC-LPYK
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
			r.want(500, http.MethodPost, inserting, `{"id":"`+id+`","summary":"`+strings.Repeat("a", standin.MaxFile)+`",`+asking("made-up")+`}`)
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
	// R-V6KD-FP9R R-5PLC-LPYK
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
	r.want(404, http.MethodPatch, patching("linked"), patch("made-up", "made-up"))
	r.want(500, http.MethodGet, list(), "")
}

func TestOnlyRegularFilesAreEvents(t *testing.T) {
	// R-5PLC-LPYK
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
		"meet":   {http.MethodPost, inserting, event(id)},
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
	// R-5PLC-LPYK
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
	// R-5PLC-LPYK
	r := newRig(t)
	other := &rig{t: t, dir: r.dir, client: standin.Client(r.dir), token: r.token}
	const id = "changing01"
	rest := `"summary":"` + strings.Repeat("a", 32<<10) + `",` + hour
	// As it is inserted, once its link is made, and once it is patched.
	states := []any{
		any(with(t, id, `{`+rest+`,`+conference("one", "pending")+`}`)),
		any(with(t, id, `{`+rest+`,`+conference("one", "success")+`}`)),
		any(with(t, id, `{"description":"new",`+rest+`,`+conference("two", "success")+`}`)),
	}
	whole := func(got any) bool {
		return slices.ContainsFunc(states, func(state any) bool { return reflect.DeepEqual(got, state) })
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
				if status != 200 || len(items) > 1 || len(items) == 1 && !whole(items[0]) {
					t.Errorf("listed %d events with status %d", len(items), status)
				}
				status, one := reader.ask(http.MethodGet, events+"/"+id, "")
				if status != 404 && (status != 200 || !whole(one)) {
					t.Errorf("got an event with status %d", status)
				}
			}
		})
	}
	for range 50 {
		r.write("meet", "pending")
		r.want(200, http.MethodPost, inserting, `{"id":"`+id+`",`+rest+`,`+asking("one")+`}`)
		r.remove("meet")
		r.want(200, http.MethodGet, events+"/"+id, "")
		r.want(200, http.MethodPatch, patching(id), patch("new", "two"))
		r.want(204, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	}
	close(stop)
	group.Wait()
}

// atOnce makes the requests at the same time, by two clients in turn, and
// returns what each was answered.
func (r *rig) atOnce(asks ...[3]string) (statuses []int, answers []map[string]any) {
	r.t.Helper()
	other := &rig{t: r.t, dir: r.dir, client: standin.Client(r.dir), token: r.token}
	statuses, answers = make([]int, len(asks)), make([]map[string]any, len(asks))
	begin := make(chan struct{})
	var group sync.WaitGroup
	for i, ask := range asks {
		group.Go(func() {
			<-begin
			statuses[i], answers[i] = []*rig{r, other}[i%2].ask(ask[0], ask[1], ask[2])
		})
	}
	close(begin)
	group.Wait()
	return statuses, answers
}

func TestChangesAtOnce(t *testing.T) {
	// R-5PLC-LPYK
	r := newRig(t)
	name := "events/" + id + ".json"
	get, remove := [3]string{http.MethodGet, events + "/" + id, ""}, [3]string{http.MethodDelete, events + "/" + id + "?sendUpdates=all", ""}
	changed := func(n int) [3]string {
		return [3]string{http.MethodPatch, patching(id), patch(fmt.Sprintf("by %d", n), fmt.Sprintf("request-%d", n))}
	}
	pending := `{"location":"there",` + hour + `,` + conference("one", "pending") + `}`
	for range 30 {
		// A conference settled by a read takes nothing from a patch.
		r.write(name, pending)
		statuses, _ := r.atOnce(get, changed(1), get, get)
		if slices.ContainsFunc(statuses, func(status int) bool { return status != 200 }) {
			t.Errorf("answered %v", statuses)
		}
		if got, want := r.listed()[id], with(t, id, `{"description":"by 1",`+hour+`,`+conference("request-1", "success")+`}`); !reflect.DeepEqual(got, any(want)) {
			t.Fatalf("left %v, want %v", got, want)
		}

		// Of several patches one is the last, and what it left is whole.
		_, answers := r.atOnce(changed(1), changed(2), changed(3), changed(4))
		last := r.listed()[id]
		if !slices.ContainsFunc(answers, func(one map[string]any) bool { return reflect.DeepEqual(any(one), last) }) {
			t.Fatalf("left %v, answered %v", last, answers)
		}

		// An event that is deleted does not come back.
		r.write(name, pending)
		statuses, _ = r.atOnce(changed(1), remove, get, changed(2))
		if statuses[1] != 204 {
			t.Errorf("the delete was answered %d", statuses[1])
		}
		for _, i := range []int{0, 2, 3} {
			if statuses[i] != 200 && statuses[i] != 404 {
				t.Errorf("answered %v", statuses)
			}
		}
		if got := r.listed(); len(got) != 0 {
			t.Fatalf("after a delete there is %v", got)
		}
	}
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
		{"calendar", http.MethodPatch, patching("standing1"), patch("made-up", "made-up"), 200},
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
	r.want(200, http.MethodPost, inserting, `{"id":"`+id+`","summary":"dana@example.com",`+hour+`,`+asking("made-up")+`}`)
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
	for _, ask := range [][2]string{
		{http.MethodPost, google.AccessURL}, {http.MethodPost, inserting}, {http.MethodPatch, patching(id)}, {http.MethodPost, messages},
	} {
		method, target := ask[0], ask[1]
		body := &counted{}
		// One byte at a time, so that nothing is read ahead of the count.
		request, err := http.NewRequestWithContext(context.Background(), method, target, iotest.OneByteReader(body))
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
	r.want(500, http.MethodPatch, patching(id), patch("made-up", "made-up"))
	r.want(500, http.MethodDelete, events+"/"+id+"?sendUpdates=all", "")
	r = inTheWay("mails")
	r.want(500, http.MethodPost, messages, message([]byte("made-up")))

	r = newRig(t)
	if err := os.Mkdir(r.path("refuse"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.want(500, http.MethodPost, google.AccessURL, grantType)

	r = newRig(t)
	if err := os.Mkdir(r.path("meet"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.want(500, http.MethodPost, inserting, event(id))
	r.write("events/"+id+".json", `{`+conference("made-up", "pending")+`}`)
	r.want(500, http.MethodGet, events+"/"+id, "")

	r = newRig(t)
	r.remove(".")
	if err := os.WriteFile(r.dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.want(500, http.MethodPost, google.AccessURL, grantType)
}
