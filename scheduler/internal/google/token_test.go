package google_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"maps"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

func pemOf(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestParseKey(t *testing.T) {
	// R-ZHLH-PORR
	usable := pemOf(t, private())
	// with is a key's text with one member set, or left out when value is nil.
	with := func(name string, value any) string {
		all := map[string]any{"client_email": keyEmail, "private_key_id": keyID, "private_key": usable, name: value}
		maps.DeleteFunc(all, func(_ string, value any) bool { return value == nil })
		return object(all).body
	}
	whole := with("token_uri", "https://elsewhere.example.com/token")
	for _, text := range []string{with("other", nil), whole} {
		key, err := google.ParseKey(text)
		if err != nil || key.Email != keyEmail || key.ID != keyID || !private().Equal(key.Private) {
			t.Errorf("a usable key: %v", err)
		}
	}

	small, err := rsa.GenerateKey(rand.Reader, private().N.BitLen()-1)
	if err != nil {
		t.Fatal(err)
	}
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	older := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private())})
	for name, text := range map[string]string{
		"empty":              "",
		"null":               "null",
		"array":              "[" + whole + "]",
		"no JSON":            keyEmail,
		"cut short":          whole[:len(whole)-1],
		"two objects":        whole + whole,
		"no email":           with("client_email", nil),
		"email not a string": with("client_email", []string{keyEmail}),
		"no id":              with("private_key_id", nil),
		"id not a string":    with("private_key_id", 7),
		"no key":             with("private_key", nil),
		"key not a string":   with("private_key", map[string]string{"pem": usable}),
		"key not PEM":        with("private_key", "made-up words"),
		"key cut short":      with("private_key", usable[:len(usable)/2]),
		"PKCS #1":            with("private_key", string(older)),
		"EC key":             with("private_key", pemOf(t, curve)),
		"small key":          with("private_key", pemOf(t, small)),
	} {
		_, err := google.ParseKey(text)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, told := range []string{keyEmail, keyID, "made-up words", "BEGIN", usable[40:60]} {
			if strings.Contains(err.Error(), told) {
				t.Errorf("%s: %q holds %q", name, err, told)
			}
		}
	}
}
