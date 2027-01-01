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
	opPatch  = "events.patch"
	opDelete = "events.delete"
	opSend   = "messages.send"
)

const (
	eventsURL  = CalendarURL + "/calendars/primary/events"
	listFields = "nextPageToken,items(id,status,transparency,start,end,attendees)"
	pageSize   = 250
	// zonesApart is the most that the clocks of two zones differ.
	zonesApart = 26 * time.Hour
	cancelled  = "cancelled"
	confirmed  = "confirmed"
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
		"timeMin":      {from.Add(-zonesApart).UTC().Format(time.RFC3339)},
		"timeMax":      {to.Add(zonesApart).UTC().Format(time.RFC3339)},
		"maxResults":   {strconv.Itoa(pageSize)},
		"maxAttendees": {"1"},
		"fields":       {listFields},
	}
	var busy []Busy
	for range MaxPages {
		next, err := c.page(ctx, token, query, from, to, zone, &busy)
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

// page appends one page's busy times and returns the next page's token. Which
// events overlap is judged here: Google, asked for more, goes by the calendar's
// own zone for an all-day event, and the stand-in lists them all.
func (c *Client) page(ctx context.Context, token string, query url.Values, from, to time.Time, zone *time.Location, busy *[]Busy) (string, error) {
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
		if end.After(from) && start.Before(to) {
			*busy = append(*busy, Busy{ID: event.ID, Start: start, End: end})
		}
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

// event makes a request about one event and reads the event answered into v.
func (c *Client) event(ctx context.Context, token, operation, method, target string, body, v any) error {
	response, err := c.exchange(ctx, token, operation, method, target, body)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return c.refusal(operation, token, response)
	}
	return decode(operation, response.Body, MaxAnswer, v)
}

// Delete takes the event id off the calendar. When tell is true Google tells
// the guest an event inserted by an earlier release has.
func (c *Client) Delete(ctx context.Context, id string, tell bool) error {
	updates := "none"
	if tell {
		updates = "all"
	}
	return c.act(ctx, opDelete, http.MethodDelete, eventURL(id)+"?sendUpdates="+updates, nil, func(status int) bool {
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
