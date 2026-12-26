package google

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

const called = "google.called"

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
func (c *Client) Busy(ctx context.Context, a Account, from, to time.Time, zone *time.Location) ([]Busy, error) {
	token, err := c.token(ctx, a, CalendarScope)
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
	return nil, fmt.Errorf("%s: too many pages: %w", opList, ErrUnavailable)
}

// page appends one page's busy times and returns the next page's token.
func (c *Client) page(ctx context.Context, token string, query url.Values, zone *time.Location, busy *[]Busy) (string, error) {
	response, err := c.exchange(ctx, token, opList, http.MethodGet, eventsURL+"?"+query.Encode(), nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", statusError(opList, response.StatusCode)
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
			return "", unreadable(opList)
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
	if l.Start.DateTime != "" || l.End.DateTime != "" {
		start, err = time.Parse(time.RFC3339, l.Start.DateTime)
		if err == nil {
			end, err = time.Parse(time.RFC3339, l.End.DateTime)
		}
		return start, end, err
	}
	start, err = time.ParseInLocation(time.DateOnly, l.Start.Date, zone)
	if err == nil {
		end, err = time.ParseInLocation(time.DateOnly, l.End.Date, zone)
	}
	return start, end, err
}

// Stands reports whether the event id is still on the calendar.
func (c *Client) Stands(ctx context.Context, a Account, id string) (bool, error) {
	token, err := c.token(ctx, a, CalendarScope)
	if err != nil {
		return false, err
	}
	response, err := c.exchange(ctx, token, opGet, http.MethodGet, eventURL(id), nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusNotFound, http.StatusGone:
		return false, nil
	case http.StatusOK:
	default:
		return false, statusError(opGet, response.StatusCode)
	}
	var answer struct {
		Status string `json:"status"`
	}
	if err := decode(opGet, response.Body, MaxAnswer, &answer); err != nil {
		return false, err
	}
	return answer.Status != cancelled, nil
}

// Insert puts e on the calendar and has Google invite its guest. An event
// already there under e's id is an earlier attempt that succeeded.
func (c *Client) Insert(ctx context.Context, a Account, e Event) error {
	type at struct {
		DateTime string `json:"dateTime"`
	}
	type guest struct {
		Email       string `json:"email"`
		DisplayName string `json:"displayName"`
	}
	body := struct {
		ID          string  `json:"id"`
		Summary     string  `json:"summary"`
		Description string  `json:"description"`
		Location    string  `json:"location"`
		Start       at      `json:"start"`
		End         at      `json:"end"`
		Attendees   []guest `json:"attendees"`
	}{
		ID: e.ID, Summary: e.Summary, Description: e.Description, Location: e.Location,
		Start:     at{e.Start.UTC().Format(time.RFC3339)},
		End:       at{e.End.UTC().Format(time.RFC3339)},
		Attendees: []guest{{Email: e.GuestEmail, DisplayName: e.GuestName}},
	}
	status, err := c.act(ctx, a, CalendarScope, opInsert, http.MethodPost, eventsURL+"?sendUpdates=all", body)
	if err != nil || status == http.StatusOK || status == http.StatusConflict {
		return err
	}
	return statusError(opInsert, status)
}

// Delete takes the event id off the calendar and has Google tell its guest.
func (c *Client) Delete(ctx context.Context, a Account, id string) error {
	status, err := c.act(ctx, a, CalendarScope, opDelete, http.MethodDelete, eventURL(id)+"?sendUpdates=all", nil)
	if err != nil || status >= 200 && status <= 299 || status == http.StatusNotFound || status == http.StatusGone {
		return err
	}
	return statusError(opDelete, status)
}

// Send sends raw, a whole message, from a's mailbox.
func (c *Client) Send(ctx context.Context, a Account, raw []byte) error {
	body := struct {
		Raw string `json:"raw"`
	}{base64.URLEncoding.EncodeToString(raw)}
	status, err := c.act(ctx, a, MailScope, opSend, http.MethodPost, GmailURL+"/users/me/messages/send", body)
	if err != nil || status == http.StatusOK {
		return err
	}
	return statusError(opSend, status)
}

// act makes a call whose answer is its status alone.
func (c *Client) act(ctx context.Context, a Account, scope, operation, method, target string, body any) (int, error) {
	token, err := c.token(ctx, a, scope)
	if err != nil {
		return 0, err
	}
	response, err := c.exchange(ctx, token, operation, method, target, body)
	if err != nil {
		return 0, err
	}
	_ = response.Body.Close()
	return response.StatusCode, nil
}

// exchange sends one request and records it. Its error never wraps the
// transport's, which quotes the address asked.
func (c *Client) exchange(ctx context.Context, token, operation, method, target string, body any) (*http.Response, error) {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("%s: request not built: %w", operation, ErrUnavailable)
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, fmt.Errorf("%s: request not built: %w", operation, ErrUnavailable)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	start := c.telemetry.Now()
	response, err := c.http.Do(request)
	elapsed := max(c.telemetry.Now().Sub(start).Microseconds(), 0)
	status := 0
	if err == nil {
		status = response.StatusCode
	}
	c.telemetry.Emit(ctx, called, telemetry.Attrs{"operation": operation, "status": int64(status), "duration_us": elapsed})
	if err != nil {
		return nil, fmt.Errorf("%s: no answer: %w", operation, ErrUnavailable)
	}
	return response, nil
}

func eventURL(id string) string { return eventsURL + "/" + url.PathEscape(id) }

func statusError(operation string, status int) error {
	kind := ErrUnavailable
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		kind = ErrBroken
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests:
	case status >= 400 && status <= 499:
		kind = ErrRefused
	}
	return fmt.Errorf("%s: status %d: %w", operation, status, kind)
}

func unreadable(operation string) error {
	return fmt.Errorf("%s: unreadable answer: %w", operation, ErrUnavailable)
}

// decode reads one JSON object of at most limit bytes into v.
func decode(operation string, body io.Reader, limit int64, v any) error {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return unreadable(operation)
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("%s: answer too long: %w", operation, ErrUnavailable)
	}
	if err := object(data, v); err != nil {
		return unreadable(operation)
	}
	return nil
}

// object refuses JSON's null, which would otherwise decode as an empty answer.
func object(data []byte, v any) error {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("not an object")
	}
	return json.Unmarshal(data, v)
}
