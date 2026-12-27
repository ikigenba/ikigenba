package google

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	opToken = "token"
	// lifetime is the longest a statement or a token lasts, in seconds.
	lifetime = 3600
)

// tokens keeps the token in use and is safe for concurrent use.
type tokens struct {
	mu        sync.Mutex
	value     string
	end       time.Time
	refused   string // the last token Google refused
	refusedAt int    // how many it had refused then
	refusals  int
}

// good returns the token still good at now, or an empty one, and the count of
// refusals so far.
func (t *tokens) good(now time.Time) (value string, refusals int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if now.Before(t.end) {
		value = t.value
	}
	return value, t.refusals
}

// keep holds a token asked for when there had been since refusals, unless the
// one held lasts longer or Google has refused this one meanwhile.
func (t *tokens) keep(value string, end time.Time, since int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if value == t.refused && t.refusedAt > since || !end.After(t.end) {
		return
	}
	t.value, t.end = value, end
}

// drop throws away the token Google refused, and no other.
func (t *tokens) drop(value string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refusals++
	t.refused, t.refusedAt = value, t.refusals
	if t.value == value {
		t.value, t.end = "", time.Time{}
	}
}

// token returns the good token held, or asks for one.
func (c *Client) token(ctx context.Context) (string, error) {
	asked := c.now()
	held, refusals := c.tokens.good(asked)
	if held != "" {
		return held, nil
	}
	assertion, err := c.assertion(asked)
	if err != nil {
		return "", unavailable(opToken, "statement not signed")
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, AccessURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", unavailable(opToken, "request not built")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := c.send(ctx, opToken, request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	status := response.StatusCode
	switch {
	case status == http.StatusOK:
	case passing(status):
		return "", statusError(opToken, status, ErrUnavailable)
	default:
		answer := said(response.Body)
		return "", denied(opToken, status, word(answer["error"]), word(answer["error_description"]), assertion)
	}
	data, err := read(opToken, response.Body, MaxAnswer)
	if err != nil {
		return "", err
	}
	answer := members(data)
	value := word(answer["access_token"])
	lasts, ok := seconds(answer["expires_in"])
	if value == "" || !ok {
		return "", unavailable(opToken, "unreadable answer")
	}
	c.tokens.keep(value, asked.Add(lasts-Lead), refusals)
	return value, nil
}

// seconds reads a whole number above 0, and takes one above lifetime for that.
func seconds(raw json.RawMessage) (time.Duration, bool) {
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) || n <= 0 || n != math.Trunc(n) {
		return 0, false
	}
	return time.Duration(min(n, lifetime)) * time.Second, true
}

// assertion is the signed statement: who signs, for whom, and for what.
func (c *Client) assertion(now time.Time) (string, error) {
	issued := now.Add(-Skew).Unix()
	header, err := part(struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
		KeyID     string `json:"kid"`
	}{"RS256", "JWT", c.key.ID})
	if err != nil {
		return "", err
	}
	claims, err := part(struct {
		Issuer   string `json:"iss"`
		Subject  string `json:"sub"`
		Scope    string `json:"scope"`
		Audience string `json:"aud"`
		Issued   int64  `json:"iat"`
		Expires  int64  `json:"exp"`
	}{c.key.Email, c.account, CalendarScope + " " + MailScope, AccessURL, issued, issued + lifetime})
	if err != nil {
		return "", err
	}
	statement := header + "." + claims
	digest := sha256.Sum256([]byte(statement))
	signature, err := rsa.SignPKCS1v15(nil, c.key.Private, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return statement + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func part(v any) (string, error) {
	data, err := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(data), err
}
