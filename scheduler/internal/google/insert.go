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

const (
	// making has Google heed what a request says of a conference and tell nobody.
	making = "?conferenceDataVersion=1&sendUpdates=none"
	// quietly has Google tell nobody.
	quietly = "?sendUpdates=none"
)

// instant is the start or the end of a call as Google takes it.
type instant struct {
	DateTime string `json:"dateTime"`
}

func instantOf(t time.Time) instant { return instant{t.UTC().Format(time.RFC3339)} }

// dateless is an instant that takes the place of an all-day event's date, which
// a patch leaves as it is unless told otherwise.
type dateless struct {
	Date *string `json:"date"`
	instant
}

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
	case m.Status == cancelled:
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

// newID is a request id for the event m shows that no request before had,
// whether or not m tells of the last one: the time makes it new.
func (m *met) newID(id string, now time.Time) string {
	n := big.NewInt(now.UnixMilli())
	if last := m.made(id); last != nil && last.Cmp(n) >= 0 {
		n = last.Add(last, big.NewInt(1))
	}
	return requestID(id, n)
}

func firstID(id string) string { return id + "-1" }

// Insert puts e on the calendar, with no guest and nobody told, and returns the
// Meet link Google makes for it. An event already there under e's id is an
// earlier attempt that got through, and Insert goes on from it. One that was
// deleted is brought back as e says, with the link it had.
func (c *Client) Insert(ctx context.Context, e Event) (link string, err error) {
	limit := c.now().Add(LinkWithin)
	late := func() bool { return !c.now().Before(limit) }
	token, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	operation, looks, makes, patched := opInsert, 0, 0, ""
	restored := false
	// fresh is the request id an event brought back without a link needs next.
	fresh := ""
	last, err := c.add(ctx, token, e)
	for err == nil {
		says := last.says()
		switch {
		case says == linked:
			return last.link(), nil
		case says == gone && restored:
			// Somebody keeps deleting it, which could go on for ever.
			return "", noLink(operation)
		case says == gone:
			restored = true
			fresh = last.newID(e.ID, c.now())
			operation = opPatch
			had := last.link()
			last, err = c.put(ctx, token, e)
			// It keeps the link it had, also when the answer does not show it.
			if last.link() == "" {
				last.HangoutLink = had
			}
		case says == pending && fresh == "":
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
			switch {
			case fresh != "":
				patched, fresh = fresh, ""
			case says == failed:
				patched = last.nextID(e.ID)
			default:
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
	response, err := c.exchange(ctx, token, opInsert, http.MethodPost, eventsURL+making, struct {
		ID             string     `json:"id"`
		Summary        string     `json:"summary"`
		Description    string     `json:"description"`
		Start          instant    `json:"start"`
		End            instant    `json:"end"`
		ConferenceData conference `json:"conferenceData"`
	}{
		ID: e.ID, Summary: e.Summary, Description: e.Description,
		Start:          instantOf(e.Start),
		End:            instantOf(e.End),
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
	return event, c.event(ctx, token, opGet, http.MethodGet, eventURL(id), nil, event)
}

// Put gives the event of e's id the title, the text and the times of e, and
// brings it back if it was deleted. Its link stays and nobody is told.
func (c *Client) Put(ctx context.Context, e Event) error {
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	_, err = c.put(ctx, token, e)
	return err
}

func (c *Client) put(ctx context.Context, token string, e Event) (*met, error) {
	event := new(met)
	return event, c.event(ctx, token, opPatch, http.MethodPatch, eventURL(e.ID)+quietly, struct {
		Status      string   `json:"status"`
		Summary     string   `json:"summary"`
		Description string   `json:"description"`
		Start       dateless `json:"start"`
		End         dateless `json:"end"`
	}{
		Status: confirmed, Summary: e.Summary, Description: e.Description,
		Start: dateless{instant: instantOf(e.Start)}, End: dateless{instant: instantOf(e.End)},
	}, event)
}

// patch asks for a link under request, and takes the standing link of an
// earlier release out of the event's text and place. It leaves the title and
// the times, which the owner may have changed.
func (c *Client) patch(ctx context.Context, token string, e Event, request string) (*met, error) {
	event := new(met)
	return event, c.event(ctx, token, opPatch, http.MethodPatch, eventURL(e.ID)+making, struct {
		Description    string     `json:"description"`
		Location       *string    `json:"location"`
		ConferenceData conference `json:"conferenceData"`
	}{Description: e.Description, ConferenceData: conferenceRequest(request)}, event)
}
