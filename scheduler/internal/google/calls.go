package google

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// The operations, as Google's documentation names them.
const (
	opList   = "events.list"
	opGet    = "events.get"
	opInsert = "events.insert"
	opDelete = "events.delete"
	opSend   = "messages.send"
)

const (
	eventsURL  = CalendarURL + "/calendars/primary/events"
	listFields = "nextPageToken,items(id,status,transparency,start,end,attendees)"
	pageSize   = 250
	cancelled  = "cancelled"
)

type moment struct {
	Date     string `json:"date"`
	DateTime string `json:"dateTime"`
}

type listed struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	Transparency string `json:"transparency"`
	Start        moment `json:"start"`
	End          moment `json:"end"`
	Attendees    []struct {
		Self           bool   `json:"self"`
		ResponseStatus string `json:"responseStatus"`
	} `json:"attendees"`
}

// Busy lists what takes time away between from and to, all-day events running
// from midnight to midnight in zone.
func (c *Client) Busy(ctx context.Context, from, to time.Time, zone *time.Location) ([]Busy, error) {
	token, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"singleEvents": {"true"},
		"timeMin":      {from.UTC().Format(time.RFC3339)},
		"timeMax":      {to.UTC().Format(time.RFC3339)},
		"maxResults":   {strconv.Itoa(pageSize)},
		"maxAttendees": {"1"},
		"fields":       {listFields},
	}
	var busy []Busy
	for range MaxPages {
		next, err := c.page(ctx, token, query, zone, &busy)
		if err != nil {
			return nil, err
		}
		if next == "" {
			return busy, nil
		}
		query.Set("pageToken", next)
	}
	return nil, unavailable(opList, "too many pages")
}

// page appends one page's busy times and returns the next page's token.
func (c *Client) page(ctx context.Context, token string, query url.Values, zone *time.Location, busy *[]Busy) (string, error) {
	response, err := c.exchange(ctx, token, opList, http.MethodGet, eventsURL+"?"+query.Encode(), nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", c.refusal(opList, token, response)
	}
	var answer struct {
		NextPageToken string   `json:"nextPageToken"`
		Items         []listed `json:"items"`
	}
	if err := decode(opList, response.Body, MaxPage, &answer); err != nil {
		return "", err
	}
	for _, event := range answer.Items {
		if event.free() {
			continue
		}
		start, end, err := event.span(zone)
		if err != nil {
			return "", unavailable(opList, "unreadable answer")
		}
		*busy = append(*busy, Busy{ID: event.ID, Start: start, End: end})
	}
	return answer.NextPageToken, nil
}

func (l listed) free() bool {
	if l.Status == cancelled || l.Transparency == "transparent" {
		return true
	}
	for _, attendee := range l.Attendees {
		if attendee.Self && attendee.ResponseStatus == "declined" {
			return true
		}
	}
	return false
}

func (l listed) span(zone *time.Location) (start, end time.Time, err error) {
	if (l.Start.DateTime == "") != (l.End.DateTime == "") {
		return start, end, errors.New("google: an event with one time and one date")
	}
	start, err = l.Start.in(zone)
	if err == nil {
		end, err = l.End.in(zone)
	}
	return start, end, err
}

// in is the time m names, a date being midnight of it in zone.
func (m moment) in(zone *time.Location) (time.Time, error) {
	if m.DateTime != "" {
		return time.Parse(time.RFC3339, m.DateTime)
	}
	return time.ParseInLocation(time.DateOnly, m.Date, zone)
}

// Stands reports whether the event id is still on the calendar and, when it
// is, its start, an all-day event's being midnight in zone.
func (c *Client) Stands(ctx context.Context, id string, zone *time.Location) (start time.Time, stands bool, err error) {
	token, err := c.token(ctx)
	if err != nil {
		return time.Time{}, false, err
	}
	var event struct {
		Status string `json:"status"`
		Start  moment `json:"start"`
	}
	there, err := c.get(ctx, token, id, &event)
	if err != nil || !there || event.Status == cancelled {
		return time.Time{}, false, err
	}
	start, err = event.Start.in(zone)
	if err != nil {
		return time.Time{}, false, unavailable(opGet, "unreadable answer")
	}
	return start, true, nil
}

// get reads the event id into v and reports whether there is one, which may be
// a cancelled one.
func (c *Client) get(ctx context.Context, token, id string, v any) (there bool, err error) {
	response, err := c.exchange(ctx, token, opGet, http.MethodGet, eventURL(id), nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusNotFound, http.StatusGone:
		return false, nil
	case http.StatusOK:
		err = decode(opGet, response.Body, MaxAnswer, v)
		return err == nil, err
	}
	return false, c.refusal(opGet, token, response)
}

// met is an event as far as it tells of its Meet link.
type met struct {
	Status         string `json:"status"`
	HangoutLink    string `json:"hangoutLink"`
	ConferenceData struct {
		EntryPoints []struct {
			Type string `json:"entryPointType"`
			URI  string `json:"uri"`
		} `json:"entryPoints"`
		CreateRequest struct {
			Status struct {
				Code string `json:"statusCode"`
			} `json:"status"`
		} `json:"createRequest"`
	} `json:"conferenceData"`
}

// link is the event's own Meet link, empty when it has none.
func (m met) link() string {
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

// ownLink returns the Meet link the event id has of its own, empty when it has
// none or is gone. One Google is still making is no answer yet.
func (c *Client) ownLink(ctx context.Context, token, id string) (string, error) {
	var event met
	there, err := c.get(ctx, token, id, &event)
	if err != nil || !there || event.Status == cancelled {
		return "", err
	}
	link := event.link()
	if link == "" && event.ConferenceData.CreateRequest.Status.Code == "pending" {
		return "", unavailable(opGet, "conference still pending")
	}
	return link, nil
}

// Insert puts e on the calendar, with no guest, no conference and nobody told.
// An event already there under e's id is an earlier attempt that succeeded, and
// link is the Meet link that one has of its own, empty when it has none.
func (c *Client) Insert(ctx context.Context, e Event) (link string, err error) {
	token, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	type at struct {
		DateTime string `json:"dateTime"`
	}
	body := struct {
		ID          string `json:"id"`
		Summary     string `json:"summary"`
		Description string `json:"description"`
		Location    string `json:"location"`
		Start       at     `json:"start"`
		End         at     `json:"end"`
	}{
		ID: e.ID, Summary: e.Summary, Description: e.Description, Location: e.Location,
		Start: at{e.Start.UTC().Format(time.RFC3339)},
		End:   at{e.End.UTC().Format(time.RFC3339)},
	}
	response, err := c.exchange(ctx, token, opInsert, http.MethodPost, eventsURL+"?sendUpdates=none", body)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
		return "", nil
	case http.StatusConflict:
		return c.ownLink(ctx, token, e.ID)
	}
	return "", c.refusal(opInsert, token, response)
}

// Delete takes the event id off the calendar and has Google tell the guest an
// event inserted by an earlier release has.
func (c *Client) Delete(ctx context.Context, id string) error {
	return c.act(ctx, opDelete, http.MethodDelete, eventURL(id)+"?sendUpdates=all", nil, func(status int) bool {
		return status >= 200 && status <= 299 || status == http.StatusNotFound || status == http.StatusGone
	})
}

// Send sends raw, a whole message, from the account's mailbox.
func (c *Client) Send(ctx context.Context, raw []byte) error {
	body := struct {
		Raw string `json:"raw"`
	}{base64.URLEncoding.EncodeToString(raw)}
	return c.act(ctx, opSend, http.MethodPost, GmailURL+"/users/me/messages/send", body, func(status int) bool {
		return status == http.StatusOK
	})
}

// act makes a call whose answer is its status alone, done telling the ones
// that mean it succeeded.
func (c *Client) act(ctx context.Context, operation, method, target string, body any, done func(status int) bool) error {
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	response, err := c.exchange(ctx, token, operation, method, target, body)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if done(response.StatusCode) {
		return nil
	}
	return c.refusal(operation, token, response)
}

// exchange sends one request to Calendar or Gmail.
func (c *Client) exchange(ctx context.Context, token, operation, method, target string, body any) (*http.Response, error) {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, unavailable(operation, "request not built")
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, unavailable(operation, "request not built")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return c.send(ctx, operation, request)
}

func eventURL(id string) string { return eventsURL + "/" + url.PathEscape(id) }

// decode reads one JSON object of at most limit bytes into v.
func decode(operation string, body io.Reader, limit int64, v any) error {
	data, err := read(operation, body, limit)
	if err != nil {
		return err
	}
	// JSON's null would otherwise decode as an empty answer.
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) || json.Unmarshal(data, v) != nil {
		return unavailable(operation, "unreadable answer")
	}
	return nil
}
