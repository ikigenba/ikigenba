package google

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"
)

// making has Google heed what a request says of a conference and tell nobody.
const making = "?conferenceDataVersion=1&sendUpdates=none"

// conference asks Google to make a Meet link. Google ignores a request with the
// id of the one before it.
type conference struct {
	CreateRequest struct {
		RequestID   string `json:"requestId"`
		SolutionKey struct {
			Type string `json:"type"`
		} `json:"conferenceSolutionKey"`
	} `json:"createRequest"`
}

func conferenceRequest(id string) conference {
	var c conference
	c.CreateRequest.RequestID = id
	c.CreateRequest.SolutionKey.Type = "hangoutsMeet"
	return c
}

// state is what an answer says of an event's Meet link.
type state int

const (
	bare state = iota
	gone
	linked
	pending
	failed
)

// met is an answered event as far as it tells of its Meet link.
type met struct {
	absent         bool
	Status         string `json:"status"`
	HangoutLink    string `json:"hangoutLink"`
	ConferenceData struct {
		EntryPoints []struct {
			Type string `json:"entryPointType"`
			URI  string `json:"uri"`
		} `json:"entryPoints"`
		CreateRequest struct {
			// RequestID may be of any type: one that is no string is as another's.
			RequestID json.RawMessage `json:"requestId"`
			Status    struct {
				Code string `json:"statusCode"`
			} `json:"status"`
		} `json:"createRequest"`
	} `json:"conferenceData"`
}

// link is the event's own Meet link, empty when it has none.
func (m *met) link() string {
	if m.HangoutLink != "" {
		return m.HangoutLink
	}
	for _, entry := range m.ConferenceData.EntryPoints {
		if entry.Type == "video" {
			return entry.URI
		}
	}
	return ""
}

// says judges by the link first, since an event that has one is never asked
// for another.
func (m *met) says() state {
	code := m.ConferenceData.CreateRequest.Status.Code
	switch {
	case m.absent || m.Status == cancelled:
		return gone
	case m.link() != "":
		return linked
	case code == "pending":
		return pending
	case code == "failure":
		return failed
	}
	return bare
}

// made is the number of the request for a link the event id shows, nil when it
// shows none of ours.
func (m *met) made(id string) *big.Int {
	digits, ours := strings.CutPrefix(word(m.ConferenceData.CreateRequest.RequestID), id+"-")
	if !ours || digits == "" || digits[0] == '0' || strings.Trim(digits, "0123456789") != "" {
		return nil
	}
	n, _ := new(big.Int).SetString(digits, 10)
	return n
}

func requestID(id string, n *big.Int) string { return id + "-" + n.String() }

// nextID is the request id to ask with after the failure m shows.
func (m *met) nextID(id string) string {
	n := m.made(id)
	if n == nil {
		n = big.NewInt(1)
	}
	return requestID(id, n.Add(n, big.NewInt(1)))
}

// repeatedID is the request id last used, as far as patched, the id of the
// last patch sent, or m tells it.
func (m *met) repeatedID(id, patched string) string {
	if patched != "" {
		return patched
	}
	if n := m.made(id); n != nil {
		return requestID(id, n)
	}
	return firstID(id)
}

func firstID(id string) string { return id + "-1" }

// Insert puts e on the calendar, with no guest and nobody told, and returns the
// Meet link Google makes for it. An event already there under e's id is an
// earlier attempt that got through, and Insert goes on from it.
func (c *Client) Insert(ctx context.Context, e Event) (link string, err error) {
	limit := c.now().Add(LinkWithin)
	late := func() bool { return !c.now().Before(limit) }
	token, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	operation, looks, makes, patched := opInsert, 0, 0, ""
	last, err := c.add(ctx, token, e)
	for err == nil {
		says := last.says()
		switch says {
		case linked:
			return last.link(), nil
		case gone:
			return "", fmt.Errorf("%s: %w", operation, ErrGone)
		case pending:
			if looks == MaxLooks || late() {
				return "", noLink(operation)
			}
			looks++
			if err := c.wait(ctx); err != nil {
				return "", err
			}
			if late() {
				return "", noLink(operation)
			}
			operation = opGet
			last, err = c.look(ctx, token, e.ID)
		default:
			if makes == MaxMakes || late() {
				return "", noLink(operation)
			}
			makes++
			if says == failed {
				patched = last.nextID(e.ID)
			} else {
				patched = last.repeatedID(e.ID, patched)
			}
			operation = opPatch
			last, err = c.patch(ctx, token, e, patched)
		}
	}
	return "", err
}

func noLink(operation string) error { return fmt.Errorf("%s: %w", operation, ErrNoLink) }

// wait returns after LinkWait, or with an error once ctx is done.
func (c *Client) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
	case <-c.after(LinkWait):
	}
	// Both may have been ready.
	if ctx.Err() != nil {
		return unavailable(opGet, "given up while waiting")
	}
	return nil
}

// add inserts e, or reads the event that is there already.
func (c *Client) add(ctx context.Context, token string, e Event) (*met, error) {
	type at struct {
		DateTime string `json:"dateTime"`
	}
	response, err := c.exchange(ctx, token, opInsert, http.MethodPost, eventsURL+making, struct {
		ID             string     `json:"id"`
		Summary        string     `json:"summary"`
		Description    string     `json:"description"`
		Start          at         `json:"start"`
		End            at         `json:"end"`
		ConferenceData conference `json:"conferenceData"`
	}{
		ID: e.ID, Summary: e.Summary, Description: e.Description,
		Start:          at{e.Start.UTC().Format(time.RFC3339)},
		End:            at{e.End.UTC().Format(time.RFC3339)},
		ConferenceData: conferenceRequest(firstID(e.ID)),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
		event := new(met)
		return event, decode(opInsert, response.Body, MaxAnswer, event)
	case http.StatusConflict:
		return c.look(ctx, token, e.ID)
	}
	return nil, c.refusal(opInsert, token, response)
}

// look reads the event id again.
func (c *Client) look(ctx context.Context, token, id string) (*met, error) {
	event := new(met)
	there, err := c.get(ctx, token, id, event)
	event.absent = !there
	return event, err
}

// patch asks for a link under request, and takes the standing link of an
// earlier release out of the event's text and place. It leaves the title and
// the times, which the owner may have changed.
func (c *Client) patch(ctx context.Context, token string, e Event, request string) (*met, error) {
	event := new(met)
	there, err := c.event(ctx, token, opPatch, http.MethodPatch, eventURL(e.ID)+making, struct {
		Description    string     `json:"description"`
		Location       *string    `json:"location"`
		ConferenceData conference `json:"conferenceData"`
	}{Description: e.Description, ConferenceData: conferenceRequest(request)}, event)
	event.absent = !there
	return event, err
}
