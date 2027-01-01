// Package settings reads the service's runtime settings.
package settings

import (
	"math"
	"net/url"
	"strconv"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// WantSeconds describes accepted numbers of seconds.
const WantSeconds string = "a positive whole number of seconds"

// WantURL describes accepted address values.
const WantURL string = "an absolute http or https URL with a host and printable ASCII without spaces"

// WantKey describes the accepted Google key.
const WantKey string = "a service account's key: a JSON object with client_email, private_key_id and private_key, an RSA key of at least 2048 bits"

// WantEmail describes the accepted account.
const WantEmail string = "an email address"

// Hidden stands in a refusal for the value of the Google key.
const Hidden = "[secret]"

// Settings holds the service's startup configuration.
type Settings struct {
	DrainSeconds                                                                                                                     int64
	DefaultDestination, LinkPrefix, GoogleKey, GoogleAccount, OwnerName, UnsubscribePage, GoogleTokenURL, GoogleSendURL, GoogleScope string
	GoogleTimeoutSeconds                                                                                                             int64
}

// Error identifies the first invalid setting.
type Error struct{ Name, Value, Want string }

func (e *Error) Error() string { return e.Name + " is '" + e.Value + "', not " + e.Want }

// Defaults returns the settings used when variables are absent or empty.
func Defaults() Settings {
	return Settings{5, "https://michaelgreenly.dev/", "https://michaelgreenly.dev/c/?t=", "", "mike@michaelgreenly.dev", "", "https://michaelgreenly.dev/unsubscribe/", "https://oauth2.googleapis.com/token", "https://gmail.googleapis.com/gmail/v1/users/me/messages/send", "https://www.googleapis.com/auth/gmail.send", 10}
}

// Read validates settings in their declared order.
func Read(lookup func(key string) (string, bool)) (Settings, error) {
	s := Defaults()
	if err := readSeconds(lookup, "DRAIN_SECONDS", &s.DrainSeconds); err != nil {
		return Settings{}, err
	}
	for _, item := range []struct {
		name  string
		field *string
		valid func(string) bool
		want  string
	}{
		{"CAMPAIGNS_DEFAULT_DESTINATION", &s.DefaultDestination, validURL, WantURL},
		{"CAMPAIGNS_LINK_PREFIX", &s.LinkPrefix, validURL, WantURL},
		{"CAMPAIGNS_GOOGLE_KEY", &s.GoogleKey, email.ValidKey, WantKey},
		{"CAMPAIGNS_GOOGLE_ACCOUNT", &s.GoogleAccount, store.ValidAddress, WantEmail},
		{"CAMPAIGNS_OWNER_NAME", &s.OwnerName, anything, ""},
		{"CAMPAIGNS_UNSUBSCRIBE_PAGE", &s.UnsubscribePage, validURL, WantURL},
		{"CAMPAIGNS_GOOGLE_TOKEN_URL", &s.GoogleTokenURL, validURL, WantURL},
		{"CAMPAIGNS_GOOGLE_SEND_URL", &s.GoogleSendURL, validURL, WantURL},
		{"CAMPAIGNS_GOOGLE_SCOPE", &s.GoogleScope, anything, ""},
	} {
		v, ok := lookup(item.name)
		if !ok || v == "" {
			continue
		}
		if !item.valid(v) {
			if item.field == &s.GoogleKey {
				v = Hidden
			}
			return Settings{}, &Error{item.name, v, item.want}
		}
		*item.field = v
	}
	if err := readSeconds(lookup, "CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS", &s.GoogleTimeoutSeconds); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// readSeconds sets field to the seconds name gives, and leaves it when name is
// unset or empty.
func readSeconds(lookup func(key string) (string, bool), name string, field *int64) error {
	v, ok := lookup(name)
	if !ok || v == "" {
		return nil
	}
	valid := v[0] != '0'
	for _, b := range []byte(v) {
		if b < '0' || b > '9' {
			valid = false
		}
	}
	if !valid {
		return &Error{name, v, WantSeconds}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		n = math.MaxInt64
	}
	*field = n
	return nil
}

// anything accepts every value: the owner's name and the scope are never refused.
func anything(string) bool { return true }

func validURL(v string) bool {
	for _, b := range []byte(v) {
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// Drain is how long a stopping server waits for its requests.
func (s Settings) Drain() time.Duration { return duration(s.DrainSeconds) }

// GoogleTimeout is the longest one request to Google takes.
func (s Settings) GoogleTimeout() time.Duration { return duration(s.GoogleTimeoutSeconds) }

// duration converts seconds to a saturating duration.
func duration(seconds int64) time.Duration {
	if seconds > math.MaxInt64/int64(time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(seconds) * time.Second
}
