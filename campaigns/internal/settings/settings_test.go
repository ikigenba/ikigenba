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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/settings"
)

// order is every setting in the order they are read.
var order = []string{"DRAIN_SECONDS", "CAMPAIGNS_DEFAULT_DESTINATION", "CAMPAIGNS_LINK_PREFIX", "CAMPAIGNS_GOOGLE_KEY", "CAMPAIGNS_GOOGLE_ACCOUNT", "CAMPAIGNS_UNSUBSCRIBE_PAGE"}

// googleKey is the members of a key made for the test.
func googleKey(t *testing.T) map[string]string {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"client_email": "sender@project.example.com", "private_key_id": "one", "private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))}
}

func object(t *testing.T, members map[string]string) string {
	t.Helper()
	text, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// R-IQEO-3ZC8 R-IRMK-HR2X R-ISUG-VITM R-IVA9-N2B0 R-AZ4B-L3PU
func TestDefaultsAndAcceptedSettings(t *testing.T) {
	want := settings.Settings{DrainSeconds: 5, DefaultDestination: "https://michaelgreenly.dev/", LinkPrefix: "https://michaelgreenly.dev/c/?t=", GoogleAccount: "mike@michaelgreenly.dev", UnsubscribePage: "https://michaelgreenly.dev/unsubscribe/"}
	// By position, so that a field out of place does not compile.
	if want != (settings.Settings{int64(5), want.DefaultDestination, want.LinkPrefix, "", want.GoogleAccount, want.UnsubscribePage}) {
		t.Fatal("fields out of order")
	}
	_ = struct{ Name, Value, Want string }(settings.Error{})
	_ = struct {
		read func(func(string) (string, bool)) (settings.Settings, error)
	}{settings.Read}
	for range 2 {
		if settings.Defaults() != want {
			t.Fatal("defaults differ")
		}
	}
	explained := map[string]bool{}
	for _, text := range []string{settings.WantSeconds, settings.WantURL, settings.WantKey, settings.WantEmail} {
		if text == "" || strings.Contains(text, "\n") || explained[text] {
			t.Fatalf("invalid explanation %q", text)
		}
		explained[text] = true
	}
	if settings.Hidden != "[secret]" {
		t.Fatal(settings.Hidden)
	}
	for _, empty := range []bool{false, true} {
		var keys []string
		got, err := settings.Read(func(k string) (string, bool) { keys = append(keys, k); return "", empty })
		if err != nil || got != want {
			t.Fatalf("defaults: %+v %v", got, err)
		}
		if !reflect.DeepEqual(keys, order) {
			t.Fatal(keys)
		}
	}
	key := object(t, googleKey(t))
	got, err := settings.Read(func(k string) (string, bool) {
		return map[string]string{"DRAIN_SECONDS": "999999999999999999999999999999999999", "CAMPAIGNS_DEFAULT_DESTINATION": "HTTPS://Example.test", "CAMPAIGNS_LINK_PREFIX": "https://example.test/t/", "CAMPAIGNS_GOOGLE_KEY": key, "CAMPAIGNS_GOOGLE_ACCOUNT": "Owner@Example.com", "CAMPAIGNS_UNSUBSCRIBE_PAGE": "HTTPS://Example.test/Leave"}[k], true
	})
	if err != nil || got != (settings.Settings{DrainSeconds: math.MaxInt64, DefaultDestination: "HTTPS://Example.test", LinkPrefix: "https://example.test/t/", GoogleKey: key, GoogleAccount: "Owner@Example.com", UnsubscribePage: "HTTPS://Example.test/Leave"}) {
		t.Fatalf("values not read verbatim: %v", err)
	}
	for _, n := range []int64{0, 1, 5, math.MaxInt64 / int64(time.Second), math.MaxInt64/int64(time.Second) + 1, math.MaxInt64} {
		expected := time.Duration(math.MaxInt64)
		if n <= math.MaxInt64/int64(time.Second) {
			expected = time.Duration(n) * time.Second
		}
		if (settings.Settings{DrainSeconds: n}).Drain() != expected {
			t.Fatal(n)
		}
	}
}

// R-AT0T-O90D R-IWI6-0U1P R-AXWF-7BZ5 R-IVA9-N2B0
func TestSecondsAndErrorOrder(t *testing.T) {
	for _, v := range []string{"0", "00", "-1", "+5", "2.5", "5s", "1e9", "05", " 5", "5 ", "abc", "١", "1\n"} {
		_, err := settings.Read(func(k string) (string, bool) {
			if k == "DRAIN_SECONDS" {
				return v, true
			}
			return "invalid", true
		})
		var e *settings.Error
		if !errors.As(err, &e) || e.Name != "DRAIN_SECONDS" || e.Value != v || e.Want != settings.WantSeconds || e.Error() != e.Name+" is '"+v+"', not "+settings.WantSeconds {
			t.Fatalf("%q: %v", v, err)
		}
	}
	for _, tc := range []struct {
		value   string
		seconds int64
	}{{"1", 1}, {"5", 5}, {"9223372036854775807", math.MaxInt64}, {"9223372036854775808", math.MaxInt64}} {
		got, err := settings.Read(func(k string) (string, bool) { return tc.value, k == "DRAIN_SECONDS" })
		want := settings.Defaults()
		want.DrainSeconds = tc.seconds
		if err != nil || got != want {
			t.Fatalf("%q: got %+v, want %+v: %v", tc.value, got, want, err)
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

// R-IU2D-9AKB R-IVA9-N2B0 R-IWI6-0U1P R-AXWF-7BZ5
func TestAddresses(t *testing.T) {
	for key, field := range map[string]func(*settings.Settings) *string{
		"CAMPAIGNS_DEFAULT_DESTINATION": func(s *settings.Settings) *string { return &s.DefaultDestination },
		"CAMPAIGNS_LINK_PREFIX":         func(s *settings.Settings) *string { return &s.LinkPrefix },
		"CAMPAIGNS_UNSUBSCRIBE_PAGE":    func(s *settings.Settings) *string { return &s.UnsubscribePage },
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

// R-IU2D-9AKB R-IVA9-N2B0 R-IWI6-0U1P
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

// R-IU2D-9AKB R-IRMK-HR2X R-IVA9-N2B0 R-IWI6-0U1P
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
