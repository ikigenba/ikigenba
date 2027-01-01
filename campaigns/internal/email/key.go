package email

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"time"
)

const (
	minKeyBits = 2048
	// lifetime is the longest Google lets a statement last.
	lifetime = time.Hour
	// skew is how long before now a statement is dated, for a clock that runs
	// ahead of Google's.
	skew = time.Minute
)

// key is what the service account signs with.
type key struct {
	email, id string
	private   *rsa.PrivateKey
}

// ValidKey reports whether text is a service account's key an email can be
// sent with.
func ValidKey(text string) bool {
	_, ok := parseKey(text)
	return ok
}

func parseKey(text string) (key, bool) {
	// A struct would take members whose names differ in case.
	var members map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &members) != nil {
		return key{}, false
	}
	k := key{email: word(members["client_email"]), id: word(members["private_key_id"])}
	block, _ := pem.Decode([]byte(word(members["private_key"])))
	if k.email == "" || k.id == "" || block == nil || block.Type != "PRIVATE KEY" {
		return key{}, false
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return key{}, false
	}
	private, ok := parsed.(*rsa.PrivateKey)
	if !ok || private.N.BitLen() < minKeyBits {
		return key{}, false
	}
	k.private = private
	return k, true
}

// word returns the string raw is, empty when it is none.
func word(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// statement is the signed claim to act for the account cfg names.
func (k key) statement(cfg Config, now time.Time) (string, error) {
	issued := now.Add(-skew)
	header, err := part64(struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
		KeyID     string `json:"kid"`
	}{"RS256", "JWT", k.id})
	if err != nil {
		return "", err
	}
	claims, err := part64(struct {
		Issuer   string `json:"iss"`
		Subject  string `json:"sub"`
		Scope    string `json:"scope"`
		Audience string `json:"aud"`
		Issued   int64  `json:"iat"`
		Expires  int64  `json:"exp"`
	}{k.email, cfg.Account, cfg.Scope, cfg.TokenURL, issued.Unix(), issued.Add(lifetime).Unix()})
	if err != nil {
		return "", err
	}
	signed := header + "." + claims
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(nil, k.private, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func part64(v any) (string, error) {
	data, err := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(data), err
}
