// Package settings reads scheduler's settings, all but one of them required.
package settings

import (
	"math"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// Hidden stands in a diagnostic for the value of a secret.
const Hidden = "[secret]"

// What a refused value should have been.
const (
	WantSeconds = "a positive whole number of seconds"
	WantName    = "a name on one line"
	WantEmail   = "an email address such as dana@example.com"
	WantPhone   = "a phone number of 10 to 15 digits"
	WantURL     = "an absolute https URL with a host, in printable ASCII without spaces"
	WantHours   = "two whole hours from 0 to 24, the earlier first, such as 9-17"
	WantDays    = "two days from monday to sunday, the second not before the first, such as monday-friday"
	WantZone    = "a time zone such as America/Chicago"
	WantKey     = "the JSON key of a Google service account"
	WantNotice  = "a whole number of days from 0 to 1000000"
	WantCount   = "a whole number from 1 to 1000000"
	WantSite    = "an https address without a port that ends with a slash, such as https://example.com/schedule/"
)

const (
	defaultDrain = 5
	maxCount     = 1000000
	maxEmail     = 254
)

// week holds the days of the week as SCHEDULER_DAYS names them, in its order.
var week = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

// Settings holds everything the owner might change, read once at start.
type Settings struct {
	DrainSeconds                                        int64
	OwnerName, OwnerEmail, OwnerPhone, MeetURL          string
	OpenHour, CloseHour                                 int
	FirstDay, LastDay                                   time.Weekday
	TimeZone, GoogleAccount                             string
	GoogleKey                                           google.Key
	NoticeDays, RequestsPerHour, MaxHolds, EmailsPerDay int
	SiteURL                                             string
}

// Owner is the owner as visitors see him.
type Owner struct{ Name, Email, Phone, PhoneDial string }

// Error is a setting whose value is not accepted.
type Error struct{ Name, Value, Want string }

func (e *Error) Error() string { return e.Name + " is '" + e.Value + "', not " + e.Want }

// MissingError is a required setting that is unset or empty.
type MissingError struct{ Name string }

func (e *MissingError) Error() string { return e.Name + " is not set" }

// Read reads every setting in order and refuses the first it does not accept.
func Read(lookup func(key string) (string, bool)) (Settings, error) {
	var s Settings
	drain, _ := lookup("DRAIN_SECONDS")
	if !s.setDrain(drain) {
		return Settings{}, &Error{"DRAIN_SECONDS", drain, WantSeconds}
	}
	for _, item := range []struct {
		name, want string
		set        func(string) bool
	}{
		{"SCHEDULER_OWNER_NAME", WantName, text(&s.OwnerName, validName)},
		{"SCHEDULER_OWNER_EMAIL", WantEmail, text(&s.OwnerEmail, ValidEmail)},
		{"SCHEDULER_OWNER_PHONE", WantPhone, text(&s.OwnerPhone, validPhone)},
		{"SCHEDULER_MEET_URL", WantURL, text(&s.MeetURL, validURL)},
		{"SCHEDULER_HOURS", WantHours, s.setHours},
		{"SCHEDULER_DAYS", WantDays, s.setDays},
		{"SCHEDULER_TIME_ZONE", WantZone, text(&s.TimeZone, validZone)},
		{"SCHEDULER_GOOGLE_ACCOUNT", WantEmail, text(&s.GoogleAccount, ValidEmail)},
		{"SCHEDULER_GOOGLE_KEY", WantKey, s.setKey},
		{"SCHEDULER_NOTICE_DAYS", WantNotice, count(&s.NoticeDays, 0)},
		{"SCHEDULER_REQUESTS_PER_HOUR", WantCount, count(&s.RequestsPerHour, 1)},
		{"SCHEDULER_MAX_HOLDS", WantCount, count(&s.MaxHolds, 1)},
		{"SCHEDULER_EMAILS_PER_DAY", WantCount, count(&s.EmailsPerDay, 1)},
		{"SCHEDULER_SITE_URL", WantSite, text(&s.SiteURL, validSite)},
	} {
		v, ok := lookup(item.name)
		if !ok || v == "" {
			return Settings{}, &MissingError{item.name}
		}
		if !item.set(v) {
			if item.name == "SCHEDULER_MEET_URL" || item.name == "SCHEDULER_GOOGLE_KEY" {
				v = Hidden
			}
			return Settings{}, &Error{item.name, v, item.want}
		}
	}
	return s, nil
}

func text(field *string, valid func(string) bool) func(string) bool {
	return func(v string) bool {
		*field = v
		return valid(v)
	}
}

func count(field *int, least int) func(string) bool {
	return func(v string) bool {
		n, ok := whole(v, maxCount)
		*field = n
		return ok && n >= least
	}
}

// whole reads a number up to limit in decimal, without sign or leading zero.
func whole(v string, limit int) (int, bool) {
	n, err := strconv.Atoi(v)
	return n, err == nil && strconv.Itoa(n) == v && n >= 0 && n <= limit
}

func (s *Settings) setDrain(v string) bool {
	if v == "" {
		s.DrainSeconds = defaultDrain
		return true
	}
	if v[0] == '0' || len(digits(v)) != len(v) {
		return false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		n = math.MaxInt64
	}
	s.DrainSeconds = n
	return true
}

func (s *Settings) setHours(v string) bool {
	from, to, found := strings.Cut(v, "-")
	a, okA := whole(from, 24)
	b, okB := whole(to, 24)
	s.OpenHour, s.CloseHour = a, b
	return found && okA && okB && a < b
}

func (s *Settings) setDays(v string) bool {
	from, to, _ := strings.Cut(v, "-")
	a, b := slices.Index(week, from), slices.Index(week, to)
	s.FirstDay, s.LastDay = weekday(a), weekday(b)
	return a >= 0 && a <= b
}

// weekday is the day i days after a Monday.
func weekday(i int) time.Weekday { return time.Weekday((i + 1) % 7) }

func (s *Settings) setKey(v string) bool {
	key, err := google.ParseKey(v)
	s.GoogleKey = key
	return err == nil
}

func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

func validName(s string) bool { return strings.TrimSpace(s) != "" && !hasControl(s) }

func validPhone(s string) bool {
	n := len(digits(s))
	return !hasControl(s) && n >= 10 && n <= 15
}

func validZone(s string) bool {
	_, ok := when.Zone(s)
	return ok
}

func validURL(s string) bool {
	if !printable(s) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != ""
}

// validSite takes only an address whose origin is spelled as a browser spells
// one, since origins are compared byte for byte.
func validSite(s string) bool {
	if !printable(s) || !strings.HasPrefix(s, "https://") || !strings.HasSuffix(s, "/") || strings.ContainsAny(s, `?#@\`) {
		return false
	}
	host := siteHost(s)
	return host != "" && strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789-.") == ""
}

// siteHost is the host of an address, empty when it cannot be read.
func siteHost(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return u.Host
}

// ValidEmail reports whether s is a bare email address scheduler can write to.
func ValidEmail(s string) bool {
	if len(s) > maxEmail || !printable(s) || strings.Count(s, "@") != 1 {
		return false
	}
	_, domain, _ := strings.Cut(s, "@")
	if len(domain) < 3 || !strings.Contains(domain[1:len(domain)-1], ".") {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s
}

func printable(s string) bool {
	for _, b := range []byte(s) {
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

// Drain converts the drain seconds to a duration, the longest when they overflow one.
func (s Settings) Drain() time.Duration {
	if s.DrainSeconds > math.MaxInt64/int64(time.Second) {
		return math.MaxInt64
	}
	return time.Duration(s.DrainSeconds) * time.Second
}

// Notice is how many days after today, in the owner's zone, an hour's date must
// be for a visitor to book it.
func (s Settings) Notice() when.Notice { return when.Notice{Days: s.NoticeDays, Zone: s.Location()} }

// SiteOrigin returns the origin of the owner's site, as a browser spells it.
func (s Settings) SiteOrigin() string { return "https://" + siteHost(s.SiteURL) }

// Location returns the owner's zone, or UTC for settings Read did not accept.
func (s Settings) Location() *time.Location {
	if l, ok := when.Zone(s.TimeZone); ok {
		return l
	}
	return time.UTC
}

// IsOwner reports whether c is the owner, signed in.
func (s Settings) IsOwner(c identity.Caller) bool {
	return c.UserID != "" && strings.EqualFold(c.Email, s.OwnerEmail)
}

// Owner returns the owner as visitors see him.
func (s Settings) Owner() Owner {
	d := digits(s.OwnerPhone)
	if len(d) == 10 {
		d = "1" + d
	}
	return Owner{Name: s.OwnerName, Email: s.OwnerEmail, Phone: s.OwnerPhone, PhoneDial: "+" + d}
}

// Dial returns a phone number as it is dialled, with no guess at a country.
func Dial(phone string) string {
	d := digits(phone)
	if strings.HasPrefix(strings.TrimSpace(phone), "+") {
		return "+" + d
	}
	return d
}
