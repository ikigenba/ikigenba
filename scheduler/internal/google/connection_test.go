package google_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

// newServer is a rig whose fake Google is behind real connections on loopback.
// A reply with err ends the request without an answer. dial makes the
// connections to Gmail, when not nil.
func newServer(t *testing.T, http2 bool, dial func() (net.Conn, error), replies ...reply) *rig {
	t.Helper()
	r := newRig(t, replies...)
	held := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, got *http.Request) {
		asked := got.Clone(got.Context())
		asked.URL.Scheme, asked.URL.Host = "https", got.Host
		response, err := r.google.RoundTrip(asked)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		defer func() { _ = response.Body.Close() }()
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, response.Body)
	}))
	held.EnableHTTP2 = http2
	held.StartTLS()
	t.Cleanup(held.Close)
	transport := held.Client().Transport.(*http.Transport).Clone()
	t.Cleanup(transport.CloseIdleConnections)
	transport.TLSClientConfig.ServerName = "example.com"
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "gmail.googleapis.com:443" && dial != nil {
			return dial()
		}
		var d net.Dialer
		return d.DialContext(ctx, network, held.Listener.Addr().String())
	}
	r.client = google.New(r.config(&http.Client{Transport: transport}))
	return r
}

// requireMaybe checks whether err says that the message may have gone out.
func requireMaybe(t *testing.T, err error, maybe bool) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	if errors.Is(err, google.ErrMaybeSent) != maybe {
		t.Errorf("error %v: may be sent %t, want %t", err, !maybe, maybe)
	}
}

func TestMaybeSentByStatus(t *testing.T) {
	// R-ZTSH-JE6P
	for _, status := range []int{302, 400, 401, 403, 404, 408, 429, 500, 502, 503, 504} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			requireMaybe(t, newRig(t, answer(status, `{}`)).send(), status == 502 || status == 504)
			r := newRig(t)
			r.google.grants = []reply{answer(status, `{}`)}
			requireMaybe(t, r.send(), false)
		})
	}
}

func TestMaybeSentWithoutAnswer(t *testing.T) {
	// R-ZTSH-JE6P
	for protocol, http2 := range map[string]bool{"HTTP/1.1": false, "HTTP/2": true} {
		t.Run(protocol+" answer lost", func(t *testing.T) {
			r := newServer(t, http2, nil, reply{err: errors.New("lost")})
			requireMaybe(t, r.send(), true)
			onlyRequest(t, r.google)
		})
		t.Run(protocol+" no longer waited for", func(t *testing.T) {
			g := &gate{make(chan struct{}), make(chan struct{})}
			defer close(g.open)
			requireMaybe(t, newServer(t, http2, nil, reply{status: 200, gate: g}).sendUntil(t, g.arrived), true)
		})
		t.Run(protocol+" token lost", func(t *testing.T) {
			r := newServer(t, http2, nil)
			r.google.grants = []reply{{err: errors.New("lost")}}
			requireMaybe(t, r.send(), false)
		})
		t.Run(protocol+" refused", func(t *testing.T) {
			closed := listen(t)
			if err := closed.Close(); err != nil {
				t.Fatal(err)
			}
			requireMaybe(t, newServer(t, http2, func() (net.Conn, error) { return net.Dial("tcp", closed.Addr().String()) }).send(), false)
		})
		t.Run(protocol+" still dialling", func(t *testing.T) {
			dialling, stop := make(chan struct{}), make(chan struct{})
			defer close(stop)
			r := newServer(t, http2, func() (net.Conn, error) {
				close(dialling)
				<-stop
				return nil, errors.New("stopped")
			})
			requireMaybe(t, r.sendUntil(t, dialling), false)
		})
		t.Run(protocol+" still shaking hands", func(t *testing.T) {
			silent, dialled := listen(t), make(chan struct{})
			r := newServer(t, http2, func() (net.Conn, error) {
				defer close(dialled)
				return net.Dial("tcp", silent.Addr().String())
			})
			requireMaybe(t, r.sendUntil(t, dialled), false)
		})
	}
}

// sendUntil sends a message and gives up on it once reached is closed.
func (r *rig) sendUntil(t *testing.T, reached <-chan struct{}) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.client.Send(ctx, rawMail) }()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the message never got so far")
	}
	cancel()
	return <-done
}

// listen returns a listener on loopback that accepts nothing.
func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}
