package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/cli"
	"github.com/ikigenba/ikigenba/mailbox/internal/pages"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

const (
	pid = 4711
	// deadline fails a test that waits for something it started.
	deadline = 10 * time.Second
)

// m is the members of a JSON object.
type m map[string]any

// output is a stream that the program writes to while the test reads it.
type output struct {
	mu   sync.Mutex
	text strings.Builder
}

func (o *output) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(b)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

// sink keeps the events and passes each on to the test.
type sink struct {
	telemetry.Capture
	arrived chan telemetry.Event
}

func (s *sink) Deliver(ctx context.Context, e telemetry.Event) error {
	_ = s.Capture.Deliver(ctx, e)
	s.arrived <- e
	return nil
}

// listener says when the program has closed it.
type listener struct {
	net.Listener
	once   sync.Once
	closed chan struct{}
}

func (l *listener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

// timer is one the program asked After for.
type timer struct {
	d    time.Duration
	fire chan time.Time
}

// rig is a run of the program with a clock, timers and a trail of the test's.
type rig struct {
	t           *testing.T
	p           cli.Process
	env         map[string]string
	out, errout *output
	ln          *listener
	notify      *net.UnixConn
	trail       *sink
	timers      chan timer
	stop        context.CancelCauseFunc
	done        chan int
	returned    time.Time // by when done has the exit code

	mu      sync.Mutex
	now     time.Time
	removed []string
}

// shortDir is a directory whose path leaves room for a socket's name.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mailbox-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func newRig(t *testing.T, dir string) *rig {
	t.Helper()
	t.Setenv(services.Variable, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(shortDir(t), "notify"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = notify.Close() })
	r := &rig{
		t: t, out: &output{}, errout: &output{}, ln: &listener{Listener: ln, closed: make(chan struct{})}, notify: notify,
		trail: &sink{arrived: make(chan telemetry.Event, 1000)}, timers: make(chan timer, 100), done: make(chan int, 1),
		now: time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC),
	}
	r.env = map[string]string{"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1", "NOTIFY_SOCKET": notify.LocalAddr().String()}
	r.p = cli.Process{
		LookupEnv: func(key string) (string, bool) { value, ok := r.env[key]; return value, ok },
		Unsetenv: func(key string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.removed = append(r.removed, key)
			return nil
		},
		Pid: pid, Stdout: r.out, Stderr: r.errout, Version: "a release (a commit)",
		Inherit: func(fd uintptr) (net.Listener, error) {
			if fd != 3 {
				t.Errorf("descriptor %d was taken", fd)
			}
			return r.ln, nil
		},
		Now:   r.clock,
		Sleep: func(context.Context, time.Duration) {},
		After: func(d time.Duration) <-chan time.Time {
			fire := make(chan time.Time, 1)
			r.timers <- timer{d, fire}
			return fire
		},
		Rand: bytes.NewReader(bytes.Repeat([]byte{7}, 1<<16)), Dir: dir, Banner: banner, Sink: r.trail,
	}
	return r
}

// banner is the process's, which shows the user it is given.
func banner(u page.User) page.Banner {
	return page.Banner{Service: "mailbox", Release: "a banner of the test's", Email: u.Email, ProfileURL: u.ProfileURL, LogoutURL: u.LogoutURL}
}

func (r *rig) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *rig) advance(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

func receive[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(deadline):
		t.Fatal("what the test waits for did not happen")
		panic("unreachable")
	}
}

// datagram is the next one sent to NOTIFY_SOCKET.
func (r *rig) datagram() string {
	r.t.Helper()
	if err := r.notify.SetReadDeadline(time.Now().Add(deadline)); err != nil {
		r.t.Fatal(err)
	}
	b := make([]byte, 128)
	n, _, err := r.notify.ReadFromUnix(b)
	if err != nil {
		r.t.Fatalf("no datagram: %v; standard error %q", err, r.errout)
	}
	return string(b[:n])
}

// silent says that nothing more was sent to NOTIFY_SOCKET by a run that is over:
// what the test sends itself is the next there.
func (r *rig) silent() {
	r.t.Helper()
	c, err := net.DialUnix("unixgram", nil, r.notify.LocalAddr().(*net.UnixAddr))
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("the test's own")); err != nil {
		r.t.Fatal(err)
	}
	if got := r.datagram(); got != "the test's own" {
		r.t.Fatalf("NOTIFY_SOCKET was sent %q", got)
	}
}

func (r *rig) start() {
	r.t.Helper()
	ctx, stop := context.WithCancelCause(context.WithoutCancel(r.t.Context()))
	r.stop = stop
	r.t.Cleanup(func() { stop(nil) })
	go func() {
		code := cli.Run(ctx, r.p)
		r.returned = time.Now()
		r.done <- code
	}()
	if r.env["NOTIFY_SOCKET"] != "" {
		if got := r.datagram(); got != "READY=1" {
			r.t.Fatalf("NOTIFY_SOCKET was sent %q", got)
		}
	}
}

// finish stops the run, which has to succeed in silence.
func (r *rig) finish() {
	r.t.Helper()
	r.stop(errors.New("the test is over"))
	r.succeeded()
}

func (r *rig) succeeded() {
	r.t.Helper()
	if code := receive(r.t, r.done); code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" {
		r.t.Fatalf("exit code %d, %q, %q", code, r.out, r.errout)
	}
}

func (r *rig) failed() {
	r.t.Helper()
	if code := receive(r.t, r.done); code != cli.ExitServerFailed || r.out.String() != "" || !oneLine(r.errout.String()) {
		r.t.Fatalf("exit code %d, %q, %q", code, r.out, r.errout)
	}
}

// answer is a response that was read whole.
type answer struct {
	status int
	body   string
}

func (r *rig) request(method, path, user, body string) (answer, error) {
	req, err := http.NewRequestWithContext(r.t.Context(), method, "http://"+r.ln.Addr().String()+path, strings.NewReader(body))
	if err != nil {
		return answer{}, err
	}
	req.Host = "mailbox.example.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-User-Email", "ann@example.test")
	if user != "" {
		req.Header.Set("X-User-Id", user)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: deadline}
	response, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = response.Body.Close() }()
	read, err := io.ReadAll(response.Body)
	return answer{response.StatusCode, string(read)}, err
}

func (r *rig) do(method, path, user, body string) answer {
	r.t.Helper()
	got, err := r.request(method, path, user, body)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// session is the members that name one of ann's sessions.
func session(host, id, process string, further m) string {
	members := m{"host": host, "session": id, "process": process}
	for name, value := range further {
		members[name] = value
	}
	body, err := json.Marshal(members)
	if err != nil {
		panic(err)
	}
	return string(body)
}

// call posts for ann and is answered 200 with the JSON object want.
func (r *rig) call(name, body, want string) {
	r.t.Helper()
	if got := r.do(http.MethodPost, "/api/"+name, "ann", body); got != (answer{http.StatusOK, want}) {
		r.t.Fatalf("%s = %+v; want %s", name, got, want)
	}
}

// hold starts a wait and returns its timer once it is held.
func (r *rig) hold(body string) (timer, <-chan answer) {
	r.t.Helper()
	answers := make(chan answer, 1)
	go func() {
		got, err := r.request(http.MethodPost, "/api/wait", "ann", body)
		if err != nil {
			got.body = err.Error()
		}
		answers <- got
	}()
	select {
	case held := <-r.timers:
		return held, answers
	case got := <-answers:
		r.t.Fatalf("the wait was not held but answered %+v", got)
	case <-time.After(deadline):
		r.t.Fatal("the wait was not held")
	}
	panic("unreachable")
}

// unfinished starts a register whose body lacks its last byte, and returns once
// the program is answering it.
func (r *rig) unfinished(name string) (c net.Conn, rest string) {
	r.t.Helper()
	c, err := net.Dial("tcp", r.ln.Addr().String())
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(deadline)); err != nil {
		r.t.Fatal(err)
	}
	body := session("ld01", name, "p", m{"name": name})
	if _, err := fmt.Fprintf(c, "POST /api/register HTTP/1.1\r\nHost: mailbox.example.test\r\nX-User-Id: ann\r\nX-Request-Id: %s\r\nContent-Length: %d\r\n\r\n%s", name, len(body), body[:len(body)-1]); err != nil {
		r.t.Fatal(err)
	}
	for e := receive(r.t, r.trail.arrived); e.RequestID != name; {
		e = receive(r.t, r.trail.arrived)
	}
	return c, body[len(body)-1:]
}

const nothing = `{"messages":[]}`

func addresses(t *testing.T, dir string, now time.Time) []store.Address {
	t.Helper()
	d, err := db.Open(t.Context(), db.Config{Path: filepath.Join(dir, "state", "mailbox.db"), Migrations: mailbox.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	list, _, err := store.New(d, store.Config{Now: func() time.Time { return now }, Silent: time.Hour}).List(t.Context(), "ann", store.Filter{}, store.Address{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// R-5REY-H85V
func TestSocketPassedIn(t *testing.T) {
	r := newRig(t, t.TempDir())
	r.start()
	r.call("register", session("ld01", "s1", "p1", m{"name": "reviewer"}), `{"address":"reviewer@ld01"}`)
	r.mu.Lock()
	slices.Sort(r.removed)
	if want := []string{"LISTEN_FDNAMES", "LISTEN_FDS", "LISTEN_PID"}; !slices.Equal(r.removed, want) {
		t.Errorf("removed %v; want %v", r.removed, want)
	}
	r.mu.Unlock()
	r.finish()

	own := strconv.Itoa(pid)
	for _, env := range []map[string]string{
		nil,
		{"LISTEN_PID": own},
		{"LISTEN_FDS": "1"},
		{"LISTEN_PID": "", "LISTEN_FDS": ""},
		{"LISTEN_PID": "4712", "LISTEN_FDS": "1"},
		{"LISTEN_PID": own, "LISTEN_FDS": "0"},
		{"LISTEN_PID": own, "LISTEN_FDS": "2"},
		{"LISTEN_PID": own, "LISTEN_FDS": "-1"},
		{"LISTEN_PID": own, "LISTEN_FDS": "one"},
	} {
		dir := t.TempDir()
		code, stdout, stderr := command(t, dir, env)
		if code != cli.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, "mailbox: ") {
			t.Errorf("%v: %d, %q, %q", env, code, stdout, stderr)
		}
		empty(t, dir)
	}
}

// change runs a statement on the records under dir while no run has them.
func change(t *testing.T, dir, statement string, args ...any) {
	t.Helper()
	d, err := db.Open(t.Context(), db.Config{Path: filepath.Join(dir, "state", "mailbox.db"), Migrations: mailbox.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(statement, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

// before writes what the release before does when a session registers, and gives
// it an unread message, and when it ends.
func before(t *testing.T, dir, name string, ends bool) {
	t.Helper()
	change(t, dir, `INSERT INTO addresses (user, name, host, state, heard, session, process, confirmed) VALUES (?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT (user, name, host) DO UPDATE SET state = excluded.state, heard = excluded.heard, session = excluded.session, process = excluded.process`,
		"ann", name, "ld01", "registered", 0, "of-"+name, "p")
	change(t, dir, "INSERT OR REPLACE INTO names (user, host, session, name) VALUES (?, ?, ?, ?)", "ann", "ld01", "of-"+name, name)
	change(t, dir, "INSERT INTO messages (address, sender, sent, text) SELECT id, ?, ?, ? FROM addresses WHERE name = ?", "builder@ld02", 0, "for "+name, name)
	if ends {
		change(t, dir, "UPDATE addresses SET state = ?, session = NULL, process = NULL WHERE user = ? AND host = ? AND session = ? AND process = ?", "ended", "ann", "ld01", "of-"+name, "p")
	}
}

// R-DQ9B-PDX1
func TestStartFails(t *testing.T) {
	t.Run("socket", func(t *testing.T) {
		r := newRig(t, t.TempDir())
		r.p.Inherit = func(uintptr) (net.Listener, error) { return nil, errors.New("not a\nsocket") }
		r.done <- cli.Run(t.Context(), r.p)
		r.failed()
		if !strings.Contains(r.errout.String(), "not a socket") {
			t.Errorf("diagnostic %q", r.errout)
		}
		r.silent()
	})
	for name, prepare := range map[string]func(dir string) error{
		"state is a file": func(dir string) error { return os.WriteFile(filepath.Join(dir, "state"), nil, 0o600) },
		"no database": func(dir string) error {
			return errors.Join(os.Mkdir(filepath.Join(dir, "state"), 0o700),
				os.WriteFile(filepath.Join(dir, "state", "mailbox.db"), []byte("something else altogether"), 0o600))
		},
		"database is a directory": func(dir string) error { return os.MkdirAll(filepath.Join(dir, "state", "mailbox.db"), 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			// The path holds a line break, and an error may hold the path.
			dir := filepath.Join(t.TempDir(), "two\nlines")
			if err := errors.Join(os.Mkdir(dir, 0o700), prepare(dir)); err != nil {
				t.Fatal(err)
			}
			r := newRig(t, dir)
			_, want := db.Open(t.Context(), db.Config{Path: filepath.Join(dir, "state", "mailbox.db"), Migrations: mailbox.Migrations()})
			if want == nil {
				t.Fatal("the database can be opened")
			}
			r.done <- cli.Run(t.Context(), r.p)
			r.failed()
			if !strings.Contains(r.errout.String(), strings.ReplaceAll(want.Error(), "\n", " ")) {
				t.Errorf("diagnostic %q; want %v", r.errout, want)
			}
			r.silent()
		})
	}
	// What cannot be settled is never followed by the word that it is ready.
	// R-9RLE-TS9B
	t.Run("records", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "state"), 0o700); err != nil {
			t.Fatal(err)
		}
		before(t, dir, "gone", true)
		change(t, dir, "CREATE TRIGGER stuck BEFORE DELETE ON messages BEGIN SELECT RAISE(ABORT, 'not to be\nsettled'); END")
		r := newRig(t, dir)
		r.done <- cli.Run(t.Context(), r.p)
		r.failed()
		if !strings.Contains(r.errout.String(), "not to be settled") {
			t.Errorf("diagnostic %q", r.errout)
		}
		r.silent()
	})
}

// R-9RLE-TS9B
func TestSettledWhenReady(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	before(t, dir, "gone", true)
	before(t, dir, "reviewer", false)
	r := newRig(t, dir)
	r.start()
	r.call("wait", session("ld01", "of-reviewer", "p", nil), `{"messages":[{"number":2,"from":"builder@ld02","sent":"1970-01-01T00:00:00Z","text":"for reviewer"}]}`)
	r.call("register", session("ld01", "s1", "p", m{"name": "gone"}), `{"address":"gone@ld01"}`)
	r.call("wait", session("ld01", "s1", "p", m{"hold": 0}), nothing)
	r.finish()
}

// R-5TUR-8RN9
func TestReady(t *testing.T) {
	r := newRig(t, t.TempDir())
	r.start() // It reads the one datagram.
	r.do(http.MethodGet, "/", "ann", "")
	r.finish()
	r.silent()

	r = newRig(t, t.TempDir())
	r.env["NOTIFY_SOCKET"] = ""
	r.start()
	r.do(http.MethodGet, "/", "ann", "")
	r.finish()
	r.silent()
}

// R-5V2N-MJDY
func TestServes(t *testing.T) {
	dir, file := t.TempDir(), filepath.Join(t.TempDir(), "services.json")
	if err := os.WriteFile(file, []byte(`{"services":[{"name":"auth","url":"https://accounts.example.test","description":"d","socket":"/s","enabled":true,"mcp":false}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, dir)
	r.env["MAILBOX_HOLD_SECONDS"] = "40"
	r.env["MAILBOX_SILENT_SECONDS"] = "7200"
	r.env["MAILBOX_MAX_WAITS"] = "1"
	r.env[services.Variable] = file
	r.start()
	a, b := "reviewer", "builder"
	r.call("register", session("ld01", a, "p", m{"name": a}), `{"address":"reviewer@ld01"}`)
	r.call("register", session("ld01", b, "p", m{"name": b}), `{"address":"builder@ld01"}`)
	r.advance(time.Minute)
	r.call("send", session("ld01", b, "p", m{"to": a, "text": "hello"}), `{"address":"reviewer@ld01","number":1}`)
	r.call("wait", session("ld01", a, "p", nil), `{"messages":[{"number":1,"from":"builder@ld01","sent":"2030-03-04T13:01:00Z","text":"hello"}]}`)

	// The hold, and how many waits are held, are the settings'.
	held, answers := r.hold(session("ld01", a, "p", m{"confirm": 1}))
	if held.d != 40*time.Second {
		t.Errorf("the hold is %v", held.d)
	}
	if got := r.do(http.MethodPost, "/api/wait", "ann", session("ld01", b, "p", nil)); got != (answer{http.StatusServiceUnavailable, api.Busy + "\n"}) {
		t.Errorf("a second wait = %+v", got)
	}
	held.fire <- r.clock()
	if got := receive(t, answers); got != (answer{http.StatusOK, nothing}) {
		t.Errorf("a hold that is over = %+v", got)
	}

	// So is the silence.
	listed := func(state string) string {
		rest := `@ld01","state":"` + state + `","last_heard":"2030-03-04T13:01:00Z","session":"`
		return `{"addresses":[{"address":"` + b + rest + b + `"},{"address":"` + a + rest + a + `"}]}`
	}
	r.advance(2*time.Hour - time.Millisecond)
	for _, state := range []string{store.Listening, store.Silent} {
		if got := r.do(http.MethodGet, "/api/list", "ann", ""); got != (answer{http.StatusOK, listed(state)}) {
			t.Errorf("list = %+v; want %s", got, listed(state))
		}
		r.advance(time.Millisecond)
	}

	// The pages have the process's banner and the address of auth in the file.
	shown := banner(page.User{Email: "ann@example.test", ProfileURL: "https://accounts.example.test/", LogoutURL: "https://accounts.example.test/logout"})
	templates, err := page.Templates().ParseFS(mailbox.Assets(), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	expect := func(path, user string, status int, name string, data any) {
		t.Helper()
		var body bytes.Buffer
		if err := templates.ExecuteTemplate(&body, name, data); err != nil {
			t.Fatal(err)
		}
		if got := r.do(http.MethodGet, path, user, ""); got != (answer{status, body.String()}) {
			t.Errorf("%s = %+v", path, got)
		}
	}
	expect("/", "ann", http.StatusOK, "landing", pages.LandingData{Banner: shown})
	expect("/api/", "ann", http.StatusNotFound, "notfound", pages.NoticeData{Banner: shown})
	shown.Trail = []page.Level{{Name: "about", URL: "/about"}}
	expect("/about", "ann", http.StatusOK, "about", pages.AboutData{Banner: shown, Description: pages.Description})
	if got := r.do(http.MethodGet, "/api/list", "", ""); got != (answer{http.StatusInternalServerError, identity.MissingBody}) {
		t.Errorf("without a user = %+v", got)
	}
	r.finish()

	at := time.Date(2030, 3, 4, 13, 1, 0, 0, time.UTC)
	want := []store.Address{{Name: b, Host: "ld01", Session: b, State: store.Listening, LastHeard: at}, {Name: a, Host: "ld01", Session: a, State: store.Listening, LastHeard: at}}
	if got := addresses(t, dir, at); !reflect.DeepEqual(got, want) {
		t.Errorf("the records hold %v; want %v", got, want)
	}
}

// No request is answered past the handler, not even one for no path.
// R-5V2N-MJDY
func TestOptionsForTheServer(t *testing.T) {
	r := newRig(t, t.TempDir())
	r.start()
	for user, want := range map[string]int{"X-User-Id: ann\r\n": http.StatusNotFound, "": http.StatusInternalServerError} {
		c, err := net.Dial("tcp", r.ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		if err := c.SetDeadline(time.Now().Add(deadline)); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(c, "OPTIONS * HTTP/1.1\r\nHost: mailbox.example.test\r\n%s\r\n", user); err != nil {
			t.Fatal(err)
		}
		response, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Errorf("OPTIONS * with %q = %d; want %d", user, response.StatusCode, want)
		}
	}
	r.finish()
	paths := map[any]int{}
	for _, e := range r.trail.Events() {
		if e.Name == "request.started" {
			paths[e.Attrs["path"]]++
		}
	}
	if want := (map[any]int{"*": 2}); !reflect.DeepEqual(paths, want) {
		t.Errorf("the trail has requests for %v; want %v", paths, want)
	}
}

// R-BUXQ-5OKW
func TestRecordsLast(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir)
	r.start()
	done := func(name, body string) {
		t.Helper()
		if got := r.do(http.MethodPost, "/api/"+name, "ann", body); got != (answer{status: http.StatusNoContent}) {
			t.Fatalf("%s = %+v", name, got)
		}
	}
	register := func(host, id, name, address string) {
		t.Helper()
		further := m{}
		if name != "" {
			further["name"] = name
		}
		r.call("register", session(host, id, "p", further), `{"address":"`+address+`"}`)
	}
	register("ld02", "sender", "sender", "sender@ld02")
	register("ld01", "ended", "gone", "gone@ld01")
	done("end", session("ld01", "ended", "p", nil))
	register("ld01", "former", "desk", "desk@ld01")
	register("ld01", "holder", "desk", "desk@ld01")
	register("ld01", "renamed", "first", "first@ld01")
	register("ld01", "renamed", "second", "second@ld01")
	register("ld01", "nameless", "", "nameless@ld01")
	for i, sent := range [][2]string{{"desk", "one"}, {"desk", "two"}, {"desk", "three"}, {"nameless", "for nameless"}, {"second", "for second"}} {
		r.call("send", session("ld02", "sender", "p", m{"to": sent[0], "text": sent[1]}), `{"address":"`+sent[0]+`@ld01","number":`+strconv.Itoa(i+1)+`}`)
	}
	message := func(number int, text string) string {
		return `{"number":` + strconv.Itoa(number) + `,"from":"sender@ld02","sent":"2030-03-04T13:00:00Z","text":"` + text + `"}`
	}
	kept := `{"messages":[` + message(2, "two") + "," + message(3, "three") + "]}"
	r.call("wait", session("ld01", "holder", "p", m{"confirm": 1}), kept)
	// One signal is there unread, and two are to come.
	done("watch", session("ld02", "sender", "p", m{"to": "gone"}))
	done("watch", session("ld02", "sender", "p", m{"to": "second"}))
	done("watch", session("ld01", "nameless", "p", m{"to": "second"}))
	signal := r.do(http.MethodPost, "/api/wait", "ann", session("ld02", "sender", "p", nil))
	list := r.do(http.MethodGet, "/api/list?all=true", "ann", "")
	r.finish()

	r = newRig(t, dir)
	r.start()
	if got := r.do(http.MethodGet, "/api/list?all=true", "ann", ""); got != list || got.status != http.StatusOK {
		t.Errorf("list = %+v; before %+v", got, list)
	}
	states := map[string]string{}
	for _, a := range addresses(t, dir, r.clock()) {
		states[a.String()] = a.State + " " + a.Session
	}
	if want := (map[string]string{
		"sender@ld02": "listening sender", "gone@ld01": "ended ", "desk@ld01": "listening holder", "first@ld01": "ended ", "second@ld01": "registered renamed",
	}); !reflect.DeepEqual(states, want) {
		t.Errorf("the records hold %v; want %v", states, want)
	}
	r.call("wait", session("ld01", "holder", "p", nil), kept)
	r.call("wait", session("ld01", "holder", "p", m{"confirm": 1}), kept)
	r.call("wait", session("ld01", "nameless", "p", nil), `{"messages":[`+message(4, "for nameless")+"]}")
	r.call("wait", session("ld01", "renamed", "p", nil), `{"messages":[`+message(5, "for second")+"]}")
	if got := r.do(http.MethodPost, "/api/wait", "ann", session("ld02", "sender", "p", nil)); got != signal || !strings.Contains(got.body, "gone@ld01") {
		t.Errorf("the signal that was there = %+v; before %+v", got, signal)
	}
	if got := r.do(http.MethodPost, "/api/wait", "ann", session("ld01", "former", "p", nil)); got != (answer{http.StatusConflict, api.Taken + "\n"}) {
		t.Errorf("a wait of the former holder = %+v", got)
	}
	done("end", session("ld01", "renamed", "p", nil))
	for _, watcher := range []string{session("ld02", "sender", "p", m{"confirm": 6}), session("ld01", "nameless", "p", m{"confirm": 4})} {
		got := r.do(http.MethodPost, "/api/wait", "ann", watcher)
		if got.status != http.StatusOK || strings.Count(got.body, `"exit":{"address":"second@ld01","session":"renamed"}`) != 1 || strings.Count(got.body, `"number"`) != 1 {
			t.Errorf("the signal of the end = %+v", got)
		}
	}
	// The name an id last had is known, and so is the last number given.
	r.call("register", session("ld01", "ended", "another", nil), `{"address":"gone@ld01"}`)
	r.call("send", session("ld01", "ended", "another", m{"to": "sender", "text": "next"}), `{"address":"sender@ld02","number":9}`)
	r.finish()
}

// R-N0BQ-SWQB
func TestHeader(t *testing.T) {
	r := newRig(t, t.TempDir())
	// Neither the setting's default nor that of another.
	const header = 2 * time.Second
	r.env["MAILBOX_HEADER_SECONDS"] = "2"
	r.start()
	r.call("register", session("ld01", "s1", "p", m{"name": "reviewer"}), `{"address":"reviewer@ld01"}`)
	held, answers := r.hold(session("ld01", "s1", "p", nil))
	late, rest := r.unfinished("late")

	began := time.Now()
	c, err := net.Dial("tcp", r.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	// One header follows another until the connection is closed.
	_, err = io.WriteString(c, "GET /headless HTTP/1.1\r\nHost: mailbox.example.test\r\nX-User-Id: ann\r\n")
	for err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		if time.Since(began) > 2*header {
			t.Fatalf("the connection is open after %v", time.Since(began))
		}
		if _, err = io.WriteString(c, "X-More: x\r\n"); err != nil {
			break
		}
		if err = c.SetReadDeadline(time.Now().Add(header / 20)); err == nil {
			_, err = c.Read(make([]byte, 1))
		}
	}
	if spent := time.Since(began); spent < header {
		t.Errorf("the connection was closed after %v", spent)
	}

	// The two that had their headers whole before are not limited by it.
	if _, err := io.WriteString(late, rest); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(late), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("the request whose body took longer = %d", response.StatusCode)
	}
	if len(answers) != 0 {
		t.Error("the wait was answered before its hold was over")
	}
	held.fire <- r.clock()
	if got := receive(t, answers); got != (answer{http.StatusOK, nothing}) {
		t.Errorf("the wait = %+v", got)
	}
	r.finish()
	for _, e := range r.trail.Events() {
		if e.Attrs["path"] == "/headless" {
			t.Errorf("the trail has %+v", e)
		}
	}
}

// R-5WAK-0B4N, R-5XIG-E2VC
func TestStop(t *testing.T) {
	r := newRig(t, t.TempDir())
	// The allowance would fail the test, were the waits to use it.
	r.env["DRAIN_SECONDS"] = "3600"
	r.start()
	r.call("register", session("ld01", "s1", "p", m{"name": "reviewer"}), `{"address":"reviewer@ld01"}`)
	r.call("register", session("ld01", "s2", "p", m{"name": "builder"}), `{"address":"builder@ld01"}`)
	_, first := r.hold(session("ld01", "s1", "p", nil))
	_, second := r.hold(session("ld01", "s2", "p", nil))
	c, rest := r.unfinished("late")
	r.stop(errors.New("stop"))
	for _, answers := range []<-chan answer{first, second} {
		if got := receive(t, answers); got != (answer{http.StatusOK, nothing}) {
			t.Errorf("an open wait = %+v", got)
		}
	}
	receive(t, r.ln.closed)
	if c, err := net.Dial("tcp", r.ln.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("a connection was taken after the stop")
	}
	if len(r.done) != 0 {
		t.Fatal("the run did not wait for the request it was answering")
	}
	if _, err := io.WriteString(c, rest); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if body, err := io.ReadAll(response.Body); err != nil || response.StatusCode != http.StatusOK || string(body) != `{"address":"late@ld01"}` {
		t.Errorf("the request in progress = %d %q, %v", response.StatusCode, body, err)
	}
	r.succeeded()
}

// R-5WAK-0B4N, R-5XIG-E2VC, R-5YQC-RUM1
func TestStopCutsOff(t *testing.T) {
	r := newRig(t, t.TempDir())
	r.env["DRAIN_SECONDS"] = "1"
	r.start()
	c, _ := r.unfinished("late")
	asked := time.Now()
	r.stop(errors.New("a cause of the test's"))
	r.failed()
	// Below the 5 seconds that are the setting's default.
	if spent := time.Since(asked); spent < time.Second || spent > 4*time.Second {
		t.Errorf("the request was cut off after %v", spent)
	}
	if rest, _ := io.ReadAll(c); strings.Contains(string(rest), "late@ld01") {
		t.Errorf("the request that was cut off got %q", rest)
	}
	// The allowance is used up, and still the trail says why.
	events := r.trail.Events()
	last := events[len(events)-1]
	if last.Name != "service.stopping" || !reflect.DeepEqual(last.Attrs, telemetry.Attrs{"reason": "a cause of the test's"}) {
		t.Errorf("the last event is %+v", last)
	}
}

// R-5XIG-E2VC, R-5YQC-RUM1
func TestListenerFails(t *testing.T) {
	r := newRig(t, t.TempDir())
	r.env["DRAIN_SECONDS"] = "3600"
	r.start()
	r.call("register", session("ld01", "s1", "p", m{"name": "reviewer"}), `{"address":"reviewer@ld01"}`)
	_, answers := r.hold(session("ld01", "s1", "p", nil))
	if err := r.ln.Close(); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, answers); got != (answer{http.StatusOK, nothing}) {
		t.Errorf("an open wait = %+v", got)
	}
	r.failed()
	if !strings.Contains(r.errout.String(), net.ErrClosed.Error()) {
		t.Errorf("diagnostic %q", r.errout)
	}
	events := r.trail.Events()
	if last := events[len(events)-1]; last.Name != "service.stopping" {
		t.Errorf("the last event is %+v", last)
	}
}

// A telemetry that takes nothing is no reason to fail or to write a line.
// R-5XIG-E2VC
func TestTrailIsLostSilently(t *testing.T) {
	r := newRig(t, t.TempDir())
	r.p.Sink = refusing{}
	r.start()
	r.do(http.MethodGet, "/", "ann", "")
	r.finish()
}

type refusing struct{}

func (refusing) Deliver(context.Context, telemetry.Event) error { return errors.New("no telemetry") }

// stuck takes the first event and never returns from the next, whatever its
// context, until the test is over.
type stuck struct {
	*sink
	over <-chan struct{}
}

func (s stuck) Deliver(ctx context.Context, e telemetry.Event) error {
	_ = s.sink.Deliver(ctx, e)
	if e.Name != "service.started" {
		<-s.over
	}
	return nil
}

// The runs go on at the same time, since each takes seconds.
// R-N1JN-6OH0
func TestLastEvents(t *testing.T) {
	over := make(chan struct{})
	defer close(over)
	type run struct {
		*rig
		drain, last  int
		fails        bool   // the listener does, or else the stop is asked for
		request      string // is none, answered early before the stop, cut off by the drain or answered late in it
		c            net.Conn
		rest         string
		least, began time.Time
	}
	var runs []*run
	for _, fails := range []bool{false, true} {
		runs = append(runs,
			&run{drain: 2, last: 3, fails: fails},
			&run{drain: 3, last: 2, fails: fails},
			&run{drain: 2, last: 3, fails: fails, request: "early"},
			&run{drain: 1, last: 2, fails: fails, request: "cut"},
			&run{drain: 3, last: 1, fails: fails, request: "cut"},
			&run{drain: 2, last: 3, fails: fails, request: "late"},
			&run{drain: 3, last: 2, fails: fails, request: "late"})
	}
	for _, r := range runs {
		r.rig = newRig(t, t.TempDir())
		r.p.Sink = stuck{r.trail, over}
		r.env["DRAIN_SECONDS"] = strconv.Itoa(r.drain)
		r.env["MAILBOX_LAST_EVENTS_SECONDS"] = strconv.Itoa(r.last)
		r.start()
		switch r.request {
		case "early":
			r.do(http.MethodGet, "/", "ann", "") // which closes its connection
		case "cut", "late":
			r.c, r.rest = r.unfinished(r.request)
		}
	}
	end := func(r *run) {
		r.began = time.Now()
		r.least = r.began.Add(time.Duration(max(r.drain, r.last)) * time.Second)
		if r.request == "cut" {
			r.least = r.began.Add(time.Duration(r.drain+r.last) * time.Second)
		}
		if !r.fails {
			r.stop(errors.New("stop"))
		} else if err := r.ln.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range runs {
		if r.request != "early" {
			end(r)
		}
	}
	// The last connection is closed well before the stop, or well after it and well
	// within the drain.
	time.Sleep(500 * time.Millisecond)
	for _, r := range runs {
		switch r.request {
		case "early":
			end(r)
		case "late":
			if least := time.Now().Add(time.Duration(r.last) * time.Second); least.After(r.least) {
				r.least = least
			}
			if _, err := io.WriteString(r.c, r.rest); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, r := range runs {
		if r.fails || r.request == "cut" {
			r.failed()
		} else {
			r.succeeded()
		}
		// The server may see half a second late that a connection is closed.
		if r.returned.Before(r.least) || r.returned.After(r.least.Add(1500*time.Millisecond)) {
			t.Errorf("drain %d, last events %d, listener fails %v, request %q: returned after %v; want %v",
				r.drain, r.last, r.fails, r.request, r.returned.Sub(r.began), r.least.Sub(r.began))
		}
	}
}

// R-5YQC-RUM1, R-5ZY9-5MCQ
func TestTrail(t *testing.T) {
	r := newRig(t, t.TempDir())
	r.start()
	r.call("register", session("ld01", "s1", "p", m{"name": "reviewer"}), `{"address":"reviewer@ld01"}`)
	r.call("send", session("ld01", "s1", "p", m{"to": "reviewer", "text": "x"}), `{"address":"reviewer@ld01","number":1}`)
	r.do(http.MethodPost, "/api/wait", "ann", session("ld01", "s1", "p", nil))
	r.do(http.MethodPost, "/api/wait", "ann", "{")
	r.do(http.MethodGet, "/api/list", "ann", "")
	r.do(http.MethodPost, "/api/end", "ann", session("ld01", "s1", "p", nil))
	r.do(http.MethodGet, "/about", "ann", "")
	r.do(http.MethodGet, "/", "", "")
	r.stop(errors.New("a cause of the test's"))
	r.succeeded()

	events := r.trail.Events()
	first, last := events[0], events[len(events)-1]
	if first.Name != "service.started" || !reflect.DeepEqual(first.Attrs, telemetry.Attrs{"version": "a release (a commit)"}) {
		t.Errorf("the first event is %+v", first)
	}
	if last.Name != "service.stopping" || !reflect.DeepEqual(last.Attrs, telemetry.Attrs{"reason": "a cause of the test's"}) {
		t.Errorf("the last event is %+v", last)
	}
	counts := map[string]int{}
	for _, e := range events {
		counts[e.Name]++
		if e.Service != "mailbox" {
			t.Errorf("an event of %q", e.Service)
		}
	}
	if want := map[string]int{"service.started": 1, "request.started": 8, "request.finished": 8, "service.stopping": 1}; !reflect.DeepEqual(counts, want) {
		t.Errorf("events %v; want %v", counts, want)
	}
}

// R-IFCF-AVXU
func TestDefaults(t *testing.T) {
	r := newRig(t, "")
	// The sink is found through the process's own environment.
	dir := shortDir(t)
	ln, err := net.Listen("unix", filepath.Join(dir, "telemetry"))
	if err != nil {
		t.Fatal(err)
	}
	telemetryServer := &http.Server{Handler: telemetry.IngestHandler(r.trail), ReadHeaderTimeout: deadline}
	go func() { _ = telemetryServer.Serve(ln) }()
	defer func() { _ = telemetryServer.Close() }()
	file := filepath.Join(dir, "services.json")
	entry, err := json.Marshal(m{"services": []m{{"name": "telemetry", "url": "", "description": "", "socket": ln.Addr().String(), "enabled": true, "mcp": false}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, entry, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(services.Variable, file)
	r.p.Sink = nil
	t.Chdir(t.TempDir())
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	r.start()
	r.call("register", session("ld01", "s1", "p", m{"name": "reviewer"}), `{"address":"reviewer@ld01"}`)
	r.finish()
	var names []string
	for _, e := range r.trail.Events() {
		names = append(names, e.Name)
	}
	if want := []string{"service.started", "request.started", "request.finished", "service.stopping"}; !slices.Equal(names, want) {
		t.Errorf("telemetry was sent %v; want %v", names, want)
	}
	if got := addresses(t, working, r.clock()); len(got) != 1 || got[0].String() != "reviewer@ld01" {
		t.Errorf("the records hold %v", got)
	}
	_, want, _ := command(t, working, nil, "db", "status")
	if code, got, _ := command(t, "", nil, "db", "status"); code != cli.ExitSuccess || got != want || got == "" {
		t.Errorf("db status = %d, %q; want %q", code, got, want)
	}
}
