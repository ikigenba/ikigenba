package settings_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// keyText is a key as Google hands one over, made for this run.
var keyText = sync.OnceValue(func() string {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		panic(err)
	}
	text, err := json.Marshal(map[string]string{
		"client_email": "signer@service.example.com", "private_key_id": "made-up-key-id",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	if err != nil {
		panic(err)
	}
	return string(text)
})

func valid() map[string]string {
	return map[string]string{
		"SCHEDULER_OWNER_NAME":        "Sam Owner",
		"SCHEDULER_OWNER_EMAIL":       "sam@example.com",
		"SCHEDULER_OWNER_PHONE":       "(218) 555-0100",
		"SCHEDULER_MEET_URL":          "https://meet.example.com/abc-defg-hij",
		"SCHEDULER_HOURS":             "9-17",
		"SCHEDULER_DAYS":              "tuesday-saturday",
		"SCHEDULER_TIME_ZONE":         "America/Chicago",
		"SCHEDULER_GOOGLE_ACCOUNT":    "calendar@example.com",
		"SCHEDULER_GOOGLE_KEY":        keyText(),
		"SCHEDULER_NOTICE_DAYS":       "2",
		"SCHEDULER_REQUESTS_PER_HOUR": "5",
		"SCHEDULER_MAX_HOLDS":         "10",
		"SCHEDULER_EMAILS_PER_DAY":    "50",
		"SCHEDULER_SITE_URL":          "https://example.com/schedule/",
	}
}

// read reads valid settings but for one.
func read(name, value string) (settings.Settings, error) {
	env := valid()
	env[name] = value
	return settings.Read(func(key string) (string, bool) { v, ok := env[key]; return v, ok })
}

// R-8KD0-ZCPE
func TestSettingsFields(t *testing.T) {
	// Assigning to an unnamed struct holds the fields to these names, types and order.
	var s struct {
		DrainSeconds                                        int64
		OwnerName, OwnerEmail, OwnerPhone, MeetURL          string
		OpenHour, CloseHour                                 int
		FirstDay, LastDay                                   time.Weekday
		TimeZone, GoogleAccount                             string
		GoogleKey                                           google.Key
		NoticeDays, RequestsPerHour, MaxHolds, EmailsPerDay int
		SiteURL                                             string
	} = settings.Settings{SiteURL: "https://example.com/"}
	if s.SiteURL != "https://example.com/" {
		t.Fatal(s.SiteURL)
	}
}

// R-FFDY-DI0H
func TestDeclarations(t *testing.T) {
	if _, err := read("DRAIN_SECONDS", "5"); err != nil {
		t.Fatal(err)
	}
	var refused struct{ Name, Value, Want string } = settings.Error{Name: "n", Value: "v", Want: "w"}
	var missing struct{ Name string } = settings.MissingError{Name: "n"}
	if refused.Name != "n" || refused.Value != "v" || refused.Want != "w" || missing.Name != "n" {
		t.Fatal("fields")
	}
	for _, err := range []error{&settings.Error{Name: "n"}, &settings.MissingError{Name: "n"}} {
		if err.Error() == "" {
			t.Fatal("no text")
		}
	}
	const hidden = settings.Hidden
	if hidden != "[secret]" {
		t.Fatal(hidden)
	}
}

// R-BGBC-8PYQ
func TestAcceptedValues(t *testing.T) {
	for _, tc := range []struct {
		names             []string
		accepted, refused []string
	}{
		{[]string{"SCHEDULER_OWNER_NAME"}, []string{"Zoë O'Neil"}, []string{" "}},
		{
			[]string{"SCHEDULER_OWNER_PHONE"},
			[]string{"(218) 555-0100", "+123456789012345"},
			[]string{"218555010", "1234567890123456"},
		},
		{[]string{"SCHEDULER_OWNER_EMAIL", "SCHEDULER_GOOGLE_ACCOUNT"}, []string{"dana@example.com"}, []string{"dana@example"}},
		{
			[]string{"SCHEDULER_MEET_URL"},
			[]string{"https://meet.example.com/abc-defg-hij"},
			[]string{"http://meet.example.com/a", "meet.example.com/a", "https:///a"},
		},
		{
			[]string{"SCHEDULER_SITE_URL"},
			[]string{"https://example.com/schedule/", "https://example.com/"},
			[]string{
				"http://example.com/schedule/", "https:///schedule/", "https://example.com/schedule", "HTTPS://example.com/schedule/",
				"https://Example.com/schedule/", "https://example.com:8443/schedule/", "https://example.com/schedule/?a=/", "https://example.com/schedule/#/",
			},
		},
		{
			[]string{"SCHEDULER_HOURS"},
			[]string{"9-17", "0-24"},
			[]string{"17-9", "9-9", "9-25", "-1-5", "9", "a-b"},
		},
		{
			[]string{"SCHEDULER_DAYS"},
			[]string{"monday-friday", "tuesday-tuesday", "saturday-sunday", "monday-sunday"},
			[]string{"friday-monday", "sunday-monday", "Monday-Friday", "mon-fri", "monday"},
		},
		{[]string{"SCHEDULER_TIME_ZONE"}, []string{"America/Chicago"}, []string{"America/Nowhere", "Local"}},
		{[]string{"SCHEDULER_GOOGLE_KEY"}, []string{keyText()}, []string{"{}", "made-up words"}},
		{
			[]string{"DRAIN_SECONDS", "SCHEDULER_REQUESTS_PER_HOUR", "SCHEDULER_MAX_HOLDS", "SCHEDULER_EMAILS_PER_DAY"},
			[]string{"1", "70"},
			[]string{"0", "-1", "1.5", "x"},
		},
		{[]string{"SCHEDULER_NOTICE_DAYS"}, []string{"0", "2"}, []string{"-1", "1.5", "x"}},
	} {
		for _, name := range tc.names {
			for _, v := range tc.accepted {
				if _, err := read(name, v); err != nil {
					t.Errorf("%s %q refused: %v", name, v, err)
				}
			}
			for _, v := range tc.refused {
				_, err := read(name, v)
				var refused *settings.Error
				if !errors.As(err, &refused) || refused.Name != name {
					t.Errorf("%s %q: %v", name, v, err)
				}
			}
		}
	}
}

// R-QL9S-YD1R
func TestValidEmail(t *testing.T) {
	// A long address in labels of 63 bytes or fewer, padded to an exact length.
	long := func(n int) string {
		s := "dana@" + strings.Repeat(strings.Repeat("a", 60)+".", 4)
		return s + strings.Repeat("b", n-len(s))
	}
	for _, s := range []string{"dana+x@mail.example.com", "d@a.b", "dana@[1.2.3.4]", long(254)} {
		if !settings.ValidEmail(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{
		long(255), "dana @example.com", "dana\x7f@example.com", "dana@exämple.com", "dana@example.com\r\nBcc:x@example.com",
		"dana", "dana@@example.com", "dana@example", "dana@.com", "dana@example.",
		"dana@example..com", "dana@example.com(Dana)", "<dana@example.com>",
	} {
		if settings.ValidEmail(s) {
			t.Errorf("%q accepted", s)
		}
	}
	// Any byte in either part, a second @ among them.
	for c := range 256 {
		for _, s := range []string{"da" + string([]byte{byte(c)}) + "na@example.com", "dana@ex" + string([]byte{byte(c)}) + "ample.com"} {
			a, err := mail.ParseAddress(s)
			want := c >= 0x21 && c <= 0x7e && c != '@' && err == nil && a.Name == "" && a.Address == s
			if got := settings.ValidEmail(s); got != want {
				t.Errorf("%q: %v, want %v", s, got, want)
			}
		}
	}
}

// R-LJS6-W2VI
func TestMethods(t *testing.T) {
	s := settings.Settings{
		DrainSeconds: 7, OwnerName: "Sam Owner", OwnerEmail: "sam@example.com", OwnerPhone: "(218) 555-0100",
		TimeZone: "America/Chicago", NoticeDays: 2, SiteURL: "https://example.com/schedule/",
	}
	if got := s.Drain(); got != 7*time.Second {
		t.Error(got)
	}
	if got := s.Location().String(); got != "America/Chicago" {
		t.Error(got)
	}
	for _, notice := range []when.Notice{s.Notice()} {
		if notice.Days != 2 || notice.Zone.String() != "America/Chicago" {
			t.Error(notice)
		}
	}
	if got := s.SiteOrigin(); got != "https://example.com" {
		t.Error(got)
	}
	var owner struct{ Name, Email, Phone, PhoneDial string } = s.Owner()
	if owner != (settings.Owner{Name: "Sam Owner", Email: "sam@example.com", Phone: "(218) 555-0100", PhoneDial: "+12185550100"}) {
		t.Errorf("%+v", owner)
	}
	if got := (settings.Settings{OwnerPhone: "44 20 7946 0000"}).Owner().PhoneDial; got != "+442079460000" {
		t.Error(got)
	}
	for phone, dial := range map[string]string{
		"+44 20 7946 0000": "+442079460000", "218-555-0142": "2185550142", "218+555": "218555",
	} {
		if got := settings.Dial(phone); got != dial {
			t.Errorf("%q: %q, want %q", phone, got, dial)
		}
	}
}

// R-QIU0-6TKD
func TestIsOwner(t *testing.T) {
	s := settings.Settings{OwnerEmail: "sam@example.com"}
	for caller, want := range map[identity.Caller]bool{
		{UserID: "u1", Email: "sam@example.com"}:  true,
		{UserID: "u1", Email: "SAM@Example.com"}:  true,
		{Email: "sam@example.com"}:                false,
		{UserID: "u1", Email: "dana@example.com"}: false,
		{UserID: "u1"}: false,
	} {
		if got := s.IsOwner(caller); got != want {
			t.Errorf("%+v: %v", caller, got)
		}
	}
}
