package settings_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"math"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/settings"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// order is every setting in the order they are read.
var order = []string{"DRAIN_SECONDS", "CAMPAIGNS_DEFAULT_DESTINATION", "CAMPAIGNS_LINK_PREFIX", "CAMPAIGNS_GOOGLE_KEY", "CAMPAIGNS_GOOGLE_ACCOUNT", "CAMPAIGNS_OWNER_NAME", "CAMPAIGNS_UNSUBSCRIBE_PAGE", "CAMPAIGNS_GOOGLE_TOKEN_URL", "CAMPAIGNS_GOOGLE_SEND_URL", "CAMPAIGNS_GOOGLE_SCOPE", "CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS"}

// googleKey is the members of a key made for the test.
func googleKey(t *testing.T) map[string]string {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"client_email": "sender@project.example.com", "private_key_id": "one", "private_key": pkcs8(t, private)}
}

// pkcs8 is a private key as a service account's key writes it.
func pkcs8(t *testing.T, private any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func object(t *testing.T, members map[string]string) string {
	t.Helper()
	text, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// lookup answers what values holds and nothing for any other key.
func lookup(values map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := values[k]
		return v, ok
	}
}

// accepts reports whether v is accepted for the setting, every other one unset.
func accepts(key, v string) bool {
	_, err := settings.Read(lookup(map[string]string{key: v}))
	return err == nil
}

// pages is every setting that is a page's address.
var pages = []string{"CAMPAIGNS_DEFAULT_DESTINATION", "CAMPAIGNS_LINK_PREFIX", "CAMPAIGNS_UNSUBSCRIBE_PAGE"}

// fields lists the fields of a struct type in order, each with its type.
func fields(typ reflect.Type) []string {
	var all []string
	for i := range typ.NumField() {
		all = append(all, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	return all
}

// R-OEPH-T266
func TestShape(t *testing.T) {
	want := []string{
		"DrainSeconds int64", "DefaultDestination string", "LinkPrefix string", "GoogleKey string", "GoogleAccount string", "OwnerName string", "UnsubscribePage string",
		"GoogleTokenURL string", "GoogleSendURL string", "GoogleScope string", "GoogleTimeoutSeconds int64",
	}
	if got := fields(reflect.TypeFor[settings.Settings]()); !slices.Equal(got, want) {
		t.Errorf("the fields of Settings are %q, want %q", got, want)
	}
	if got, want := fields(reflect.TypeFor[settings.Error]()), []string{"Name string", "Value string", "Want string"}; !slices.Equal(got, want) {
		t.Errorf("the fields of Error are %q, want %q", got, want)
	}
	// Each assignment compiles only for the exact signature.
	_ = struct {
		defaults func() settings.Settings
		read     func(func(string) (string, bool)) (settings.Settings, error)
		text     func(*settings.Error) string
		drain    func(settings.Settings) time.Duration
		timeout  func(settings.Settings) time.Duration
	}{settings.Defaults, settings.Read, (*settings.Error).Error, settings.Settings.Drain, settings.Settings.GoogleTimeout}
}

// R-OEPH-T266
func TestFieldsHoldTheirVariables(t *testing.T) {
	const access, send, scope = "https://google.example.test/access", "https://google.example.test/send", "https://google.example.test/scope"
	key := object(t, googleKey(t))
	got, err := settings.Read(lookup(map[string]string{
		"DRAIN_SECONDS":                    "7",
		"CAMPAIGNS_DEFAULT_DESTINATION":    "https://home.example.test/",
		"CAMPAIGNS_LINK_PREFIX":            "https://link.example.test/",
		"CAMPAIGNS_GOOGLE_KEY":             key,
		"CAMPAIGNS_GOOGLE_ACCOUNT":         "owner@example.com",
		"CAMPAIGNS_OWNER_NAME":             "Dana Example",
		"CAMPAIGNS_UNSUBSCRIBE_PAGE":       "https://leave.example.test/",
		"CAMPAIGNS_GOOGLE_TOKEN_URL":       access,
		"CAMPAIGNS_GOOGLE_SEND_URL":        send,
		"CAMPAIGNS_GOOGLE_SCOPE":           scope,
		"CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS": "8",
	}))
	want := settings.Settings{DrainSeconds: 7, DefaultDestination: "https://home.example.test/", LinkPrefix: "https://link.example.test/", GoogleKey: key, GoogleAccount: "owner@example.com", OwnerName: "Dana Example", UnsubscribePage: "https://leave.example.test/", GoogleTokenURL: access, GoogleSendURL: send, GoogleScope: scope, GoogleTimeoutSeconds: 8}
	if err != nil || got != want {
		t.Fatalf("a field does not hold its variable's value: %v", err)
	}
}

// R-5U6Y-NQXR R-OJL3-C54Y
func TestDefaults(t *testing.T) {
	const access, send, scope = "https://oauth2.googleapis.com/token", "https://gmail.googleapis.com/gmail/v1/users/me/messages/send", "https://www.googleapis.com/auth/gmail.send"
	want := settings.Settings{DrainSeconds: 5, DefaultDestination: "https://michaelgreenly.dev/", LinkPrefix: "https://michaelgreenly.dev/c/?t=", GoogleKey: "", GoogleAccount: "mike@michaelgreenly.dev", OwnerName: "", UnsubscribePage: "https://michaelgreenly.dev/unsubscribe/", GoogleTokenURL: access, GoogleSendURL: send, GoogleScope: scope, GoogleTimeoutSeconds: 10}
	for range 2 {
		got := settings.Defaults()
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

// R-OFXE-6TWV
func TestExplanations(t *testing.T) {
	const seconds, address, key, account, hidden = settings.WantSeconds, settings.WantURL, settings.WantKey, settings.WantEmail, settings.Hidden
	explained := map[string]bool{}
	for _, text := range []string{seconds, address, key, account} {
		if text == "" || strings.Contains(text, "\n") || explained[text] {
			t.Fatalf("invalid explanation %q", text)
		}
		explained[text] = true
	}
	if hidden != "[secret]" {
		t.Fatal(hidden)
	}
}

// R-OH5A-KLNK
func TestReadValues(t *testing.T) {
	key := object(t, googleKey(t))
	type fields = settings.Settings
	for _, tc := range []struct {
		name, value string
		set         func(*fields)
	}{
		{"DRAIN_SECONDS", "42", func(s *fields) { s.DrainSeconds = 42 }},
		{"DRAIN_SECONDS", "9223372036854775807", func(s *fields) { s.DrainSeconds = math.MaxInt64 }},
		{"DRAIN_SECONDS", "9223372036854775808", func(s *fields) { s.DrainSeconds = math.MaxInt64 }},
		{"DRAIN_SECONDS", "999999999999999999999999999999999999", func(s *fields) { s.DrainSeconds = math.MaxInt64 }},
		{"CAMPAIGNS_DEFAULT_DESTINATION", "HTTPS://Example.test", func(s *fields) { s.DefaultDestination = "HTTPS://Example.test" }},
		{"CAMPAIGNS_LINK_PREFIX", "https://example.test/t/", func(s *fields) { s.LinkPrefix = "https://example.test/t/" }},
		{"CAMPAIGNS_LINK_PREFIX", "HTTPS://Example.test", func(s *fields) { s.LinkPrefix = "HTTPS://Example.test" }},
		{"CAMPAIGNS_GOOGLE_KEY", " " + key + "\n", func(s *fields) { s.GoogleKey = " " + key + "\n" }},
		{"CAMPAIGNS_GOOGLE_ACCOUNT", "Owner@Example.com", func(s *fields) { s.GoogleAccount = "Owner@Example.com" }},
		{"CAMPAIGNS_OWNER_NAME", "Dana Example", func(s *fields) { s.OwnerName = "Dana Example" }},
		{"CAMPAIGNS_OWNER_NAME", " Zoë \"D\" <x>,\r\n\x00\xff ", func(s *fields) { s.OwnerName = " Zoë \"D\" <x>,\r\n\x00\xff " }},
		{"CAMPAIGNS_OWNER_NAME", " ", func(s *fields) { s.OwnerName = " " }},
		{"CAMPAIGNS_UNSUBSCRIBE_PAGE", "HTTPS://Example.test/Leave", func(s *fields) { s.UnsubscribePage = "HTTPS://Example.test/Leave" }},
		{"CAMPAIGNS_GOOGLE_TOKEN_URL", "HTTPS://Example.test/Access", func(s *fields) { s.GoogleTokenURL = "HTTPS://Example.test/Access" }},
		{"CAMPAIGNS_GOOGLE_SEND_URL", "HTTPS://Example.test/Send", func(s *fields) { s.GoogleSendURL = "HTTPS://Example.test/Send" }},
		{"CAMPAIGNS_GOOGLE_SCOPE", "one two", func(s *fields) { s.GoogleScope = "one two" }},
		{"CAMPAIGNS_GOOGLE_SCOPE", " é\r\n\x00\xff ", func(s *fields) { s.GoogleScope = " é\r\n\x00\xff " }},
		{"CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS", "42", func(s *fields) { s.GoogleTimeoutSeconds = 42 }},
		{"CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS", "9223372036854775807", func(s *fields) { s.GoogleTimeoutSeconds = math.MaxInt64 }},
		{"CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS", "9223372036854775808", func(s *fields) { s.GoogleTimeoutSeconds = math.MaxInt64 }},
		{"CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS", "999999999999999999999999999999999999", func(s *fields) { s.GoogleTimeoutSeconds = math.MaxInt64 }},
	} {
		want := settings.Defaults()
		tc.set(&want)
		// Every other setting is unset, then empty; every other key holds a value none accepts.
		for _, empty := range []bool{false, true} {
			got, err := settings.Read(func(k string) (string, bool) {
				switch {
				case k == tc.name:
					return tc.value, true
				case slices.Contains(order, k):
					return "", empty
				}
				return "bad", true
			})
			if err != nil || got != want {
				t.Fatalf("%s is not read as given: %v", tc.name, err)
			}
		}
	}
}

// R-OH5A-KLNK R-AT0T-O90D
func TestNothingSet(t *testing.T) {
	for _, empty := range []bool{false, true} {
		got, err := settings.Read(func(string) (string, bool) { return "", empty })
		if err != nil || got != settings.Defaults() {
			t.Fatalf("got %+v: %v", got, err)
		}
	}
}

// R-AZ4B-L3PU R-OPOL-8ZUF
func TestDurations(t *testing.T) {
	const most = math.MaxInt64 / int64(time.Second)
	for _, n := range []int64{0, 1, 5, most, most + 1, math.MaxInt64} {
		want := time.Duration(math.MaxInt64)
		if n <= most {
			want = time.Duration(n) * time.Second
		}
		if got := (settings.Settings{DrainSeconds: n}).Drain(); got != want {
			t.Errorf("draining %d: got %d, want %d", n, got, want)
		}
		if got := (settings.Settings{GoogleTimeoutSeconds: n}).GoogleTimeout(); got != want {
			t.Errorf("waiting %d for Google: got %d, want %d", n, got, want)
		}
	}
}

// sameVerdict requires that the setting accepts exactly what another does, each
// value tried with true and with false, every other setting unset.
func sameVerdict(t *testing.T, key, other string, values []string) {
	t.Helper()
	verdicts := map[bool]int{}
	for _, v := range values {
		for _, set := range []bool{true, false} {
			verdict := func(key string) bool {
				_, err := settings.Read(func(k string) (string, bool) {
					if k == key {
						return v, set
					}
					return "", false
				})
				return err == nil
			}
			got, want := verdict(key), verdict(other)
			verdicts[want]++
			if got != want {
				t.Errorf("%s %q, %t: accepted %t, want %t", key, v, set, got, want)
			}
		}
	}
	if verdicts[true] == 0 || verdicts[false] == 0 {
		t.Fatalf("only one verdict tried: %v", verdicts)
	}
}

// R-OKSZ-PWVN
func TestGoogleTimeoutIsSpelledAsTheDrain(t *testing.T) {
	const key = "CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS"
	values := []string{"", "1", "10", "9223372036854775808", "99999999999999999999999", "0", "00", "-1", "+5", "2.5", "10s", "1e9", "05", " 5", "5 ", "abc", "1_0", "0x1", "١"}
	for b := range 0x100 {
		values = append(values, string([]byte{byte(b)}), "1"+string([]byte{byte(b)}))
	}
	sameVerdict(t, key, "DRAIN_SECONDS", values)
	for v, want := range map[string]bool{"10": true, "1": true, "0": false, "10s": false} {
		if accepts(key, v) != want {
			t.Errorf("%q: accepted %t", v, !want)
		}
	}
}

// R-ON8S-HGD1
func TestGoogleAddressIsSpelledAsAPage(t *testing.T) {
	values := []string{
		"", "https://example.test/a", "http://localhost:8080/token", "HTTPS://example.test", "http://[::1]:8080/", "https://user@example.test/?a=b#c",
		"oauth2.googleapis.com/token", "/token", "ftp://example.test/", "mailto:x@example.test", "//example.test/",
		"https://", "https:///path", "https://:80/", "https:example.test/", "https://example.test/%zz", "https://example.test:port/", "https://[::1/",
	}
	for b := range 0x100 {
		values = append(values, "https://example.test/"+string([]byte{byte(b)})+"a")
	}
	for _, key := range []string{"CAMPAIGNS_GOOGLE_TOKEN_URL", "CAMPAIGNS_GOOGLE_SEND_URL"} {
		sameVerdict(t, key, "CAMPAIGNS_UNSUBSCRIBE_PAGE", values)
		for v, want := range map[string]bool{"http://localhost:8080/token": true, "oauth2.googleapis.com/token": false, "https://": false} {
			if accepts(key, v) != want {
				t.Errorf("%s %q: accepted %t", key, v, !want)
			}
		}
	}
}

// R-OOGO-V83Q
func TestGoogleScopeIsNeverRefused(t *testing.T) {
	for _, v := range []string{"", " ", "0", "bad", "https://example.test/scope", "one two", "\n", "é\x00\xff"} {
		for _, set := range []bool{true, false} {
			if _, err := settings.Read(func(k string) (string, bool) {
				if k == "CAMPAIGNS_GOOGLE_SCOPE" {
					return v, set
				}
				return "", false
			}); err != nil {
				t.Errorf("%q, %t: %v", v, set, err)
			}
		}
	}
}

// R-5GS2-G9S4
func TestUnsetOrEmptyIsAccepted(t *testing.T) {
	for _, key := range []string{"CAMPAIGNS_DEFAULT_DESTINATION", "CAMPAIGNS_LINK_PREFIX", "CAMPAIGNS_GOOGLE_KEY", "CAMPAIGNS_GOOGLE_ACCOUNT", "CAMPAIGNS_UNSUBSCRIBE_PAGE"} {
		if !accepts(key, "") {
			t.Errorf("%s is refused when empty", key)
		}
		// What comes with false is no value, whatever it is.
		for _, v := range []string{"", "bad"} {
			if _, err := settings.Read(func(k string) (string, bool) {
				if k == key {
					return v, false
				}
				return "", true
			}); err != nil {
				t.Errorf("%s is refused when unset: %v", key, err)
			}
		}
	}
}

// R-5HZY-U1IT
func TestPageAddressIsAccepted(t *testing.T) {
	values := []string{"https://michaelgreenly.dev/c/?t=", "https://example.test/t/", "http://localhost:8080/", "HTTPS://example.test", "hTTp://example.test", "http://[::1]:8080/", "https://user@example.test/?a=b#c"}
	for b := byte(0x21); b <= 0x7E; b++ {
		if b == '%' {
			values = append(values, "https://example.test/%25")
			continue
		}
		values = append(values, "https://example.test/"+string([]byte{b}))
	}
	for _, key := range pages {
		for _, v := range values {
			if !accepts(key, v) {
				t.Errorf("%s refuses %q", key, v)
			}
		}
	}
}

// R-5KFR-LL07
func TestPageAddressBytes(t *testing.T) {
	values := []string{"https://example.test/ a", " https://example.test/", "https://example.test/ ", "https://example.test/?t= ", "https://example.test/#é", "https://exämple.test/"}
	for b := range 0x100 {
		if b < 0x21 || b > 0x7E {
			values = append(values, "https://example.test/"+string([]byte{byte(b)})+"a")
		}
	}
	for _, key := range pages {
		for _, v := range values {
			if accepts(key, v) {
				t.Errorf("%s accepts %q", key, v)
			}
		}
	}
}

// R-5LNN-ZCQW
func TestPageAddressParses(t *testing.T) {
	for _, v := range []string{"http://example.test/%zz", "https://example.test/%", "https://example.test:port/", "https://[::1/"} {
		if _, err := url.Parse(v); err == nil {
			t.Fatalf("%q parses", v)
		}
		for _, key := range pages {
			if accepts(key, v) {
				t.Errorf("%s accepts %q", key, v)
			}
		}
	}
}

// R-5MVK-D4HL
func TestPageAddressScheme(t *testing.T) {
	// Those after the first four have a host, so only the scheme is wrong.
	for _, v := range []string{"michaelgreenly.dev/", "/c/?t=", "ftp://example.test/", "mailto:x@example.test", "//example.test/", "ws://example.test/", "httpx://example.test/", "javascript://example.test/"} {
		for _, key := range pages {
			if accepts(key, v) {
				t.Errorf("%s accepts %q", key, v)
			}
		}
	}
}

// R-5O3G-QW8A
func TestPageAddressHost(t *testing.T) {
	for _, v := range []string{"https://", "https:///path", "https://:80/", "http://", "http://:8080/", "https://user@/", "https:example.test/", "https:/example.test/", "https://?t="} {
		u, err := url.Parse(v)
		if err != nil || u.Hostname() != "" {
			t.Fatalf("%q does not parse without a host: %v", v, err)
		}
		for _, key := range pages {
			if accepts(key, v) {
				t.Errorf("%s accepts %q", key, v)
			}
		}
	}
}

// R-5PBD-4NYZ
func TestGoogleKeyIsWhatEmailAccepts(t *testing.T) {
	members := googleKey(t)
	whole := object(t, members)
	with := func(name, value string) string {
		changed := maps.Clone(members)
		changed[name] = value
		return object(t, changed)
	}
	without := func(name string) string {
		changed := maps.Clone(members)
		delete(changed, name)
		return object(t, changed)
	}
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verdicts := map[bool]int{}
	for i, v := range []string{
		whole, " " + whole + "\n", with("type", "service_account"),
		with("client_email", ""), with("private_key_id", ""), with("private_key", ""), with("private_key", "not a key"), with("private_key", pkcs8(t, curve)),
		without("client_email"), without("private_key_id"), without("private_key"),
		"not a key", " ", "{}", "null", "[" + whole + "]", whole + whole, whole[:len(whole)-1], members["private_key"],
	} {
		want := email.ValidKey(v)
		verdicts[want]++
		if got := accepts("CAMPAIGNS_GOOGLE_KEY", v); got != want {
			t.Errorf("key %d: accepted %t, want %t", i, got, want)
		}
	}
	if verdicts[true] == 0 || verdicts[false] == 0 {
		t.Fatalf("only one verdict tried: %v", verdicts)
	}
}

// R-5QJ9-IFPO
func TestGoogleAccountIsWhatStoreAccepts(t *testing.T) {
	const domain = "@example.com"
	verdicts := map[bool]int{}
	for _, v := range []string{
		"owner@example.com", "Owner+one@mail.Example.com", strings.Repeat("a", 254-len(domain)) + domain,
		strings.Repeat("a", 255-len(domain)) + domain,
		"owner", "a@b", "a@.com", "a@com.", "a@b@example.com", "@example.com", "a..b@example.com", "é@example.com",
		"<a@example.com>", "Owner <a@example.com>", " owner@example.com", "owner@example.com ", "a@example.com, b@example.com", " ",
	} {
		want := store.ValidAddress(v)
		verdicts[want]++
		if got := accepts("CAMPAIGNS_GOOGLE_ACCOUNT", v); got != want {
			t.Errorf("%q: accepted %t, want %t", v, got, want)
		}
	}
	if verdicts[true] == 0 || verdicts[false] == 0 {
		t.Fatalf("only one verdict tried: %v", verdicts)
	}
}

// R-OID6-YDE9 R-AXWF-7BZ5
func TestFirstRefusalIsNamed(t *testing.T) {
	const bad = "ftp://example.test/"
	for _, tc := range []struct {
		values map[string]string
		want   settings.Error
	}{
		{map[string]string{"DRAIN_SECONDS": "x", "CAMPAIGNS_LINK_PREFIX": bad}, settings.Error{Name: "DRAIN_SECONDS", Value: "x", Want: settings.WantSeconds}},
		{map[string]string{"CAMPAIGNS_DEFAULT_DESTINATION": "example.test", "CAMPAIGNS_LINK_PREFIX": bad}, settings.Error{Name: "CAMPAIGNS_DEFAULT_DESTINATION", Value: "example.test", Want: settings.WantURL}},
		{map[string]string{"CAMPAIGNS_LINK_PREFIX": bad}, settings.Error{Name: "CAMPAIGNS_LINK_PREFIX", Value: bad, Want: settings.WantURL}},
		{map[string]string{"CAMPAIGNS_OWNER_NAME": "\n", "CAMPAIGNS_UNSUBSCRIBE_PAGE": bad}, settings.Error{Name: "CAMPAIGNS_UNSUBSCRIBE_PAGE", Value: bad, Want: settings.WantURL}},
	} {
		_, err := settings.Read(lookup(tc.values))
		var e *settings.Error
		if !errors.As(err, &e) || *e != tc.want {
			t.Fatalf("got %v, want %v", err, &tc.want)
		}
		if text := tc.want.Name + " is '" + tc.want.Value + "', not " + tc.want.Want; err.Error() != text {
			t.Fatalf("got %q, want %q", err, text)
		}
	}
}

// R-AT0T-O90D R-OID6-YDE9 R-AXWF-7BZ5 R-OH5A-KLNK R-OFXE-6TWV
func TestSecondsAndErrorOrder(t *testing.T) {
	for key, field := range map[string]func(*settings.Settings) *int64{
		"DRAIN_SECONDS":                    func(s *settings.Settings) *int64 { return &s.DrainSeconds },
		"CAMPAIGNS_GOOGLE_TIMEOUT_SECONDS": func(s *settings.Settings) *int64 { return &s.GoogleTimeoutSeconds },
	} {
		for _, v := range []string{"0", "00", "-1", "+5", "2.5", "5s", "1e9", "05", " 5", "5 ", "abc", "١", "1\n"} {
			if e := refusal(t, key, v); e.Value != v || e.Want != settings.WantSeconds || e.Error() != key+" is '"+v+"', not "+settings.WantSeconds {
				t.Fatalf("%s %q: %v", key, v, e)
			}
		}
		for _, tc := range []struct {
			value   string
			seconds int64
		}{{"1", 1}, {"5", 5}, {"9223372036854775807", math.MaxInt64}, {"9223372036854775808", math.MaxInt64}} {
			got, err := settings.Read(func(k string) (string, bool) { return tc.value, k == key })
			want := settings.Defaults()
			*field(&want) = tc.seconds
			if err != nil || got != want {
				t.Fatalf("%s %q: got %+v, want %+v: %v", key, tc.value, got, want, err)
			}
		}
	}
}

// refusal reads v for the setting and a value no setting accepts for every later one.
func refusal(t *testing.T, key, v string) *settings.Error {
	t.Helper()
	_, err := settings.Read(func(k string) (string, bool) {
		if k == key {
			return v, true
		}
		return "bad", slices.Index(order, k) > slices.Index(order, key)
	})
	var e *settings.Error
	if !errors.As(err, &e) || e.Name != key {
		t.Fatalf("%s: %v", key, err)
	}
	return e
}

// R-OH5A-KLNK R-OID6-YDE9 R-AXWF-7BZ5 R-OFXE-6TWV
func TestAddresses(t *testing.T) {
	for key, field := range map[string]func(*settings.Settings) *string{
		"CAMPAIGNS_DEFAULT_DESTINATION": func(s *settings.Settings) *string { return &s.DefaultDestination },
		"CAMPAIGNS_LINK_PREFIX":         func(s *settings.Settings) *string { return &s.LinkPrefix },
		"CAMPAIGNS_UNSUBSCRIBE_PAGE":    func(s *settings.Settings) *string { return &s.UnsubscribePage },
		"CAMPAIGNS_GOOGLE_TOKEN_URL":    func(s *settings.Settings) *string { return &s.GoogleTokenURL },
		"CAMPAIGNS_GOOGLE_SEND_URL":     func(s *settings.Settings) *string { return &s.GoogleSendURL },
	} {
		for _, v := range []string{"https://michaelgreenly.dev/c/?t=", "https://example.test/t/", "http://localhost:8080/", "HTTPS://example.test"} {
			got, err := settings.Read(func(k string) (string, bool) { return v, k == key })
			want := settings.Defaults()
			*field(&want) = v
			if err != nil || got != want {
				t.Fatalf("%s %q: %+v %v", key, v, got, err)
			}
		}
		for _, v := range []string{"michaelgreenly.dev/", "/c/?t=", "ftp://example.test/", "mailto:x@example.test", "https://", "https:///path", "https://:80/", "https://example.test/ a", " https://example.test/", "https://example.test/\x7f", "https://example.test/é", "https://example.test/%zz"} {
			if e := refusal(t, key, v); e.Value != v || e.Want != settings.WantURL || e.Error() != key+" is '"+v+"', not "+settings.WantURL {
				t.Fatalf("%s %q: %v", key, v, e)
			}
		}
	}
}

// R-OH5A-KLNK R-OID6-YDE9 R-OFXE-6TWV
func TestGoogleAccount(t *testing.T) {
	const key = "CAMPAIGNS_GOOGLE_ACCOUNT"
	got, err := settings.Read(func(k string) (string, bool) { return "owner@example.com", k == key })
	want := settings.Defaults()
	want.GoogleAccount = "owner@example.com"
	if err != nil || got != want {
		t.Fatalf("%+v %v", got, err)
	}
	for _, v := range []string{"owner", "a@b", "<a@example.com>", " owner@example.com", "a@example.com, b@example.com"} {
		if e := refusal(t, key, v); e.Value != v || e.Want != settings.WantEmail {
			t.Fatalf("%q: %v", v, e)
		}
	}
}

// R-OFXE-6TWV R-OH5A-KLNK R-OID6-YDE9
func TestGoogleKeyIsNeverQuoted(t *testing.T) {
	const key = "CAMPAIGNS_GOOGLE_KEY"
	members := googleKey(t)
	whole := object(t, members)
	got, err := settings.Read(func(k string) (string, bool) { return whole, k == key })
	want := settings.Defaults()
	want.GoogleKey = whole
	if err != nil || got != want {
		t.Fatalf("a whole key is not read verbatim: %v", err)
	}
	private := members["private_key"]
	members["private_key"] = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("not a key")}))
	unusable := object(t, members)
	members["private_key"] = private
	delete(members, "private_key_id")
	for i, v := range []string{"not a key", "{}", " ", private, unusable, object(t, members), whole[:len(whole)-1], whole + whole} {
		if e := refusal(t, key, v); *e != (settings.Error{Name: key, Value: settings.Hidden, Want: settings.WantKey}) {
			t.Fatalf("refusal %d names something else", i)
		}
	}
}
