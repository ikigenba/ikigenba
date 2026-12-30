package settings_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

var order = []string{
	"DRAIN_SECONDS", "SCHEDULER_OWNER_NAME", "SCHEDULER_OWNER_EMAIL", "SCHEDULER_OWNER_PHONE", "SCHEDULER_MEET_URL",
	"SCHEDULER_HOURS", "SCHEDULER_DAYS", "SCHEDULER_TIME_ZONE", "SCHEDULER_GOOGLE_ACCOUNT", "SCHEDULER_GOOGLE_KEY",
	"SCHEDULER_NOTICE_DAYS", "SCHEDULER_REQUESTS_PER_HOUR", "SCHEDULER_MAX_HOLDS", "SCHEDULER_EMAILS_PER_DAY",
	"SCHEDULER_SITE_URL",
}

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

func want() settings.Settings {
	return settings.Settings{
		DrainSeconds: 5, OwnerName: "Sam Owner", OwnerEmail: "sam@example.com", OwnerPhone: "(218) 555-0100",
		MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17,
		FirstDay: time.Tuesday, LastDay: time.Saturday, TimeZone: "America/Chicago",
		GoogleAccount: "calendar@example.com",
		NoticeDays:    2, RequestsPerHour: 5, MaxHolds: 10, EmailsPerDay: 50,
		SiteURL: "https://example.com/schedule/",
	}
}

func in(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func with(name, value string) map[string]string {
	env := valid()
	env[name] = value
	return env
}

// accepts reads valid settings but for one.
func accepts(t *testing.T, name, value string) settings.Settings {
	t.Helper()
	s, err := settings.Read(in(with(name, value)))
	if err != nil {
		t.Errorf("%s %q refused: %v", name, value, err)
	}
	return s
}

func secret(name string) bool {
	return name == "SCHEDULER_MEET_URL" || name == "SCHEDULER_GOOGLE_KEY"
}

func refuses(t *testing.T, name, value, wanted string) {
	t.Helper()
	_, err := settings.Read(in(with(name, value)))
	shown := value
	if secret(name) {
		shown = settings.Hidden
	}
	var e *settings.Error
	if !errors.As(err, &e) || *e != (settings.Error{Name: name, Value: shown, Want: wanted}) {
		t.Errorf("%s %q: %#v", name, value, err)
	}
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
	}
	got, err := settings.Read(in(valid()))
	s = got
	if err != nil {
		t.Fatal(err)
	}
	s.GoogleKey = google.Key{}
	if s != want() {
		t.Fatalf("%+v", s)
	}
}

// R-FFDY-DI0H
func TestDeclarations(t *testing.T) {
	if _, err := settings.Read(in(valid())); err != nil {
		t.Fatal(err)
	}
	var refused struct{ Name, Value, Want string } = settings.Error{Name: "n", Value: "v", Want: "w"}
	var missing struct{ Name string } = settings.MissingError{Name: "n"}
	if refused.Name != "n" || refused.Value != "v" || refused.Want != "w" || missing.Name != "n" {
		t.Fatal("fields")
	}
	for _, err := range []error{&settings.Error{}, &settings.MissingError{}} {
		if err.Error() == "" {
			t.Fatal("no text")
		}
	}
	const hidden = settings.Hidden
	if hidden != "[secret]" {
		t.Fatal(hidden)
	}
}

// R-WYPF-7FCB
func TestWants(t *testing.T) {
	const all = settings.WantSeconds + settings.WantName + settings.WantEmail + settings.WantPhone +
		settings.WantURL + settings.WantHours + settings.WantDays + settings.WantZone + settings.WantKey +
		settings.WantNotice + settings.WantCount + settings.WantSite
	if strings.Contains(all, "\n") {
		t.Fatal("a newline")
	}
	for _, w := range []string{
		settings.WantSeconds, settings.WantName, settings.WantEmail, settings.WantPhone,
		settings.WantURL, settings.WantHours, settings.WantDays, settings.WantZone, settings.WantKey,
		settings.WantNotice, settings.WantCount, settings.WantSite,
	} {
		if w == "" {
			t.Fatal("empty")
		}
	}
}

// R-8LKX-D4G3
func TestReadOrderAndFirstError(t *testing.T) {
	var keys []string
	_, err := settings.Read(func(k string) (string, bool) { keys = append(keys, k); return in(valid())(k) })
	if err != nil || !reflect.DeepEqual(keys, order) {
		t.Fatal(keys, err)
	}

	// Each value is refused by its variable's own rule. Everything after the
	// variable under test is bad as well, so only the first can be reported.
	bad := map[string][2]string{
		"DRAIN_SECONDS":               {"0", settings.WantSeconds},
		"SCHEDULER_OWNER_NAME":        {" ", settings.WantName},
		"SCHEDULER_OWNER_EMAIL":       {"sam", settings.WantEmail},
		"SCHEDULER_OWNER_PHONE":       {"555", settings.WantPhone},
		"SCHEDULER_MEET_URL":          {"http://meet.example.com/private", settings.WantURL},
		"SCHEDULER_HOURS":             {"17-9", settings.WantHours},
		"SCHEDULER_DAYS":              {"friday-monday", settings.WantDays},
		"SCHEDULER_TIME_ZONE":         {"Nowhere", settings.WantZone},
		"SCHEDULER_GOOGLE_ACCOUNT":    {"calendar", settings.WantEmail},
		"SCHEDULER_GOOGLE_KEY":        {"made-up words", settings.WantKey},
		"SCHEDULER_NOTICE_DAYS":       {"-1", settings.WantNotice},
		"SCHEDULER_REQUESTS_PER_HOUR": {"0", settings.WantCount},
		"SCHEDULER_MAX_HOLDS":         {"none", settings.WantCount},
		"SCHEDULER_EMAILS_PER_DAY":    {"-1", settings.WantCount},
		"SCHEDULER_SITE_URL":          {"https://example.com/schedule", settings.WantSite},
	}
	for i, name := range order {
		env := valid()
		for _, later := range order[i:] {
			env[later] = bad[later][0]
		}
		_, err := settings.Read(in(env))
		expected := settings.Error{Name: name, Value: bad[name][0], Want: bad[name][1]}
		if secret(name) {
			expected.Value = settings.Hidden
		}
		var refused *settings.Error
		if !errors.As(err, &refused) || *refused != expected {
			t.Errorf("%s: %#v", name, err)
		}
		if name == "DRAIN_SECONDS" {
			continue
		}
		for _, unset := range []bool{true, false} {
			env[name] = ""
			if unset {
				delete(env, name)
			}
			_, err := settings.Read(in(env))
			var missing *settings.MissingError
			if !errors.As(err, &missing) || missing.Name != name {
				t.Errorf("%s missing: %#v", name, err)
			}
		}
	}
}

// R-4UEJ-3TL8
func TestErrorText(t *testing.T) {
	if got := (&settings.MissingError{Name: "SOME_NAME"}).Error(); got != "SOME_NAME is not set" {
		t.Fatal(got)
	}
	if got := (&settings.Error{Name: "SOME_NAME", Value: "it", Want: "that"}).Error(); got != "SOME_NAME is 'it', not that" {
		t.Fatal(got)
	}
	for _, secret := range []string{"http://meet.example.com/private", "https://meet.example.com/private%zz", "private words"} {
		_, err := settings.Read(in(with("SCHEDULER_MEET_URL", secret)))
		if err == nil || err.Error() != "SCHEDULER_MEET_URL is '"+settings.Hidden+"', not "+settings.WantURL {
			t.Fatalf("%v", err)
		}
	}
	for _, secret := range []string{keyText()[1:], keyText()[:len(keyText())-1], "private words"} {
		_, err := settings.Read(in(with("SCHEDULER_GOOGLE_KEY", secret)))
		if err == nil || err.Error() != "SCHEDULER_GOOGLE_KEY is '"+settings.Hidden+"', not "+settings.WantKey {
			t.Fatal("the text is another")
		}
	}
}

// R-4OB1-6YVR
func TestGoogleKey(t *testing.T) {
	key, err := google.ParseKey(keyText())
	if err != nil {
		t.Fatal(err)
	}
	got := accepts(t, "SCHEDULER_GOOGLE_KEY", keyText()).GoogleKey
	if got.Email != key.Email || got.ID != key.ID || !key.Private.Equal(got.Private) {
		t.Error("another key")
	}
	for _, v := range []string{keyText()[:len(keyText())/2], "{}", " ", keyText() + keyText()} {
		if _, err := google.ParseKey(v); err == nil {
			t.Fatal("a key that is accepted")
		}
		refuses(t, "SCHEDULER_GOOGLE_KEY", v, settings.WantKey)
	}
}

// R-FK9J-WKZ9
func TestDrainSeconds(t *testing.T) {
	if s := accepts(t, "DRAIN_SECONDS", ""); s.DrainSeconds != 5 {
		t.Fatal(s.DrainSeconds)
	}
	if s, err := settings.Read(in(valid())); err != nil || s.DrainSeconds != 5 {
		t.Fatal(s.DrainSeconds, err)
	}
	for v, n := range map[string]int64{
		"1": 1, "5": 5, "120": 120, "9223372036854775807": math.MaxInt64, "9223372036854775808": math.MaxInt64,
		"99999999999999999999999999999999": math.MaxInt64,
	} {
		if s := accepts(t, "DRAIN_SECONDS", v); s.DrainSeconds != n {
			t.Errorf("%q: %d", v, s.DrainSeconds)
		}
	}
	for _, v := range []string{"0", "05", "-1", "+5", "2.5", "5s", "1e3", " 5", "5 ", "5\n", "x", "٥", "5\xff"} {
		refuses(t, "DRAIN_SECONDS", v, settings.WantSeconds)
	}
}

// R-4VMF-HLBX
func TestOwnerAccountAndLink(t *testing.T) {
	for _, v := range []string{"Sam", " Sam Owner ", "Zoë O'Neil", "李"} {
		if s := accepts(t, "SCHEDULER_OWNER_NAME", v); s.OwnerName != v {
			t.Errorf("%q", s.OwnerName)
		}
	}
	for _, v := range []string{" ", "\u00a0 ", "Sam\nOwner", "Sam\tOwner", "Sam\x00", "Sam\u0085"} {
		refuses(t, "SCHEDULER_OWNER_NAME", v, settings.WantName)
	}

	emails := map[string]func(settings.Settings) string{
		"SCHEDULER_OWNER_EMAIL":    func(s settings.Settings) string { return s.OwnerEmail },
		"SCHEDULER_GOOGLE_ACCOUNT": func(s settings.Settings) string { return s.GoogleAccount },
	}
	for name, field := range emails {
		if s := accepts(t, name, "Dana+x@mail.example.com"); field(s) != "Dana+x@mail.example.com" {
			t.Errorf("%s: %q", name, field(s))
		}
		for _, v := range []string{"dana", "dana@example", "Dana <dana@example.com>", " dana@example.com"} {
			refuses(t, name, v, settings.WantEmail)
		}
	}

	for _, v := range []string{"2185550100", "+1 (218) 555-0100", "+44 20 7946 0000", "123456789012345", "218-555-0100 ext"} {
		if s := accepts(t, "SCHEDULER_OWNER_PHONE", v); s.OwnerPhone != v {
			t.Errorf("%q", s.OwnerPhone)
		}
	}
	for _, v := range []string{"218555010", "1234567890123456", "218555\n0100", "218\t5550100", "٢١٨٥٥٥٠١٠٠"} {
		refuses(t, "SCHEDULER_OWNER_PHONE", v, settings.WantPhone)
	}

	for _, v := range []string{"https://meet.example.com/abc-defg-hij", "https://meet.example.com:8443/?a=b", "HTTPS://meet.example.com"} {
		if s := accepts(t, "SCHEDULER_MEET_URL", v); s.MeetURL != v {
			t.Errorf("%q", s.MeetURL)
		}
	}
	for _, v := range []string{
		"http://meet.example.com/a", "meet.example.com/a", "//meet.example.com/a", "https:///a", "https:a", "https://",
		"https://meet.example.com/a b", " https://meet.example.com/", "https://meet.example.com/\n", "https://meet.example.com/é",
		"https://meet.example.com/\x7f", "https://meet.example.com/%zz",
	} {
		refuses(t, "SCHEDULER_MEET_URL", v, settings.WantURL)
	}
}

// R-FMPC-O4GN
func TestHoursZoneAndCounts(t *testing.T) {
	for v, hours := range map[string][2]int{"9-17": {9, 17}, "0-24": {0, 24}, "0-1": {0, 1}, "23-24": {23, 24}} {
		if s := accepts(t, "SCHEDULER_HOURS", v); s.OpenHour != hours[0] || s.CloseHour != hours[1] {
			t.Errorf("%q: %d %d", v, s.OpenHour, s.CloseHour)
		}
	}
	for _, v := range []string{
		"17-9", "9-25", "09-17", "9", "9-9", "9-", "-17", "-", "-1-5", "9-17-20", "+9-17", "9-+17", "9-017", "00-5",
		"9 - 17", " 9-17", "9-17 ", "9–17", "9.0-17", "a-b", "24-25",
	} {
		refuses(t, "SCHEDULER_HOURS", v, settings.WantHours)
	}

	for _, v := range []string{"America/Chicago", "Europe/London", "UTC"} {
		if s := accepts(t, "SCHEDULER_TIME_ZONE", v); s.TimeZone != v {
			t.Errorf("%q", s.TimeZone)
		}
	}
	for _, v := range []string{"Local", "Central Time", "America/Nowhere", " UTC"} {
		refuses(t, "SCHEDULER_TIME_ZONE", v, settings.WantZone)
	}

	for name, field := range map[string]func(settings.Settings) int{
		"SCHEDULER_REQUESTS_PER_HOUR": func(s settings.Settings) int { return s.RequestsPerHour },
		"SCHEDULER_MAX_HOLDS":         func(s settings.Settings) int { return s.MaxHolds },
		"SCHEDULER_EMAILS_PER_DAY":    func(s settings.Settings) int { return s.EmailsPerDay },
	} {
		for v, n := range map[string]int{"1": 1, "70": 70, "1000000": 1000000} {
			if s := accepts(t, name, v); field(s) != n {
				t.Errorf("%s %q: %d", name, v, field(s))
			}
		}
		for _, v := range []string{"0", "1000001", "99999999999999999999", "-1", "+1", "01", "1.5", "1e3", "1_000", " 1", "1 ", "x"} {
			refuses(t, name, v, settings.WantCount)
		}
	}
}

// R-C6IB-3GX3
func TestDays(t *testing.T) {
	names := []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}
	days := []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}
	for a := range names {
		for b := range names {
			v := names[a] + "-" + names[b]
			if a > b {
				refuses(t, "SCHEDULER_DAYS", v, settings.WantDays)
				continue
			}
			if s := accepts(t, "SCHEDULER_DAYS", v); s.FirstDay != days[a] || s.LastDay != days[b] {
				t.Errorf("%q: %v %v", v, s.FirstDay, s.LastDay)
			}
		}
	}
	for _, v := range []string{
		"Monday-Friday", "monday", "monday-", "-friday", "-", "monday-friday-sunday", "monday-Friday", "mon-fri", "1-5",
		"monday - friday", " monday-friday", "monday-friday ", "monday–friday", "monday-noday", "noday-friday", "noday-noday",
	} {
		refuses(t, "SCHEDULER_DAYS", v, settings.WantDays)
	}
}

// R-8O0Q-4NXH
func TestNotice(t *testing.T) {
	for v, n := range map[string]int{"2": 2, "0": 0, "1": 1, "1000000": 1000000} {
		s := accepts(t, "SCHEDULER_NOTICE_DAYS", v)
		if s.NoticeDays != n || s.Notice().Days != n {
			t.Errorf("%q: %d %v", v, s.NoticeDays, s.Notice())
		}
	}
	for _, v := range []string{"02", "-1", "1.5", "00", "-0", "+1", "1000001", "99999999999999999999", "1e3", "1_000", " 1", "1 ", "2d", "x"} {
		refuses(t, "SCHEDULER_NOTICE_DAYS", v, settings.WantNotice)
	}

	func(func(settings.Settings) when.Notice) {}(settings.Settings.Notice)
	at := time.Date(2027, 1, 4, 16, 0, 0, 0, time.UTC)
	for zone, clock := range map[string]string{"America/Chicago": "10:00", "Asia/Kolkata": "21:30"} {
		notice := accepts(t, "SCHEDULER_TIME_ZONE", zone).Notice()
		if notice.Days != 2 || notice.Zone.String() != zone || at.In(notice.Zone).Format("15:04") != clock {
			t.Errorf("%s: %+v", zone, notice)
		}
	}
}

// R-X2D4-CQKE
func TestSite(t *testing.T) {
	for v, origin := range map[string]string{
		"https://example.com/schedule/":       "https://example.com",
		"https://example.com/":                "https://example.com",
		"https://a-1.example.com/a/b%20c/&=/": "https://a-1.example.com",
		"https://192.0.2.1/":                  "https://192.0.2.1",
	} {
		if s := accepts(t, "SCHEDULER_SITE_URL", v); s.SiteURL != v || s.SiteOrigin() != origin {
			t.Errorf("%q: %q from %q", v, s.SiteURL, s.SiteOrigin())
		}
	}
	for _, v := range []string{
		"https://example.com/schedule", "https://example.com", "http://example.com/schedule/", "HTTPS://example.com/schedule/", "//example.com/schedule/",
		"https:/example.com/", "https://", "https:///schedule/", "https://Example.com/schedule/", "https://example.com:8443/schedule/", "https://example.com:/schedule/",
		"https://[::1]/schedule/", "https://under_score.example.com/", "https://ex%61mple.com/", "https://example.com/%zz/",
		"https://example.com/schedule/?a=/", "https://example.com/schedule/#/", "https://dana@example.com/schedule/", "https://example.com/dana@/", `https://example.com/a\b/`,
		"https://example.com/a b/", " https://example.com/", "https://example.com/\n", "https://example.com/\x7f/", "https://exämple.com/", "https://example.com/é/",
	} {
		refuses(t, "SCHEDULER_SITE_URL", v, settings.WantSite)
	}
}

// R-FNX9-1W7C
func TestValidEmail(t *testing.T) {
	// A long address in labels of 63 bytes or fewer, padded to an exact length.
	long := func(n int) string {
		s := "dana@" + strings.Repeat(strings.Repeat("a", 60)+".", 4)
		return s + strings.Repeat("b", n-len(s))
	}
	for _, s := range []string{"dana@example.com", "dana+x@mail.example.com", "Dana.O'Neil@Example.COM", "d@a.b", long(254)} {
		if !settings.ValidEmail(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{
		"", "@", "dana", "dana@example", "dana@.com", "dana@example.", "dana@example.com.", "dana@.", "dana@", "@example.com",
		"<dana@example.com>", "Dana <dana@example.com>", "a@example.com,b@example.com", "dana @example.com", "dana@example.com ",
		"dana@@example.com", "dana@example.com(Dana)", "dana@example..com", ".dana@example.com", "dana@exämple.com",
		"dana@example.com\r\nBcc:x@example.com", "dana\x7f@example.com", `"dana"@example.com`, long(255),
	} {
		if settings.ValidEmail(s) {
			t.Errorf("%q accepted", s)
		}
	}
}

// R-FP55-FNY1
func TestDrainLocationAndOwner(t *testing.T) {
	const most = math.MaxInt64 / int64(time.Second)
	for n, d := range map[int64]time.Duration{
		5: 5 * time.Second, most: time.Duration(most) * time.Second, most + 1: math.MaxInt64, math.MaxInt64: math.MaxInt64,
	} {
		if got := (settings.Settings{DrainSeconds: n}).Drain(); got != d {
			t.Errorf("%d: %v", n, got)
		}
	}

	at := time.Date(2027, 1, 4, 16, 0, 0, 0, time.UTC)
	for zone, clock := range map[string]string{"America/Chicago": "10:00", "Asia/Kolkata": "21:30"} {
		l := settings.Settings{TimeZone: zone}.Location()
		if l.String() != zone || at.In(l).Format("15:04") != clock {
			t.Errorf("%s: %v", zone, l)
		}
	}

	s := want()
	for _, tc := range []struct {
		caller identity.Caller
		owner  bool
	}{
		{identity.Caller{UserID: "u1", Email: "sam@example.com"}, true},
		{identity.Caller{UserID: "u2", Email: "SAM@Example.com"}, true},
		{identity.Caller{Email: "sam@example.com"}, false},
		{identity.Caller{UserID: "u1", Email: "sending@example.com"}, false},
		{identity.Caller{UserID: "u1", Email: " sam@example.com"}, false},
		{identity.Caller{UserID: "u1"}, false},
		{identity.Caller{}, false},
	} {
		if got := s.IsOwner(tc.caller); got != tc.owner {
			t.Errorf("%+v: %v", tc.caller, got)
		}
	}
}

// R-FQD1-TFOQ
func TestOwner(t *testing.T) {
	var got struct{ Name, Email, Phone, PhoneDial string } = want().Owner()
	if got != (settings.Owner{Name: "Sam Owner", Email: "sam@example.com", Phone: "(218) 555-0100", PhoneDial: "+12185550100"}) {
		t.Fatalf("%+v", got)
	}
	for phone, dial := range map[string]string{
		"1-218-555-0100": "+12185550100", "+44 20 7946 0000": "+442079460000", "218.555.0100": "+12185550100",
	} {
		if got := (settings.Settings{OwnerPhone: phone}).Owner().PhoneDial; got != dial {
			t.Errorf("%q: %q", phone, got)
		}
	}
}

// R-FRKY-77FF
func TestDial(t *testing.T) {
	for phone, dial := range map[string]string{
		"+44 20 7946 0000": "+442079460000", "218-555-0142": "2185550142", " \t+1 (218) 555-0142": "+12185550142",
		"(+1) 218": "1218", "218+555": "218555", "٢18": "18", "": "",
	} {
		if got := settings.Dial(phone); got != dial {
			t.Errorf("%q: %q, want %q", phone, got, dial)
		}
	}
}
