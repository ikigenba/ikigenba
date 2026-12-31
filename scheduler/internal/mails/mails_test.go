package mails_test

import (
	"bytes"
	"errors"
	"html"
	htmltemplate "html/template"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/mail"
	"reflect"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

var (
	now     = time.Date(2027, 1, 1, 15, 4, 5, 0, time.UTC)
	visitor = []string{store.MailConfirm, store.MailAlready, store.MailScheduled, store.MailReminder, store.MailStarting, store.MailCancelled}
	owner   = []string{store.MailOwnerScheduled, store.MailOwnerMoved, store.MailOwnerCancelled}
)

func ownersSettings() settings.Settings {
	return settings.Settings{
		OwnerName: "Sam Öwner", OwnerEmail: "sam@example.com", OwnerPhone: "(218) 555-0100",
		MeetURL: "https://meet.example.com/abc-defg-hij", TimeZone: "America/Chicago",
		GoogleAccount: "account@example.com", SiteURL: "https://example.com/schedule/",
	}
}

// booking is one in another zone than the owner's, its text awkward in HTML
// and in a message's body.
func booking() store.Booking {
	return store.Booking{
		ID: "someid", Link: "some&link", Start: time.Date(2027, 1, 5, 4, 0, 0, 0, time.UTC), State: store.Held,
		HoldEnds: now.Add(2 * time.Hour), Name: "Zoë <b>O'Neil</b> & Co", Email: "o'dana&co@example.org",
		Phone: "+44 <i>20</i> 7946 0000", Zone: "America/Phoenix",
		Moved: time.Date(2027, 1, 7, 20, 30, 0, 0, time.UTC),
		Note:  "First line = one\nSecond line <i>é</i>\n.\n--=_ikigenba_scheduler\n" + strings.Repeat("long ", 60),
	}
}

type executor interface {
	ExecuteTemplate(w io.Writer, name string, data any) error
}

func execute(t *testing.T, set executor, name string, data map[string]any) string {
	t.Helper()
	var b strings.Builder
	if err := set.ExecuteTemplate(&b, name, data); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// texts are the .txt templates, which refuse data that lacks what they show.
func texts(t *testing.T) *template.Template {
	t.Helper()
	set, err := template.New("").Option("missingkey=error").ParseFS(scheduler.Assets(), "*.txt")
	if err != nil {
		t.Fatal(err)
	}
	return set
}

type part struct{ media, disposition, text string }

type message struct {
	header  mail.Header
	subject string
	parts   []part
}

// send builds an email and reads it as a mail program does, line ends aside.
func send(t *testing.T, s settings.Settings, kind string, b store.Booking, at time.Time) message {
	t.Helper()
	raw, err := mails.Build(s, kind, b, at)
	if err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	media, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || media != "multipart/alternative" {
		t.Fatalf("%s: %q, %v", kind, media, err)
	}
	got := message{header: m.Header, subject: subject}
	parts := multipart.NewReader(m.Body, params["boundary"])
	for {
		p, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			return got
		}
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		media, params, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if err != nil || !strings.EqualFold(params["charset"], "utf-8") {
			t.Fatalf("%s: a part in %q, %v", kind, p.Header.Get("Content-Type"), err)
		}
		got.parts = append(got.parts, part{media, p.Header.Get("Content-Disposition"), strings.ReplaceAll(string(text), "\r\n", "\n")})
	}
}

// proves holds an email built at a moment to what the templates of that name
// give for data.
func proves(t *testing.T, kind, name string, b store.Booking, at time.Time, data map[string]any) {
	t.Helper()
	pages, err := htmltemplate.New("").Option("missingkey=error").ParseFS(scheduler.Assets(), "email-*.html")
	if err != nil {
		t.Fatal(err)
	}
	want := []part{
		{media: "text/plain", text: execute(t, texts(t), name, data)},
		{media: "text/html", text: execute(t, pages, name, data)},
	}
	got := send(t, ownersSettings(), kind, b, at)
	if !slices.Equal(got.parts, want) {
		t.Errorf("%s: parts\n%q\nwant\n%q", kind, got.parts, want)
	}
	if subject := execute(t, texts(t), name+"-subject", data); got.subject != subject {
		t.Errorf("%s: subject %q, want %q", kind, got.subject, subject)
	}
}

// R-QKQA-G556
func TestDeclarations(t *testing.T) {
	for _, declared := range []struct {
		wanted func(kind string, b store.Booking, now time.Time) bool
		build  func(s settings.Settings, kind string, b store.Booking, now time.Time) ([]byte, error)
		event  func(b store.Booking) (title, description string)
		entry  func(s settings.Settings, b store.Booking) entry.Entry
	}{{mails.Wanted, mails.Build, mails.Event, mails.Entry}} {
		s, b := ownersSettings(), booking()
		if !declared.wanted(store.MailConfirm, b, now) {
			t.Error("the email of a hold is not wanted")
		}
		if raw, err := declared.build(s, store.MailConfirm, b, now); err != nil || len(raw) == 0 {
			t.Errorf("%d bytes, %v", len(raw), err)
		}
		if title, description := declared.event(b); title == "" || description == "" {
			t.Errorf("%q %q", title, description)
		}
		if declared.entry(s, b) == (entry.Entry{}) {
			t.Error("an empty entry")
		}
	}
}

// R-VFPP-CUYN R-X794-DAWY
func TestConfirmEmail(t *testing.T) {
	s, b := ownersSettings(), booking()
	for _, late := range []time.Duration{0, 15 * time.Minute, 80 * time.Minute} {
		at := now.Add(late)
		proves(t, store.MailConfirm, "email-confirm", b, at, map[string]any{
			"Owner":      s.Owner(),
			"ConfirmURL": urls.SiteConfirm(s.SiteURL, b.Link),
			"Left":       when.LeftUntil(b.HoldEnds, at),
		})
	}
}

// R-VFPP-CUYN R-VI5I-4EG1 R-69UY-6L9R
func TestEmailsWithTheMeetLink(t *testing.T) {
	s := ownersSettings()
	for _, link := range []struct{ own, url, text string }{
		{"", "https://meet.example.com/abc-defg-hij", "meet.example.com/abc-defg-hij"},
		{"https://meet.example.com/own-link-xyz", "https://meet.example.com/own-link-xyz", "meet.example.com/own-link-xyz"},
	} {
		b := booking()
		b.MeetURL = link.own
		data := map[string]any{
			"Owner":     s.Owner(),
			"When":      when.At(b.Start, location(t, b.Zone)),
			"MeetURL":   link.url,
			"MeetText":  link.text,
			"ManageURL": urls.SiteCancel(s.SiteURL, b.Link),
		}
		proves(t, store.MailReminder, "email-reminder", b, now, data)
		proves(t, store.MailStarting, "email-starting", b, now, data)

		scheduled := maps.Clone(data)
		scheduled["GoogleURL"] = entry.Google(mails.Entry(s, b))
		scheduled["OutlookURL"] = entry.Outlook(mails.Entry(s, b))
		scheduled["AppleURL"] = urls.SiteEntry(s.SiteURL, b.Link)
		proves(t, store.MailScheduled, "email-scheduled", b, now, scheduled)
		proves(t, store.MailAlready, "email-scheduled", b, now, scheduled)
	}
}

func location(t *testing.T, zone string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// R-VFPP-CUYN R-QN63-7OMK
func TestCancelledEmail(t *testing.T) {
	s, b := ownersSettings(), booking()
	proves(t, store.MailCancelled, "email-cancelled", b, now, map[string]any{
		"Owner":       s.Owner(),
		"When":        when.At(b.Start, location(t, b.Zone)),
		"CalendarURL": urls.SiteCalendar(s.SiteURL, b.Zone),
	})
}

// R-VFPP-CUYN R-XC4P-WDVQ
func TestOwnerEmails(t *testing.T) {
	b := booking()
	zone := location(t, ownersSettings().TimeZone)
	data := map[string]any{
		"When": when.At(b.Start, zone), "Name": b.Name, "Email": b.Email,
		"Phone": b.Phone, "PhoneDial": settings.Dial(b.Phone), "Note": b.Note,
	}
	proves(t, store.MailOwnerScheduled, "email-owner-scheduled", b, now, data)
	proves(t, store.MailOwnerCancelled, "email-owner-cancelled", b, now, data)
	data["Moved"] = when.At(b.Moved, zone)
	proves(t, store.MailOwnerMoved, "email-owner-moved", b, now, data)
}

// R-68N1-STJ2
func TestScheduledEmailAgain(t *testing.T) {
	first := send(t, ownersSettings(), store.MailScheduled, booking(), now)
	again := send(t, ownersSettings(), store.MailAlready, booking(), now.Add(time.Hour))
	delete(first.header, "Date")
	delete(again.header, "Date")
	if !reflect.DeepEqual(again, first) {
		t.Errorf("%+v\nwant\n%+v", again, first)
	}
}

// addressed holds a header of an email to one address under a name.
func addressed(t *testing.T, m message, header, name, address string) {
	t.Helper()
	list, err := m.header.AddressList(header)
	if err != nil || len(m.header[header]) != 1 || len(list) != 1 || *list[0] != (mail.Address{Name: name, Address: address}) {
		t.Errorf("%s %q reads as %v, %v; want %q at %q", header, m.header[header], list, err, name, address)
	}
}

// R-X4TB-LRFK R-X617-ZJ69
func TestAddresses(t *testing.T) {
	s, b := ownersSettings(), booking()
	for _, account := range []string{"account@example.com", s.OwnerEmail} {
		s.GoogleAccount = account
		for _, kind := range slices.Concat(visitor, owner) {
			m := send(t, s, kind, b, now)
			addressed(t, m, "From", s.OwnerName, account)
			addressed(t, m, "Reply-To", "", s.OwnerEmail)
			if m.header["Cc"] != nil || m.header["Bcc"] != nil {
				t.Errorf("%s: Cc %q, Bcc %q", kind, m.header["Cc"], m.header["Bcc"])
			}
			if slices.Contains(owner, kind) {
				addressed(t, m, "To", "", s.OwnerEmail)
			} else {
				addressed(t, m, "To", b.Name, b.Email)
			}
		}
	}
}

// R-AIF0-9QBY
func TestWhatAVisitorTypes(t *testing.T) {
	s := ownersSettings()
	fields := func(m message) []string { return slices.Sorted(maps.Keys(m.header)) }
	plain := fields(send(t, s, store.MailOwnerScheduled, booking(), now))
	for typed, inHeader := range map[string]string{
		"Zoë <b>O'Neil</b> & Co":           "Zoë <b>O'Neil</b> & Co",
		`Pat" <eve@example.com>, "Olson`:   `Pat" <eve@example.com>, "Olson`,
		"=?utf-8?q?Eve?=":                  "=?utf-8?q?Eve?=",
		strings.Repeat("李", 100):           strings.Repeat("李", 100),
		"Pat\nBcc: eve@example.com":        "Pat Bcc: eve@example.com",
		"Zoë\rBcc: eve@example.com":        "Zoë Bcc: eve@example.com",
		"Pat\x1bBcc:\u2028eve@example.com": "Pat Bcc: eve@example.com",
	} {
		b := booking()
		b.Name, b.Email, b.Phone, b.Note = typed, typed+"@example.org", "1 "+typed, "Note: "+typed
		for _, kind := range visitor {
			m := send(t, s, kind, b, now)
			addressed(t, m, "To", inHeader, inHeader+"@example.org")
			if got := fields(m); !slices.Equal(got, plain) {
				t.Errorf("%s with %q: fields %v, want %v", kind, typed, got, plain)
			}
		}
		for _, kind := range owner {
			m := send(t, s, kind, b, now)
			addressed(t, m, "To", "", s.OwnerEmail)
			if got := fields(m); !slices.Equal(got, plain) {
				t.Errorf("%s with %q: fields %v, want %v", kind, typed, got, plain)
			}
			if !strings.Contains(m.subject, inHeader) {
				t.Errorf("%s with %q: subject %q", kind, typed, m.subject)
			}
			text, page := m.parts[0].text, m.parts[1].text
			for _, value := range []string{b.Name, b.Email, b.Phone, b.Note} {
				value = strings.ReplaceAll(value, "\r", "\n") // line ends aside
				if !strings.Contains(text, value) || !strings.Contains(html.UnescapeString(page), value) {
					t.Errorf("%s does not show %q:\n%q\n%q", kind, value, text, page)
				}
			}
			if strings.Contains(typed, "<") && strings.Contains(page, typed) {
				t.Errorf("%s holds the markup of %q", kind, typed)
			}
		}
	}
}

// R-VJDE-I66Q
func TestEvent(t *testing.T) {
	b := booking()
	b.MeetURL = "https://meet.example.com/own-link-xyz"
	data := map[string]any{"Name": b.Name, "Email": b.Email, "Phone": b.Phone, "Note": b.Note}
	title, description := mails.Event(b)
	if want := execute(t, texts(t), "event-title", data); title != want {
		t.Errorf("title %q, want %q", title, want)
	}
	if want := execute(t, texts(t), "event", data); description != want {
		t.Errorf("description %q, want %q", description, want)
	}
	for _, value := range []string{b.Name, b.Email, b.Phone, b.Note} {
		if strings.Contains(description, value) || !strings.Contains(html.UnescapeString(description), value) {
			t.Errorf("%q is not shown escaped: %q", value, description)
		}
	}
}

// R-XEKI-NXD4 R-69UY-6L9R
func TestEntry(t *testing.T) {
	s, b := ownersSettings(), booking()
	for own, link := range map[string]string{
		"":                                      s.MeetURL,
		"https://meet.example.com/own-link-xyz": "https://meet.example.com/own-link-xyz",
	} {
		b.MeetURL = own
		data := map[string]any{"Owner": s.Owner(), "MeetURL": link}
		want := entry.Entry{
			UID:         b.ID,
			Title:       execute(t, texts(t), "entry-title", data),
			Location:    execute(t, texts(t), "entry-location", data),
			Description: execute(t, texts(t), "entry", data),
			Start:       b.Start,
			End:         b.Start.Add(time.Hour),
		}
		if got := mails.Entry(s, b); got != want {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
}
