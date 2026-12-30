// Package google speaks to Google as the one account the settings name: for a
// token, for Calendar and for Gmail. Only this package reads or writes Google's
// JSON.
package google

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

const (
	// CalendarURL is the base of every Calendar request.
	CalendarURL = "https://www.googleapis.com/calendar/v3"
	// GmailURL is the base of every Gmail request.
	GmailURL = "https://gmail.googleapis.com/gmail/v1"
	// AccessURL is the one address a signed statement is sent to.
	AccessURL = "https://oauth2.googleapis.com/token"
	// CalendarScope is the scope every Calendar call needs.
	CalendarScope = "https://www.googleapis.com/auth/calendar.events.owned"
	// MailScope is the scope sending needs.
	MailScope = "https://www.googleapis.com/auth/gmail.send"
	// Skew is how long before now a statement is dated, for a clock that runs ahead.
	Skew = time.Minute
	// Lead is how long before its end a token is no longer used.
	Lead = 5 * time.Minute
	// MaxPages is the most pages one list is read for.
	MaxPages = 10
	// MaxPage is the most bytes read of one page of a list.
	MaxPage = 4 << 20
	// MaxAnswer is the most bytes read of any other answer.
	MaxAnswer = 1 << 20
	// MaxCode is the most characters kept of the code Google denied with.
	MaxCode = 64
	// MaxDescription is the most characters kept of what Google said of it.
	MaxDescription = 300
	// LinkWait is how long Insert waits before it looks again for a link.
	LinkWait = time.Second
	// LinkWithin is how long after it was called Insert begins nothing more for
	// a link.
	LinkWithin = 15 * time.Second
	// MaxLooks is the most times one Insert waits for a link.
	MaxLooks = 5
	// MaxMakes is the most times one Insert asks again for a link.
	MaxMakes = 2
)

// Config supplies the client's dependencies, all of them required.
type Config struct {
	HTTP      *http.Client
	Key       Key
	Account   string
	Telemetry *telemetry.Writer
	Now       func() time.Time
	After     func(d time.Duration) <-chan time.Time
}

// Client makes the calls to Google and is safe for concurrent use.
type Client struct {
	http      *http.Client
	key       Key
	account   string
	telemetry *telemetry.Writer
	now       func() time.Time
	after     func(d time.Duration) <-chan time.Time
	tokens    tokens
}

// Busy is a span of time an event takes away.
type Busy struct {
	ID         string
	Start, End time.Time
}

// Event is a call to put on the calendar.
type Event struct {
	ID, Summary, Description string
	Start, End               time.Time
}

// New builds a client without contacting anything.
func New(cfg Config) *Client {
	direct := *cfg.HTTP
	direct.Transport = unredirected{direct.Transport}
	return &Client{http: &direct, key: cfg.Key, account: cfg.Account, telemetry: cfg.Telemetry, now: cfg.Now, after: cfg.After}
}

// unredirected takes the address off every answer, so that the client neither
// follows a redirect, sending a token or a signed statement to a place this
// package did not name, nor discards the answer because the address cannot be
// read. A request marked Close goes over a connection of its own.
type unredirected struct{ base http.RoundTripper }

func (u unredirected) RoundTrip(r *http.Request) (*http.Response, error) {
	base := u.base
	if base == nil {
		base = http.DefaultTransport
	}
	if r.Close {
		base = fresh(base)
	}
	response, err := base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	response.Header.Del("Location")
	return response, nil
}

var (
	// ErrUnavailable means no usable answer came, which may pass by itself.
	ErrUnavailable = errors.New("google: unavailable")
	// ErrRefused means Google refused this one request.
	ErrRefused = errors.New("google: request refused")
	// ErrNoLink means Google answered but the event has no Meet link yet.
	ErrNoLink = errors.New("google: event has no meet link")
	// ErrGone means the event was there and has been deleted.
	ErrGone = errors.New("google: event deleted")
	// ErrMaybeSent means nobody knows whether Gmail took the message.
	ErrMaybeSent = errors.New("google: message may have been sent")
)

const called = "google.called"

// send makes one request and records it. Its error never wraps the transport's,
// which quotes the address asked.
func (c *Client) send(ctx context.Context, operation string, request *http.Request) (*http.Response, error) {
	var tried attempt
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), tried.trace()))
	request.Close = apart(operation)
	start := c.telemetry.Now()
	response, err := c.http.Do(request)
	elapsed := max(c.telemetry.Now().Sub(start).Microseconds(), 0)
	status := 0
	if err == nil {
		status = response.StatusCode
	}
	c.telemetry.Emit(ctx, called, telemetry.Attrs{"operation": operation, "status": int64(status), "duration_us": elapsed})
	if err != nil && operation == opSend && !tried.neverLeft(err) {
		return nil, maybeSent(operation, "no answer")
	}
	if err != nil {
		return nil, unavailable(operation, "no answer")
	}
	return response, nil
}
