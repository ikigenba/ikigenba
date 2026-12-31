// Package email writes a campaign email and hands it to Google, as the account
// the settings name.
package email

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// AccessURL is where a token is asked for.
	AccessURL = "https://oauth2.googleapis.com/token"
	// SendURL is where an email is handed over.
	SendURL = "https://gmail.googleapis.com/gmail/v1/users/me/messages/send"
	// Scope can send mail and read none.
	Scope = "https://www.googleapis.com/auth/gmail.send"
	// Timeout is the longest one request takes, its answer included.
	Timeout = 10 * time.Second

	maxAnswer = 64 << 10
)

// What became of an email that is not known to be sent.
var (
	// ErrDenied means Google does not let campaigns send.
	ErrDenied = errors.New("email: google denies access")
	// ErrRefused means Google refused this one email.
	ErrRefused = errors.New("email: google refused the email")
	// ErrUnavailable means the email was not sent, for a reason that may pass.
	ErrUnavailable = errors.New("email: google unavailable")
	// ErrMaybeSent means nobody knows whether Google took the email.
	ErrMaybeSent = errors.New("email: the email may have been sent")
)

// Config supplies the sender's dependencies. Without HTTP or a valid Key every
// send fails.
type Config struct {
	HTTP                     *http.Client
	Key, Account, Name, Page string
	Now                      func() time.Time
}

// Message is one email as an agent gave it.
type Message struct{ To, Subject, Body string }

// Sender sends campaign emails.
type Sender struct{ cfg Config }

// New builds a sender without contacting anything.
func New(cfg Config) *Sender { return &Sender{cfg: cfg} }

// Send sends one email. Its errors never quote the key, the token, or what
// Google or the transport said, which may repeat them.
func (s *Sender) Send(ctx context.Context, m Message) error {
	k, ok := parseKey(s.cfg.Key)
	if !ok {
		return fmt.Errorf("no valid key: %w", ErrDenied)
	}
	if s.cfg.HTTP == nil {
		return fmt.Errorf("no client: %w", ErrUnavailable)
	}
	now := s.cfg.Now()
	message, err := s.compose(m, now)
	if err != nil {
		return fmt.Errorf("message not written: %w", ErrUnavailable)
	}
	token, err := s.token(ctx, k, now)
	if err != nil {
		return err
	}
	return s.post(ctx, token, message)
}

// token asks for a token by Google's flow for a service account.
func (s *Sender) token(ctx context.Context, k key, now time.Time) (string, error) {
	statement, err := k.statement(s.cfg.Account, now)
	if err != nil {
		return "", fmt.Errorf("token: statement not signed: %w", ErrUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {statement}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, AccessURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("token: request not built: %w", ErrUnavailable)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.ask(req)
	if err != nil {
		return "", fmt.Errorf("token: no answer: %w", ErrUnavailable)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		kind := ErrUnavailable
		if final(res.StatusCode) {
			kind = ErrDenied
		}
		return "", fmt.Errorf("token: status %d: %w", res.StatusCode, kind)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	var answer struct {
		Token string `json:"access_token"`
	}
	// A token no header can carry would fail the send as if it had no answer.
	if err != nil || json.Unmarshal(data, &answer) != nil || answer.Token == "" || strings.ContainsFunc(answer.Token, invisible) {
		return "", fmt.Errorf("token: unreadable answer: %w", ErrUnavailable)
	}
	return answer.Token, nil
}

// post hands the message to Google.
func (s *Sender) post(ctx context.Context, token string, message []byte) error {
	body, err := json.Marshal(struct {
		Raw string `json:"raw"`
	}{base64.URLEncoding.EncodeToString(message)})
	if err != nil {
		return fmt.Errorf("send: request not built: %w", ErrUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var asked, got atomic.Bool
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { asked.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { got.Store(true) },
	})
	req, err := http.NewRequestWithContext(traced, http.MethodPost, SendURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("send: request not built: %w", ErrUnavailable)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if ctx.Err() != nil {
		return fmt.Errorf("send: given up: %w", ErrUnavailable)
	}
	res, err := s.ask(req)
	if err != nil {
		if !got.Load() && (asked.Load() || undialled(err)) {
			return fmt.Errorf("send: no connection: %w", ErrUnavailable)
		}
		return fmt.Errorf("send: no answer: %w", ErrMaybeSent)
	}
	defer func() { _ = res.Body.Close() }()
	var kind error
	switch status := res.StatusCode; {
	case status == http.StatusOK:
		return nil
	case status == http.StatusBadGateway || status == http.StatusGatewayTimeout:
		kind = ErrMaybeSent
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		kind = ErrDenied
	case final(status):
		kind = ErrRefused
	default:
		kind = ErrUnavailable
	}
	return fmt.Errorf("send: status %d: %w", res.StatusCode, kind)
}

// ask makes one request. It goes to the transport itself, so that no redirect,
// cookie jar or timeout of the client's has a part in it.
func (s *Sender) ask(req *http.Request) (*http.Response, error) {
	transport := s.cfg.HTTP.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	// A connection left from an earlier email may be dead, and an email lost on
	// it would count as one that may have gone.
	req.Close = true
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, errors.New("email: no answer")
	}
	if res.Body == nil {
		res.Body = http.NoBody
	}
	return res, nil
}

// final reports whether a status refuses the request for good.
func final(status int) bool {
	return status >= 400 && status <= 499 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// undialled reports whether err is the failure to make a connection.
func undialled(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

func invisible(r rune) bool { return r <= ' ' || r > '~' }
