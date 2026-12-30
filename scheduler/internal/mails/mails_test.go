package mails_test

import (
	"bytes"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/url"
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
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	site = "https://example.com/schedule/"
	// standing is the owner's Meet link, and own one of a call's own.
	standing = "https://meet.example.com/abc-defg-hij"
	own      = "https://meet.example.com/own-link-xyz"
)

var (
	now      = time.Date(2027, 1, 1, 15, 4, 5, 0, time.UTC)
	visitor  = []string{store.MailConfirm, store.MailAlready, store.MailScheduled, store.MailReminder, store.MailCancelled}
	owner    = []string{store.MailOwnerScheduled, store.MailOwnerMoved, store.MailOwnerCancelled}
	allMails = append(slices.Clone(visitor), owner...)
)

func ownersSettings() settings.Settings {
	return settings.Settings{
		OwnerName: "Sam Öwner", OwnerEmail: "sam@example.com", OwnerPhone: "(218) 555-0100",
		MeetURL: standing, TimeZone: "America/Chicago",
		GoogleAccount: "account@example.com", SiteURL: site,
	}
}

// booking is one in another zone than the owner's, its text awkward in HTML
// and in quoted-printable alike.
func booking() store.Booking {
	return store.Booking{
		ID: "someid", Link: "some&link", Start: time.Date(2027, 1, 5, 4, 0, 0, 0, time.UTC), State: store.Held,
		HoldEnds: now.Add(2 * time.Hour), Name: "  Zoë <b>O'Neil</b> & Co", Email: "dana@example.org",
		Phone: "+44 20 7946 0000", Zone: "America/Phoenix",
		Moved: time.Date(2027, 1, 7, 20, 30, 0, 0, time.UTC),
		Note:  "First line = one\r\nSecond line <i>é</i>   \n.\n--=_ikigenba_scheduler\n" + strings.Repeat("long ", 60),
	}
}

func texts(t *testing.T) *template.Template {
	t.Helper()
	set, err := template.ParseFS(scheduler.Assets(), "*.txt")
	if err != nil {
		t.Fatal(err)
	}
	return set
}

type executor interface {
	ExecuteTemplate(w io.Writer, name string, data any) error
}

func execute(t *testing.T, set executor, name string, data any) string {
	t.Helper()
	var b strings.Builder
	if err := set.ExecuteTemplate(&b, name, data); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

type part struct{ contentType, encoding, text string }

type message struct {
	header  mail.Header
	subject string
	parts   []part
}

func read(t *testing.T, raw []byte) message {
	t.Helper()
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	got := message{header: m.Header, subject: subject}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(m.Body, params["boundary"])
	for {
		p, err := parts.NextRawPart()
		if errors.Is(err, io.EOF) {
			return got
		}
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(quotedprintable.NewReader(p))
		if err != nil {
			t.Fatal(err)
		}
		got.parts = append(got.parts, part{p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), lines(string(text))})
	}
}

// lines sets line ends aside.
func lines(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

func build(t *testing.T, s settings.Settings, kind string, b store.Booking) []byte {
	t.Helper()
	return buildAt(t, s, kind, b, now)
}

func buildAt(t *testing.T, s settings.Settings, kind string, b store.Booking, at time.Time) []byte {
	t.Helper()
	raw, err := mails.Build(s, kind, b, at)
	if err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	return raw
}

// proves holds an email built at a moment to what its templates give for data.
func proves(t *testing.T, s settings.Settings, kind string, b store.Booking, at time.Time, data any) {
	t.Helper()
	pages, err := htmltemplate.ParseFS(scheduler.Assets(), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	text, name := texts(t), "email-"+kind
	if kind == store.MailAlready {
		name = "email-scheduled"
	}
	want := []part{
		{"text/plain; charset=utf-8", "quoted-printable", lines(execute(t, text, name, data))},
		{"text/html; charset=utf-8", "quoted-printable", lines(execute(t, pages, name, data))},
	}
	got := read(t, buildAt(t, s, kind, b, at))
	if !slices.Equal(got.parts, want) {
		t.Errorf("%s: parts\n%q\nwant\n%q", kind, got.parts, want)
	}
	if subject := execute(t, text, name+"-subject", data); got.subject != subject {
		t.Errorf("%s: subject %q, want %q", kind, got.subject, subject)
	}
}

type visitorData struct {
	Owner                                                 settings.Owner
	When                                                  when.Moment
	Left                                                  when.Left
	ConfirmURL, ManageURL, MeetURL, MeetText, CalendarURL string
	GoogleURL, OutlookURL, AppleURL                       string
}

type ownerData struct {
	When                                when.Moment
	Name, Email, Phone, PhoneDial, Note string
	Moved                               when.Moment
}

func ownerWants(b store.Booking) ownerData {
	return ownerData{
		When: when.Moment{Date: "Monday, January 4", Time: "10:00–11:00 PM", Start: "10:00 PM", Zone: when.CentralTime},
		Name: b.Name, Email: b.Email, Phone: b.Phone, PhoneDial: "+442079460000", Note: b.Note,
		Moved: when.Moment{Date: "Thursday, January 7", Time: "2:30–3:30 PM", Start: "2:30 PM", Zone: when.CentralTime},
	}
}

// R-3853-OICN
func TestDeclarations(t *testing.T) {
	for _, wanted := range []func(kind string, b store.Booking, now time.Time) bool{mails.Wanted} {
		if !wanted(store.MailConfirm, booking(), now) {
			t.Error("not wanted")
		}
	}
	for _, write := range []func(s settings.Settings, kind string, b store.Booking, now time.Time) ([]byte, error){mails.Build} {
		if raw, err := write(ownersSettings(), store.MailConfirm, booking(), now); err != nil || len(raw) == 0 {
			t.Errorf("%d bytes, %v", len(raw), err)
		}
	}
}

// R-DD6S-HFVE
func TestCalendarDeclarations(t *testing.T) {
	for _, event := range []func(settings.Settings, store.Booking) (title, description string){mails.Event} {
		if title, description := event(ownersSettings(), booking()); title == "" || description == "" {
			t.Errorf("%q %q", title, description)
		}
	}
	for _, own := range []func(settings.Settings, store.Booking) entry.Entry{mails.Entry} {
		if own(ownersSettings(), booking()) == (entry.Entry{}) {
			t.Error("an empty entry")
		}
	}
}

// R-DEEO-V7M3
func TestEvent(t *testing.T) {
	s, set := ownersSettings(), texts(t)
	for _, bare := range []bool{false, true} {
		b := booking()
		b.Name, b.Link = "<b>Dana</b>", "thelink"
		if bare {
			b.Phone, b.Note = "", ""
		}
		data := struct{ Name, Email, Phone, Note, MeetURL string }{b.Name, b.Email, b.Phone, b.Note, s.MeetURL}
		title, description := mails.Event(s, b)
		if want := execute(t, set, "event-title", data); title != want {
			t.Errorf("title %q, want %q", title, want)
		}
		if want := execute(t, set, "event", data); description != want {
			t.Errorf("description %q, want %q", description, want)
		}
		if strings.Contains(title+description, b.Link) {
			t.Error("the booking's link is told")
		}
		if !strings.Contains(description, "&lt;b&gt;Dana&lt;/b&gt;") || strings.Contains(description, b.Name) {
			t.Errorf("the name is not escaped: %q", description)
		}
	}
}

// R-9QC4-3PL1
func TestEventKeepsTheStandingLink(t *testing.T) {
	s, b := ownersSettings(), booking()
	title, description := mails.Event(s, b)
	b.MeetURL = own
	gotTitle, got := mails.Event(s, b)
	if gotTitle != title || got != description {
		t.Errorf("%q %q, want %q %q", gotTitle, got, title, description)
	}
	if !strings.Contains(got, standing) || strings.Contains(gotTitle+got, own) {
		t.Errorf("the wrong link: %q %q", gotTitle, got)
	}
}

// R-EAS5-SBEF R-8Z7W-CF6U
func TestEntry(t *testing.T) {
	t.Run("standing link", func(t *testing.T) { provesEntry(t, "", standing, own) })
	t.Run("own link", func(t *testing.T) { provesEntry(t, own, own, standing) })
}

// provesEntry holds the entry of a booking with that MeetURL to its templates,
// and all that is made of it to the link want and never the link not.
func provesEntry(t *testing.T, meetURL, want, not string) {
	t.Helper()
	s, set, b := ownersSettings(), texts(t), booking()
	s.OwnerName, b.MeetURL = "Sam <Öwner> & Co", meetURL
	data := struct {
		Owner   settings.Owner
		MeetURL string
	}{
		Owner:   settings.Owner{Name: s.OwnerName, Email: "sam@example.com", Phone: "(218) 555-0100", PhoneDial: "+12185550100"},
		MeetURL: want,
	}
	got := mails.Entry(s, b)
	if !got.Start.Equal(b.Start) || !got.End.Equal(b.Start.Add(time.Hour)) {
		t.Errorf("from %v to %v", got.Start, got.End)
	}
	for _, text := range []struct{ got, want string }{
		{got.UID, b.ID},
		{got.Title, execute(t, set, "entry-title", data)},
		{got.Location, execute(t, set, "entry-location", data)},
		{got.Description, execute(t, set, "entry", data)},
	} {
		if text.got != text.want {
			t.Errorf("%q, want %q", text.got, text.want)
		}
	}
	file := strings.ReplaceAll(string(entry.File(got, now)), "\r\n ", "")
	for name, made := range map[string]string{"Google": query(t, entry.Google(got)), "Outlook": query(t, entry.Outlook(got)), "the file": file} {
		if !strings.Contains(made, want) || strings.Contains(made, not) {
			t.Errorf("%s has the wrong link: %q", name, made)
		}
	}
}

// query returns the query of a link, decoded.
func query(t *testing.T, link string) string {
	t.Helper()
	_, encoded, _ := strings.Cut(link, "?")
	decoded, err := url.QueryUnescape(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

// R-WC0Y-59HC
func TestWanted(t *testing.T) {
	wanted := map[string][]string{
		store.MailConfirm:        {store.Held},
		store.MailAlready:        {store.Scheduled},
		store.MailScheduled:      {store.Scheduled},
		store.MailReminder:       {store.Scheduled},
		store.MailOwnerScheduled: {store.Scheduled, store.Cancelled},
		store.MailOwnerMoved:     {store.Scheduled},
		store.MailCancelled:      {store.Cancelled},
		store.MailOwnerCancelled: {store.Cancelled},
	}
	b := booking()
	dayBefore := b.Start.Add(-24 * time.Hour)
	for kind, states := range wanted {
		for _, state := range []string{store.Held, store.Scheduled, store.Cancelled, store.Expired} {
			b.State = state
			if got := mails.Wanted(kind, b, dayBefore); got != slices.Contains(states, state) {
				t.Errorf("%s of a %s booking: %v", kind, state, got)
			}
			if mails.Wanted(kind, b, b.Start) || mails.Wanted(kind, b, b.Start.Add(time.Minute)) {
				t.Errorf("%s of a %s booking wanted once it has started", kind, state)
			}
		}
	}

	// The notice of a move has no point once the event is back.
	b.State = store.Scheduled
	back := b
	back.Moved = time.Time{}
	for kind := range wanted {
		if got, want := mails.Wanted(kind, back, dayBefore), kind != store.MailOwnerMoved && mails.Wanted(kind, b, dayBefore); got != want {
			t.Errorf("%s of a call that is not moved: %v", kind, got)
		}
	}

	// The call is at 9 PM on January 4 in Phoenix, on January 5 in UTC.
	for at, want := range map[time.Time]bool{
		time.Date(2027, 1, 3, 6, 59, 0, 0, time.UTC): false, // January 2 there
		time.Date(2027, 1, 3, 7, 0, 0, 0, time.UTC):  true,
		time.Date(2027, 1, 4, 6, 59, 0, 0, time.UTC): true,
		time.Date(2027, 1, 4, 7, 0, 0, 0, time.UTC):  false, // January 4 there
	} {
		if got := mails.Wanted(store.MailReminder, b, at); got != want {
			t.Errorf("reminder at %v: %v", at, got)
		}
	}
	// The others do not wait for the day before.
	for kind, states := range wanted {
		if kind == store.MailReminder {
			continue
		}
		for _, state := range states {
			b.State = state
			for _, before := range []time.Duration{time.Minute, 400 * time.Hour} {
				if !mails.Wanted(kind, b, b.Start.Add(-before)) {
					t.Errorf("%s of a %s booking not wanted %v before it starts", kind, state, before)
				}
			}
		}
	}
}

// R-DMXZ-JLSY
func TestHeaders(t *testing.T) {
	b := booking()
	for _, kind := range allMails {
		for _, account := range []string{"account@example.com", "sam@example.com"} {
			s := ownersSettings()
			s.GoogleAccount = account
			raw := build(t, s, kind, b)
			if rest := strings.ReplaceAll(string(raw), "\r\n", ""); strings.ContainsAny(rest, "\r\n") {
				t.Errorf("%s: a line does not end in CRLF", kind)
			}
			h := read(t, raw).header
			var names []string
			for name, values := range h {
				names = append(names, name)
				if len(values) != 1 {
					t.Errorf("%s: %s appears %d times", kind, name, len(values))
				}
			}
			slices.Sort(names)
			if want := []string{"Content-Type", "Date", "From", "Mime-Version", "Reply-To", "Subject", "To"}; !slices.Equal(names, want) {
				t.Errorf("%s: %v", kind, names)
			}

			to, toName := b.Email, b.Name
			if slices.Contains(owner, kind) {
				to, toName = "sam@example.com", ""
			}
			for name, want := range map[string][]string{"From": {account}, "To": {to}, "Reply-To": {"sam@example.com"}} {
				list, err := h.AddressList(name)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, a := range list {
					got = append(got, a.Address)
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s: %s is %v, want %v", kind, name, got, want)
				}
				if name == "From" && list[0].Name != "Sam Öwner" {
					t.Errorf("%s: from %q", kind, list[0].Name)
				}
				if name == "To" && list[0].Name != toName {
					t.Errorf("%s: to %q, want %q", kind, list[0].Name, toName)
				}
			}
			if date, err := h.Date(); err != nil || !date.Equal(now) {
				t.Errorf("%s: %v %v", kind, date, err)
			}
			if h.Get("MIME-Version") != "1.0" {
				t.Errorf("%s: %q", kind, h.Get("MIME-Version"))
			}
			if media, _, err := mime.ParseMediaType(h.Get("Content-Type")); err != nil || media != "multipart/alternative" {
				t.Errorf("%s: %q %v", kind, media, err)
			}
		}
	}
}

// R-QEA7-G9BX
func TestVisitorIsAddressedByName(t *testing.T) {
	const typed = "=?utf-8?q?Eve_=3Ceve=40example.com=3E?="
	for name, want := range map[string]string{
		"Pat Olson":                                "Pat Olson",
		"Olson, Pat":                               "Olson, Pat",
		`Pat "Patty" O'Neil \`:                     `Pat "Patty" O'Neil \`,
		`Pat" <eve@example.com>, "Olson`:           `Pat" <eve@example.com>, "Olson`,
		"eve@example.com, Pat":                     "eve@example.com, Pat",
		"Pat (Olson); <eve@example.com>:":          "Pat (Olson); <eve@example.com>:",
		"Zoë, \"李\" <eve@example.com>":             "Zoë, \"李\" <eve@example.com>",
		"Pat\r\nBcc: eve@example.com\x00\u2028Lee": "Pat  Bcc: eve@example.com  Lee",
		"Zoë\r\nBcc: eve@example.com":              "Zoë  Bcc: eve@example.com",
		typed:                                      typed,
		strings.Repeat("a", 100):                   strings.Repeat("a", 100),
		strings.Repeat(`"`, 100):                   strings.Repeat(`"`, 100),
		strings.Repeat("𝒫", 100):                   strings.Repeat("𝒫", 100),
	} {
		b := booking()
		b.Name = name
		for _, kind := range visitor {
			raw := build(t, ownersSettings(), kind, b)
			for line := range strings.SplitSeq(string(raw), "\r\n") {
				if len(line) > 998 {
					t.Errorf("%s to %q: a line of %d bytes", kind, name, len(line))
				}
			}
			to := read(t, raw).header.Get("To")
			if strings.ContainsFunc(to, func(r rune) bool { return r < ' ' || r > '~' }) || strings.Contains(to, typed) {
				t.Errorf("%s to %q: %q", kind, name, to)
			}
			list, err := mail.ParseAddressList(to)
			if err != nil || len(list) != 1 || list[0].Name != want || list[0].Address != b.Email {
				t.Errorf("%s to %q: %q reads as %v, %v", kind, name, to, list, err)
			}
		}
	}
}

// R-WD8U-J181
func TestPartsAndSubject(t *testing.T) {
	// The owner's emails put the visitor's whole name in the subject and the
	// note in both parts, so they carry whatever a visitor can type.
	for _, name := range []string{
		"Dana", "Zoë <b>O'Neil</b> & Co", strings.Repeat("李", 100), strings.Repeat("Dana ", 19) + "Lee",
		"=?utf-8?q?Dana=0D=0ABcc?=", " Dana ",
	} {
		b := booking()
		b.Name = name
		for _, kind := range owner {
			proves(t, ownersSettings(), kind, b, now, ownerWants(b))
		}
		for line := range strings.SplitSeq(string(build(t, ownersSettings(), store.MailOwnerScheduled, b)), "\r\n") {
			if len(line) > 998 {
				t.Errorf("a line of %d bytes", len(line))
			}
		}
	}
}

// R-WD8U-J181
func TestScheduledEmailAgain(t *testing.T) {
	b := booking()
	b.State = store.Scheduled
	first := read(t, build(t, ownersSettings(), store.MailScheduled, b))
	again := read(t, build(t, ownersSettings(), store.MailAlready, b))
	if !reflect.DeepEqual(again, first) {
		t.Errorf("%+v\nwant\n%+v", again, first)
	}
}

// R-91NP-3YO8 R-8Z7W-CF6U R-WD8U-J181
func TestVisitorData(t *testing.T) {
	t.Run("standing link", func(t *testing.T) { provesVisitorData(t, "", standing, "meet.example.com/abc-defg-hij") })
	t.Run("own link", func(t *testing.T) { provesVisitorData(t, own, own, "meet.example.com/own-link-xyz") })
}

// provesVisitorData holds the emails about a booking with that MeetURL to the
// data they are to have.
func provesVisitorData(t *testing.T, meetURL, link, linkText string) {
	t.Helper()
	s, b := ownersSettings(), booking()
	b.MeetURL = meetURL
	common := visitorData{
		Owner: settings.Owner{Name: "Sam Öwner", Email: "sam@example.com", Phone: "(218) 555-0100", PhoneDial: "+12185550100"},
		When:  when.Moment{Date: "Monday, January 4", Time: "9:00–10:00 PM", Start: "9:00 PM", Zone: "Phoenix" + when.CityTime},
	}
	reminder, cancelled := common, common
	reminder.ManageURL = site + "cancel/#k=some%26link"
	reminder.MeetURL, reminder.MeetText = link, linkText
	scheduled := reminder
	call := mails.Entry(s, b)
	scheduled.GoogleURL, scheduled.OutlookURL = entry.Google(call), entry.Outlook(call)
	scheduled.AppleURL = site + "calendar/#k=some%26link"
	cancelled.CalendarURL = site + "?zone=America%2FPhoenix"
	for kind, data := range map[string]visitorData{
		store.MailScheduled: scheduled, store.MailAlready: scheduled, store.MailReminder: reminder, store.MailCancelled: cancelled,
	} {
		proves(t, s, kind, b, now, data)
	}

	// A confirmation says how long is left when it is written, however late.
	confirm := visitorData{Owner: common.Owner, ConfirmURL: site + "confirm/#k=some%26link"}
	for late, left := range map[time.Duration]when.Left{
		0:                 {Hours: 2},
		15 * time.Minute:  {Hours: 1, Minutes: 45},
		time.Hour:         {Hours: 1},
		80 * time.Minute:  {Minutes: 40},
		119 * time.Minute: {Minutes: 1},
	} {
		confirm.Left = left
		proves(t, s, store.MailConfirm, b, now.Add(late), confirm)
	}
}

// R-DQLO-OX11
func TestOwnerData(t *testing.T) {
	for _, bare := range []bool{false, true} {
		b := booking()
		data := ownerWants(b)
		if bare {
			b.Phone, b.Note = "", ""
			data.Phone, data.PhoneDial, data.Note = "", "", ""
		}
		for _, kind := range owner {
			proves(t, ownersSettings(), kind, b, now, data)
		}
	}
}

// R-JP1A-KLFZ
func TestNoHeaderFromABooking(t *testing.T) {
	plain := read(t, build(t, ownersSettings(), store.MailOwnerScheduled, booking())).header
	for _, s := range []string{"\r\n", "\n", "\r", "\x00", "\x1b", "\x7f", "\u0085", "\u2028", "\r\n\r\n"} {
		b := booking()
		b.Name = "Dana" + s + "Bcc: x@example.com"
		b.Phone, b.Zone = "1"+s+"Bcc: x@example.com", "America/Phoenix"+s+"Bcc: x@example.com"
		b.Email = "dana" + s + "Bcc:x@example.com"
		for _, kind := range allMails {
			m := read(t, build(t, ownersSettings(), kind, b))
			if len(m.header) != len(plain) || m.header.Get("Bcc") != "" {
				t.Errorf("%s with %q: fields %v", kind, s, m.header)
			}
			to, err := m.header.AddressList("To")
			if err != nil || len(to) != 1 {
				t.Errorf("%s with %q: to %v %v", kind, s, to, err)
			}
			for _, v := range []string{m.subject, fmt.Sprint(m.header)} {
				if strings.Contains(v, s) || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
					t.Errorf("%s: %q holds %q", kind, v, s)
				}
			}
		}
	}
}
