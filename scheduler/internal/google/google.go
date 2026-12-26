// Package google speaks to Google: Calendar as the calendar account and Gmail
// as the sending account. Only this package reads or writes Google's JSON.
package google

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/ikigenba/ikigenba/appkit/connections"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

const (
	// CalendarURL is the base of every Calendar request.
	CalendarURL = "https://www.googleapis.com/calendar/v3"
	// GmailURL is the base of every Gmail request.
	GmailURL = "https://gmail.googleapis.com/gmail/v1"
	// CalendarScope is the scope every Calendar call needs.
	CalendarScope = "https://www.googleapis.com/auth/calendar.events.owned"
	// MailScope is the scope sending needs.
	MailScope = "https://www.googleapis.com/auth/gmail.compose"
	// Provider is the name connections knows Google by.
	Provider = "google"
	// DefaultTokenWait is how long connections has to answer.
	DefaultTokenWait = 10 * time.Second
	// MaxPages is the most pages one list is read for.
	MaxPages = 10
	// MaxPage is the most bytes read of one page of a list.
	MaxPage = 4 << 20
	// MaxAnswer is the most bytes read of any other answer.
	MaxAnswer = 1 << 20
)

var (
	// ErrBroken means a person has to act before the account works again.
	ErrBroken = errors.New("google: account broken")
	// ErrUnavailable means no usable answer came, which may pass by itself.
	ErrUnavailable = errors.New("google: unavailable")
	// ErrRefused means Google refused this one request.
	ErrRefused = errors.New("google: request refused")
)

// Config supplies the client's dependencies.
type Config struct {
	HTTP        *http.Client
	Connections *connections.Client
	Telemetry   *telemetry.Writer
	TokenWait   time.Duration
}

// Client makes the calls to Google and is safe for concurrent use.
type Client struct {
	http        *http.Client
	connections *connections.Client
	telemetry   *telemetry.Writer
	tokenWait   time.Duration
}

// Account is the suite user a call acts as.
type Account struct{ UserID, Email string }

// Busy is a span of time an event takes away.
type Busy struct {
	ID         string
	Start, End time.Time
}

// Event is a call to put on the calendar.
type Event struct {
	ID, Summary, Description, Location string
	Start, End                         time.Time
	GuestName, GuestEmail              string
}

// New builds a client without contacting anything.
func New(cfg Config) *Client {
	base := cfg.HTTP
	if base == nil {
		base = http.DefaultClient
	}
	direct := *base
	direct.Transport = unredirected{base.Transport}
	wait := cfg.TokenWait
	if wait == 0 {
		wait = DefaultTokenWait
	}
	return &Client{http: &direct, connections: cfg.Connections, telemetry: cfg.Telemetry, tokenWait: wait}
}

// unredirected takes the address off every answer, so that the client neither
// follows a redirect, sending the token to a place this package did not name,
// nor discards the answer because the address cannot be read.
type unredirected struct{ base http.RoundTripper }

func (u unredirected) RoundTrip(r *http.Request) (*http.Response, error) {
	base := u.base
	if base == nil {
		base = http.DefaultTransport
	}
	response, err := base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	response.Header.Del("Location")
	return response, nil
}

// Check reports whether a's connection can serve scope, without asking Google.
func (c *Client) Check(ctx context.Context, a Account, scope string) error {
	_, err := c.token(ctx, a, scope)
	return err
}

// token's errors never wrap what connections said, which may quote an answer.
func (c *Client) token(ctx context.Context, a Account, scope string) (string, error) {
	if a.UserID == "" {
		return "", fmt.Errorf("token: no user known: %w", ErrBroken)
	}
	if c.connections == nil {
		return "", fmt.Errorf("token: no connections: %w", ErrUnavailable)
	}
	caller, _ := identity.FromContext(ctx)
	caller.UserID, caller.Email = a.UserID, a.Email
	ctx, cancel := context.WithTimeout(identity.NewContext(ctx, caller), c.tokenWait)
	defer cancel()
	token, err := c.connections.Token(ctx, Provider)
	var reconnect *connections.ReconnectError
	switch {
	case errors.Is(err, connections.ErrNotConnected):
		return "", fmt.Errorf("token: not connected: %w", ErrBroken)
	case errors.As(err, &reconnect):
		return "", fmt.Errorf("token: needs reconnecting: %w", ErrBroken)
	case err != nil:
		return "", fmt.Errorf("token: no answer to use: %w", ErrUnavailable)
	case !slices.Contains(token.Scopes, scope):
		return "", fmt.Errorf("token: scope not granted: %w", ErrBroken)
	}
	return token.AccessToken, nil
}
