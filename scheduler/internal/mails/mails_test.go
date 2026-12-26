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
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const base = "https://scheduler.example.test"

var (
	now      = time.Date(2027, 1, 1, 15, 4, 5, 0, time.UTC)
	visitor  = []string{store.MailConfirm, store.MailAlready, store.MailReminder, store.MailCancelled}
	owner    = []string{store.MailOwnerScheduled, store.MailOwnerCancelled}
	allMails = append(slices.Clone(visitor), owner...)
)

func config() mails.Config {
	return mails.Config{Base: base, Settings: settings.Settings{
		OwnerName: "Sam Öwner", OwnerEmail: "sam@example.com", OwnerPhone: "(218) 555-0100",
		MeetURL: "https://meet.example.com/abc-defg-hij", TimeZone: "America/Chicago",
		CalendarAccount: "calendar@example.com", SendingAccount: "sending@example.com",
	}}
}

// booking is one in another zone than the owner's, its text awkward in HTML
// and in quoted-printable alike.
func booking() store.Booking {
	return store.Booking{
		ID: "someid", Link: "some&link", Start: time.Date(2027, 1, 5, 4, 0, 0, 0, time.UTC), State: store.Held,
		HoldEnds: now.Add(2 * time.Hour), Name: "  Zoë <b>O'Neil</b> & Co", Email: "dana@example.org",
		Phone: "+44 20 7946 0000", Zone: "America/Phoenix",
		Note: "First line = one\r\nSecond line <i>é</i>   \n.\n--=_ikigenba_scheduler\n" + strings.Repeat("long ", 60),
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

func build(t *testing.T, cfg mails.Config, kind string, b store.Booking) []byte {
	t.Helper()
	raw, err := mails.Build(cfg, kind, b, now)
	if err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	return raw
}

// proves holds an email to what its templates give for data.
func proves(t *testing.T, cfg mails.Config, kind string, b store.Booking, data any) {
	t.Helper()
	pages, err := htmltemplate.ParseFS(scheduler.Assets(), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	text, name := texts(t), "email-"+kind
	want := []part{
		{"text/plain; charset=utf-8", "quoted-printable", lines(execute(t, text, name, data))},
		{"text/html; charset=utf-8", "quoted-printable", lines(execute(t, pages, name, data))},
	}
	got := read(t, build(t, cfg, kind, b))
	if !slices.Equal(got.parts, want) {
		t.Errorf("%s: parts\n%q\nwant\n%q", kind, got.parts, want)
	}
	if subject := execute(t, text, name+"-subject", data); got.subject != subject {
		t.Errorf("%s: subject %q, want %q", kind, got.subject, subject)
	}
}

type visitorData struct {
	Owner                                                 settings.Owner
	FirstName                                             string
	When                                                  when.Moment
	Until                                                 when.Until
	ConfirmURL, ManageURL, MeetURL, MeetText, CalendarURL string
}

type ownerData struct {
	When                                when.Moment
	Name, Email, Phone, PhoneDial, Note string
}

func ownerWants(b store.Booking) ownerData {
	return ownerData{
		When: when.Moment{Date: "Monday, January 4", Time: "10:00–11:00 PM", Start: "10:00 PM", Zone: when.CentralTime},
		Name: b.Name, Email: b.Email, Phone: b.Phone, PhoneDial: "+442079460000", Note: b.Note,
	}
}

// R-JGHZ-W794
func TestDeclarations(t *testing.T) {
	var cfg struct {
		Settings settings.Settings
		Base     string
	} = config()
	if !mails.Wanted(store.MailConfirm, booking(), now) {
		t.Fatal("not wanted")
	}
	if raw, err := mails.Build(cfg, store.MailConfirm, booking(), now); err != nil || len(raw) == 0 {
		t.Fatal(err)
	}
	if mails.ErrNoAddress == nil {
		t.Fatal("nil error")
	}
}

// R-7ASD-18VD
func TestEventNeedsAnAddress(t *testing.T) {
	cfg := config()
	if _, _, err := mails.Event(cfg, booking()); err != nil {
		t.Fatal(err)
	}
	cfg.Base = ""
	if _, _, err := mails.Event(cfg, booking()); !errors.Is(err, mails.ErrNoAddress) {
		t.Fatal(err)
	}
}

// R-7EG2-6K3G
func TestEvent(t *testing.T) {
	cfg, set := config(), texts(t)
	for _, phone := range []string{"+44 20 7946 0000", ""} {
		b := booking()
		b.Name, b.Phone, b.Note = "<b>Dana</b>", phone, "a private note"
		title, description, err := mails.Event(cfg, b)
		if err != nil {
			t.Fatal(err)
		}
		data := struct {
			Owner                           settings.Owner
			Name, Phone, MeetURL, ManageURL string
			When                            when.Moment
		}{
			Owner: cfg.Settings.Owner(), Name: b.Name, Phone: phone, MeetURL: cfg.Settings.MeetURL, ManageURL: urls.Cancel(base, b.Link),
			When: when.Moment{Date: "Monday, January 4", Time: "9:00–10:00 PM", Start: "9:00 PM", Zone: "Phoenix" + when.CityTime},
		}
		if want := execute(t, set, "event-title", data); title != want {
			t.Errorf("title %q, want %q", title, want)
		}
		if want := execute(t, set, "event", data); description != want {
			t.Errorf("description %q, want %q", description, want)
		}
		if strings.Contains(title+description, b.Note) {
			t.Error("the note is told")
		}
		if !strings.Contains(description, "&lt;b&gt;Dana&lt;/b&gt;") || strings.Contains(description, b.Name) {
			t.Errorf("the name is not escaped: %q", description)
		}
	}
}

// R-JHPW-9YZT
func TestWanted(t *testing.T) {
	wanted := map[string][]string{
		store.MailConfirm:        {store.Held},
		store.MailAlready:        {store.Held, store.Scheduled},
		store.MailReminder:       {store.Scheduled},
		store.MailOwnerScheduled: {store.Scheduled, store.Cancelled},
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

	// The call is at 9 PM on January 4 in Phoenix, on January 5 in UTC.
	b.State = store.Scheduled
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
	if !mails.Wanted(store.MailAlready, b, b.Start.Add(-time.Minute)) || !mails.Wanted(store.MailOwnerScheduled, b, b.Start.Add(-400*time.Hour)) {
		t.Error("an email other than the reminder is held to its day")
	}
}

// R-JIXS-NQQI
func TestVisitorEmailsNeedAnAddress(t *testing.T) {
	cfg := config()
	cfg.Base = ""
	for _, kind := range visitor {
		if raw, err := mails.Build(cfg, kind, booking(), now); !errors.Is(err, mails.ErrNoAddress) || raw != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	for _, kind := range owner {
		build(t, cfg, kind, booking())
	}
}

// R-QD2B-2HL8
func TestHeaders(t *testing.T) {
	b := booking()
	for _, kind := range allMails {
		for _, sending := range []string{"sending@example.com", "sam@example.com"} {
			cfg := config()
			cfg.Settings.SendingAccount = sending
			raw := build(t, cfg, kind, b)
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
			reply := []string{"sam@example.com"}
			if sending != "sam@example.com" {
				reply = append(reply, sending)
			}
			for name, want := range map[string][]string{"From": {sending}, "To": {to}, "Reply-To": reply} {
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
			raw := build(t, config(), kind, b)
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

// R-JLDL-FA7W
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
			proves(t, config(), kind, b, ownerWants(b))
		}
		for line := range strings.SplitSeq(string(build(t, config(), store.MailOwnerScheduled, b)), "\r\n") {
			if len(line) > 998 {
				t.Errorf("a line of %d bytes", len(line))
			}
		}
	}
}

// R-JMLH-T1YL R-JLDL-FA7W
func TestVisitorData(t *testing.T) {
	cfg, b := config(), booking()
	common := visitorData{
		Owner:     settings.Owner{Name: "Sam Öwner", Email: "sam@example.com", Phone: "(218) 555-0100", PhoneDial: "+12185550100"},
		FirstName: "Zoë",
		When:      when.Moment{Date: "Monday, January 4", Time: "9:00–10:00 PM", Start: "9:00 PM", Zone: "Phoenix" + when.CityTime},
	}
	confirm, already, reminder, cancelled := common, common, common, common
	confirm.Until = when.Until{Time: "10:04 AM", Zone: "Phoenix" + when.CityTime, Date: "Friday, January 1"}
	confirm.ConfirmURL = base + "/confirm?k=some%26link"
	already.ManageURL = base + "/cancel?k=some%26link"
	reminder.ManageURL = already.ManageURL
	reminder.MeetURL = "https://meet.example.com/abc-defg-hij"
	reminder.MeetText = "meet.example.com/abc-defg-hij"
	cancelled.CalendarURL = base + "/?zone=America%2FPhoenix"
	for kind, data := range map[string]visitorData{
		store.MailConfirm: confirm, store.MailAlready: already, store.MailReminder: reminder, store.MailCancelled: cancelled,
	} {
		proves(t, cfg, kind, b, data)
	}
}

// R-JNTE-6TPA
func TestOwnerData(t *testing.T) {
	for _, bare := range []bool{false, true} {
		b := booking()
		data := ownerWants(b)
		if bare {
			b.Phone, b.Note = "", ""
			data.Phone, data.PhoneDial, data.Note = "", "", ""
		}
		for _, kind := range owner {
			proves(t, config(), kind, b, data)
		}
	}
}

// R-JP1A-KLFZ
func TestNoHeaderFromABooking(t *testing.T) {
	plain := read(t, build(t, config(), store.MailOwnerScheduled, booking())).header
	for _, s := range []string{"\r\n", "\n", "\r", "\x00", "\x1b", "\x7f", "\u0085", "\u2028", "\r\n\r\n"} {
		b := booking()
		b.Name = "Dana" + s + "Bcc: x@example.com"
		b.Phone, b.Zone = "1"+s+"Bcc: x@example.com", "America/Phoenix"+s+"Bcc: x@example.com"
		b.Email = "dana" + s + "Bcc:x@example.com"
		for _, kind := range allMails {
			m := read(t, build(t, config(), kind, b))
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
