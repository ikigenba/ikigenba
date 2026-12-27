// Package mails writes the emails and the words of both calendars, the owner's
// and the visitor's own.
package mails

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"text/template"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// ErrNoAddress is returned for an email that needs scheduler's own address when it is not known.
var ErrNoAddress = errors.New("scheduler's own address is not known")

// boundary parts a message's two bodies. A quoted-printable body never holds
// "=_", so no text can end its part early.
const boundary = "=_ikigenba_scheduler"

const missing = "missingkey=error"

var (
	texts = template.Must(template.New("").Option(missing).ParseFS(scheduler.Assets(), "email-*.txt", "event.txt", "entry.txt"))
	pages = htmltemplate.Must(htmltemplate.New("").Option(missing).ParseFS(scheduler.Assets(), "email-*.html"))
)

// Config is what an email needs besides its booking. Base is scheduler's own
// public address, empty when it is not known.
type Config struct {
	Settings settings.Settings
	Base     string
}

// zone returns the zone a booking was made in. The pages accept only zones
// that load; UTC stands in for one that no longer does.
func zone(b store.Booking) *time.Location {
	if l, ok := when.Zone(b.Zone); ok {
		return l
	}
	return time.UTC
}

// Wanted reports whether an email of this kind still has a point at now.
func Wanted(kind string, b store.Booking, now time.Time) bool {
	if !b.Start.After(now) {
		return false
	}
	switch kind {
	case store.MailConfirm:
		return b.State == store.Held
	case store.MailAlready:
		return b.State == store.Held || b.State == store.Scheduled
	case store.MailScheduled:
		return b.State == store.Scheduled
	case store.MailReminder:
		return b.State == store.Scheduled && when.Tomorrow(b.Start, now, zone(b))
	case store.MailOwnerScheduled:
		return b.State == store.Scheduled || b.State == store.Cancelled
	case store.MailOwnerMoved:
		return b.State == store.Scheduled && !b.Moved.IsZero()
	case store.MailCancelled, store.MailOwnerCancelled:
		return b.State == store.Cancelled
	}
	return false
}

// Event returns the title and the description of a booking's event on the
// owner's calendar.
func Event(s settings.Settings, b store.Booking) (title, description string) {
	data := map[string]any{
		"Name":    b.Name,
		"Email":   b.Email,
		"Phone":   b.Phone,
		"Note":    b.Note,
		"MeetURL": s.MeetURL,
	}
	return words("event-title", data), words("event", data)
}

// Entry returns a booking as an entry for the visitor's own calendar.
func Entry(s settings.Settings, b store.Booking) entry.Entry {
	data := map[string]any{
		"Owner":   s.Owner(),
		"When":    when.At(b.Start, zone(b)),
		"MeetURL": s.MeetURL,
	}
	return entry.Entry{
		UID:         b.ID,
		Title:       words("entry-title", data),
		Location:    words("entry-location", data),
		Description: words("entry", data),
		Start:       b.Start,
		End:         b.Start.Add(time.Hour),
	}
}

// words gives what a calendar's template says of data. The templates are built
// in, so one that does not fit its data is a fault in the program.
func words(name string, data map[string]any) string {
	var b strings.Builder
	if err := texts.ExecuteTemplate(&b, name, data); err != nil {
		panic(err)
	}
	return b.String()
}

// Build writes one email as the message to send.
func Build(cfg Config, kind string, b store.Booking, now time.Time) ([]byte, error) {
	var toName, to string
	var data map[string]any
	switch kind {
	case store.MailConfirm, store.MailAlready, store.MailScheduled, store.MailReminder, store.MailCancelled:
		if cfg.Base == "" {
			return nil, ErrNoAddress
		}
		toName, to, data = b.Name, b.Email, visitorData(cfg, kind, b, now)
	case store.MailOwnerScheduled, store.MailOwnerMoved, store.MailOwnerCancelled:
		to, data = cfg.Settings.OwnerEmail, ownerData(cfg, kind, b)
	default:
		return nil, fmt.Errorf("no email is called %q", kind)
	}

	name := "email-" + kind
	var subject, text, page bytes.Buffer
	if err := texts.ExecuteTemplate(&subject, name+"-subject", data); err != nil {
		return nil, err
	}
	if err := texts.ExecuteTemplate(&text, name, data); err != nil {
		return nil, err
	}
	if err := pages.ExecuteTemplate(&page, name, data); err != nil {
		return nil, err
	}

	s := cfg.Settings
	var message bytes.Buffer
	for _, field := range [][2]string{
		{"From", address(s.OwnerName, s.GoogleAccount)},
		{"To", address(toName, to)},
		{"Reply-To", address("", s.OwnerEmail)},
		{"Subject", encodeHeader(oneLine(subject.String()))},
		{"Date", now.UTC().Format(time.RFC1123Z)},
		{"MIME-Version", "1.0"},
		{"Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": boundary})},
	} {
		message.WriteString(field[0] + ": " + field[1] + "\r\n")
	}
	message.WriteString("\r\n")

	parts := multipart.NewWriter(&message)
	if err := parts.SetBoundary(boundary); err != nil {
		return nil, err
	}
	if err := addPart(parts, "text/plain; charset=utf-8", text.Bytes()); err != nil {
		return nil, err
	}
	if err := addPart(parts, "text/html; charset=utf-8", page.Bytes()); err != nil {
		return nil, err
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	return message.Bytes(), nil
}

func visitorData(cfg Config, kind string, b store.Booking, now time.Time) map[string]any {
	first := ""
	if words := strings.Fields(b.Name); len(words) > 0 {
		first = words[0]
	}
	l := zone(b)
	data := map[string]any{
		"Owner":     cfg.Settings.Owner(),
		"FirstName": first,
		"When":      when.At(b.Start, l),
	}
	switch kind {
	case store.MailConfirm:
		data["Until"] = when.Ends(b.HoldEnds, now, l)
		data["ConfirmURL"] = urls.Confirm(cfg.Base, b.Link)
	case store.MailAlready:
		data["ManageURL"] = urls.Cancel(cfg.Base, b.Link)
	case store.MailScheduled, store.MailReminder:
		data["ManageURL"] = urls.Cancel(cfg.Base, b.Link)
		data["MeetURL"] = cfg.Settings.MeetURL
		data["MeetText"] = strings.TrimPrefix(cfg.Settings.MeetURL, "https://")
	case store.MailCancelled:
		data["CalendarURL"] = urls.Calendar(cfg.Base, b.Zone)
	}
	if kind == store.MailScheduled {
		e := Entry(cfg.Settings, b)
		data["GoogleURL"] = entry.Google(e)
		data["OutlookURL"] = entry.Outlook(e)
		data["AppleURL"] = urls.Entry(cfg.Base, b.Link)
	}
	return data
}

func ownerData(cfg Config, kind string, b store.Booking) map[string]any {
	l := cfg.Settings.Location()
	data := map[string]any{
		"When":      when.At(b.Start, l),
		"Name":      b.Name,
		"Email":     b.Email,
		"Phone":     b.Phone,
		"PhoneDial": settings.Dial(b.Phone),
		"Note":      b.Note,
	}
	if kind == store.MailOwnerMoved {
		data["Moved"] = when.At(b.Moved, l)
	}
	return data
}

func addPart(parts *multipart.Writer, contentType string, body []byte) error {
	part, err := parts.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {contentType},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return err
	}
	return encodeBody(part, body)
}

func encodeBody(w io.Writer, body []byte) error {
	q := quotedprintable.NewWriter(w)
	if _, err := q.Write(body); err != nil {
		return err
	}
	return q.Close()
}

// address spells one address for a header. A name that is not plain text is
// encoded, and any other is quoted, so none is read as a part of the header.
func address(name, addr string) string {
	a := mail.Address{Name: oneLine(name), Address: oneLine(addr)}
	if encoded := encodeHeader(a.Name); encoded != a.Name {
		a.Name = ""
		return encoded + "\r\n " + a.String()
	}
	return a.String()
}

// oneLine puts a space for each line break and control character.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
}

// encodeHeader spells a header's text so that it decodes to exactly s. Text
// that would itself be read as an encoded word is encoded too, which the
// standard encoder leaves as it is, and the words are folded one to a line.
func encodeHeader(s string) string {
	plain := !strings.Contains(s, "=?") && strings.TrimSpace(s) == s
	for i := 0; plain && i < len(s); i++ {
		plain = s[i] >= ' ' && s[i] <= '~'
	}
	if plain {
		return s
	}
	const most = 45 // bytes a word of 75 characters holds in base64
	var words []string
	for len(s) > 0 {
		n := min(most, len(s))
		for n < len(s) && n > most-utf8.UTFMax && !utf8.RuneStart(s[n]) {
			n--
		}
		words = append(words, "=?utf-8?b?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, "\r\n ")
}
