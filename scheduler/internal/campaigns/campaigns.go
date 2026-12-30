// Package campaigns is the client of campaigns' two calls about tracking codes:
// one tells it what became of a call, the other asks what codes stand for.
package campaigns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

const (
	// TellWithin is how long a Tell waits for its answer.
	TellWithin = 10 * time.Second
	// FindWithin is how long a Find waits for all of its answers.
	FindWithin = 2 * time.Second
	// MaxCodes is how many codes one request asks about.
	MaxCodes = 100
	// MaxAnswer bounds the body of an answer.
	MaxAnswer = 1 << 20
)

// ErrUnavailable says that campaigns gave no usable answer.
var ErrUnavailable = errors.New("campaigns: unavailable")

// name is campaigns' name in the services file.
const name = "campaigns"

// Config is what a client works with. After is the timer of the waits for an
// answer.
type Config struct {
	ServicesPath string
	Telemetry    *telemetry.Writer
	After        func(d time.Duration) <-chan time.Time
}

// Client asks campaigns over its socket. It is safe for concurrent use.
type Client struct{ cfg Config }

// Tracking is what campaigns says a code stands for.
type Tracking struct{ ID, Candidate, Label string }

// New returns a client that reads the services file at each use.
func New(cfg Config) *Client { return &Client{cfg: cfg} }

// telling is the body that tells of a call.
type telling struct {
	Call      string  `json:"call"`
	Code      string  `json:"code"`
	Start     string  `json:"start"`
	Confirmed string  `json:"confirmed"`
	Cancelled *string `json:"cancelled"`
}

// Tell tells campaigns the whole of t and returns whether it knows the code.
func (c *Client) Tell(ctx context.Context, t store.Telling) (known bool, err error) {
	body := telling{Call: t.Booking, Code: t.Code, Start: spell(t.Start), Confirmed: spell(t.Confirmed)}
	if !t.Cancelled.IsZero() {
		cancelled := spell(t.Cancelled)
		body.Cancelled = &cancelled
	}
	err = c.talk(ctx, TellWithin, func(ask asker) error {
		answer, err := ask("/calls", body)
		if err != nil {
			return err
		}
		switch string(answer["known"]) {
		case "true":
			known = true
		case "false":
		default:
			return errors.New("the answer does not say whether the code is known")
		}
		return nil
	})
	return known && err == nil, err
}

func spell(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Find returns what those of codes stand for that campaigns knows, by code.
func (c *Client) Find(ctx context.Context, codes []string) (map[string]Tracking, error) {
	codes = slices.Clone(codes)
	slices.Sort(codes)
	codes = slices.Compact(codes)
	if len(codes) > 0 && codes[0] == "" {
		codes = codes[1:]
	}
	found := map[string]Tracking{}
	if len(codes) == 0 {
		return found, nil
	}
	err := c.talk(ctx, FindWithin, func(ask asker) error {
		for some := range slices.Chunk(codes, MaxCodes) {
			answer, err := ask("/tracking", map[string][]string{"codes": some})
			if err != nil {
				return err
			}
			if err := read(answer["tracking"], codes, found); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

// read adds to found what the array raw says of the sorted codes.
func read(raw json.RawMessage, codes []string, found map[string]Tracking) error {
	var all []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return err
	}
	if all == nil {
		return errors.New("the answer has no list")
	}
	for _, one := range all {
		code, t := text(one["code"]), Tracking{ID: text(one["id"]), Candidate: text(one["candidate"]), Label: text(one["label"])}
		if code == "" || t.ID == "" {
			return errors.New("the answer has a tracking without a code or an id")
		}
		if _, asked := slices.BinarySearch(codes, code); asked {
			found[code] = t
		}
	}
	return nil
}

// text is the string raw is, or empty when it is anything else.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// asker sends one request and returns the members of its answer.
type asker func(path string, body any) (map[string]json.RawMessage, error)

// talk has fn ask campaigns, all of it within one wait. Whatever goes wrong is
// ErrUnavailable. Nothing of it runs or stays connected once it returns.
func (c *Client) talk(ctx context.Context, within time.Duration, fn func(ask asker) error) error {
	list, err := services.Read(c.cfg.ServicesPath)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	service, ok := list.Find(name)
	if !ok || service.Socket == "" {
		return fmt.Errorf("%w: not on this host", ErrUnavailable)
	}

	ctx, cancel := context.WithCancel(ctx)
	late := c.cfg.After(within)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-late:
			cancel()
		case <-ctx.Done():
		}
	}()
	defer func() {
		cancel()
		<-watched
	}()

	transport := telemetry.SocketTransport(service.Socket)
	transport.DisableKeepAlives = true
	client := telemetry.SiblingClient(c.cfg.Telemetry, name, transport)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	err = fn(func(path string, body any) (map[string]json.RawMessage, error) { return ask(ctx, client, path, body) })
	if err == nil {
		// An answer read whole after the wait ended is too late all the same.
		err = ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func ask(ctx context.Context, client *http.Client, path string, body any) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+name+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", response.StatusCode)
	}
	raw, err = io.ReadAll(io.LimitReader(response.Body, MaxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxAnswer {
		return nil, errors.New("the answer is too long")
	}
	var answer map[string]json.RawMessage
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, err
	}
	return answer, nil // null has no member that is asked for
}
