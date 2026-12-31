// Package standin is the Google a sandbox has in place of the real one: a few
// answers over a folder of files, sending nothing anywhere.
package standin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

const (
	// MaxEvents is the most events the calendar holds.
	MaxEvents = 50
	// MaxMails is the most messages kept, the newest ones.
	MaxMails = 50
	// MaxFile is the most bytes of one event or one message.
	MaxFile = 64 << 10
)

const (
	maxBody    = 2 * MaxFile
	eventsURL  = google.CalendarURL + "/calendars/primary/events"
	sendURL    = google.GmailURL + "/users/me/messages/send"
	refuseFile = "refuse"
	// bearer is in none of the refusals below: the Google client hides the
	// token wherever a refusal repeats it.
	bearer = "standin_bearer_0001"
)

// Client returns a client whose every request is answered from the folder dir.
func Client(dir string) *http.Client {
	return &http.Client{Transport: &transport{dir: dir}}
}

// transport answers one request at a time, so that none sees another's work
// half done.
type transport struct {
	dir string
	mu  sync.Mutex
	// made tells that the first request has made the folders.
	made bool
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		var err error
		if body, err = io.ReadAll(io.LimitReader(r.Body, maxBody+1)); err != nil {
			return nil, err
		}
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	a := t.answer(r, body)
	return &http.Response{
		Status: strconv.Itoa(a.status) + " " + http.StatusText(a.status), StatusCode: a.status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(a.body)),
		ContentLength: int64(len(a.body)),
		Request:       r,
	}, nil
}

type answer struct {
	status int
	body   []byte
}

// fault is a refusal in the form Calendar and Gmail give one.
func fault(status int, reason string) answer {
	type detail struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	message := "The stand-in for Google answers " + http.StatusText(status) + "."
	return object(status, map[string]any{"error": map[string]any{
		"code": status, "message": message, "errors": []detail{{reason, message}},
	}})
}

func object(status int, v any) answer {
	body, err := json.Marshal(v)
	if err != nil {
		return answer{status: http.StatusInternalServerError}
	}
	return answer{status, body}
}

func failed() answer { return fault(http.StatusInternalServerError, "backendError") }

func (t *transport) answer(r *http.Request, body []byte) answer {
	t.mu.Lock()
	defer t.mu.Unlock()
	target := address(r.URL)
	forToken := r.Method == http.MethodPost && target == google.AccessURL && r.URL.RawQuery == ""

	words, err := t.words()
	if err != nil {
		return failed()
	}
	refusal, refused := refuse(words, target, forToken)
	if !refused && allowed(r) && unwanted(words, r, target, body) {
		refusal, refused = fault(http.StatusBadRequest, "invalidArgument"), true
	}
	if !refused || !t.made {
		if err := t.make(); err != nil {
			return failed()
		}
		t.made = true
	}
	switch {
	case refused:
		return refusal
	case len(body) > maxBody:
		return fault(http.StatusRequestEntityTooLarge, "uploadTooLarge")
	case forToken:
		return object(http.StatusOK, map[string]any{"access_token": bearer, "expires_in": 3600, "token_type": "Bearer"})
	case !allowed(r):
		return fault(http.StatusUnauthorized, "authError")
	}
	root, err := os.OpenRoot(t.dir)
	if err != nil {
		return failed()
	}
	defer func() { _ = root.Close() }()
	f := folder{root}
	release, err := f.lock()
	if err != nil {
		return failed()
	}
	defer release()
	return serve(f, r, target, body)
}

// allowed reports whether r carries the token.
func allowed(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer "+bearer }

// address is what a request is made to, without its query.
func address(u *url.URL) string { return u.Scheme + "://" + u.Host + u.EscapedPath() }

func within(target, base string) bool { return strings.HasPrefix(target, base+"/") }

// make makes the folders that are missing.
func (t *transport) make() error {
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(t.dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, name := range []string{eventsDir, mailsDir} {
		if err := root.MkdirAll(name, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// words reads what to refuse. Like an event, it is opened only when it is a
// regular file.
func (t *transport) words() ([]string, error) {
	info, err := os.Lstat(filepath.Join(t.dir, refuseFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("standin: what to refuse is not in a file")
	}
	file, err := os.OpenInRoot(t.dir, refuseFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxFile))
	return strings.Fields(string(data)), err
}

func refuse(words []string, target string, forToken bool) (answer, bool) {
	switch {
	case slices.Contains(words, "outage"):
		return fault(http.StatusServiceUnavailable, "backendError"), true
	case slices.Contains(words, "token") && forToken:
		return object(http.StatusUnauthorized, map[string]string{
			"error": "unauthorized_client", "error_description": "The stand-in for Google was told to refuse the token.",
		}), true
	case slices.Contains(words, "token"):
		return fault(http.StatusUnauthorized, "authError"), true
	case slices.Contains(words, "calendar") && within(target, google.CalendarURL),
		slices.Contains(words, "gmail") && within(target, google.GmailURL):
		return fault(http.StatusForbidden, "accessNotConfigured"), true
	}
	return answer{}, false
}

// unwanted reports whether r sends a message to an address among words.
func unwanted(words []string, r *http.Request, target string, body []byte) bool {
	addresses := slices.DeleteFunc(slices.Clone(words), func(word string) bool { return !strings.Contains(word, "@") })
	if len(addresses) == 0 || len(body) > maxBody {
		return false
	}
	raw, ok := sending(r, target, body)
	if !ok {
		return false
	}
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	for _, field := range message.Header["To"] {
		to, err := mail.ParseAddressList(field)
		if err != nil {
			continue
		}
		for _, one := range to {
			if slices.ContainsFunc(addresses, func(address string) bool { return strings.EqualFold(address, one.Address) }) {
				return true
			}
		}
	}
	return false
}

// sending returns the message r sends, when it is the request that sends one.
func sending(r *http.Request, target string, body []byte) (message []byte, ok bool) {
	if r.Method != http.MethodPost || target != sendURL || r.URL.RawQuery != "" {
		return nil, false
	}
	sent := members(body)
	if len(sent) != 1 || sent["raw"] == nil {
		return nil, false
	}
	message, err := base64.URLEncoding.DecodeString(text(sent["raw"]))
	return message, err == nil
}

// serve answers the Calendar and Gmail requests the scheduler makes.
func serve(f folder, r *http.Request, target string, body []byte) answer {
	unknown := fault(http.StatusBadRequest, "badRequest")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return unknown
	}
	telling := func(whom string) bool {
		return len(query) == 1 && slices.Equal(query["sendUpdates"], []string{whom})
	}
	conferring := len(query) == 2 && slices.Equal(query["sendUpdates"], []string{"none"}) &&
		slices.Equal(query["conferenceDataVersion"], []string{"1"})
	if escaped, found := strings.CutPrefix(target, eventsURL+"/"); found {
		id, err := url.PathUnescape(escaped)
		switch {
		case err != nil || id == "" || strings.Contains(escaped, "/"):
			return unknown
		case r.Method == http.MethodGet && len(query) == 0:
			return f.get(id)
		case r.Method == http.MethodDelete && (telling("all") || telling("none")):
			return f.remove(id)
		case r.Method == http.MethodPatch && conferring:
			if to, ok := changing(body); ok {
				return f.patch(id, to)
			}
		case r.Method == http.MethodPatch && telling("none"):
			if to, ok := restoring(body); ok {
				return f.restore(id, to)
			}
		}
		return unknown
	}
	switch {
	case r.Method == http.MethodGet && target == eventsURL && listing(query):
		return f.list()
	case r.Method == http.MethodPost && target == eventsURL && conferring:
		sent := members(body)
		request, ok := asked(sent["conferenceData"])
		if !ok {
			return unknown
		}
		return f.insert(sent, request)
	}
	if message, ok := sending(r, target, body); ok {
		return f.mail(message)
	}
	return unknown
}

// listing reports whether query is the scheduler's for a first page; there is
// never another.
func listing(query url.Values) bool {
	for name, valid := range map[string]func(string) bool{
		"singleEvents": func(v string) bool { return v == "true" },
		"maxResults":   func(v string) bool { return v == "250" },
		"maxAttendees": func(v string) bool { return v == "1" },
		"timeMin":      moment,
		"timeMax":      moment,
		"fields":       func(v string) bool { return v != "" },
	} {
		if values := query[name]; len(values) != 1 || !valid(values[0]) {
			return false
		}
	}
	return len(query) == 6
}

func moment(v string) bool {
	_, err := time.Parse(time.RFC3339, v)
	return err == nil
}

// members returns the members of the one JSON object data is, or nil.
func members(data []byte) map[string]json.RawMessage {
	var all map[string]json.RawMessage
	if !utf8.Valid(data) || json.Unmarshal(data, &all) != nil {
		return nil
	}
	return all
}

func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}
