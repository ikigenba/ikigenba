package google

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
)

const (
	keyType    = "PRIVATE KEY"
	pemBegin   = "-----BEGIN "
	minKeyBits = 2048
)

// Key is what a service account signs with.
type Key struct {
	Email, ID string
	Private   *rsa.PrivateKey
}

// ParseKey reads the JSON key Google hands over for a service account, or an
// object of the three members used here. Its errors never say what text held.
func ParseKey(text string) (Key, error) {
	all := members([]byte(text))
	if all == nil {
		return Key{}, errors.New("google: key is not a JSON object")
	}
	key := Key{Email: word(all["client_email"]), ID: word(all["private_key_id"])}
	if key.Email == "" || key.ID == "" {
		return Key{}, errors.New("google: key has no email or no id")
	}
	if key.Private = private(word(all["private_key"])); key.Private == nil {
		return Key{}, errors.New("google: key has no usable RSA key")
	}
	return key, nil
}

// private returns the RSA key text begins with, or nil.
func private(text string) *rsa.PrivateKey {
	block, rest := pem.Decode([]byte(text))
	if block == nil || block.Type != keyType || !strings.HasPrefix(text, pemBegin) {
		return nil
	}
	// The decoder passes over what it cannot read; the first block is the one.
	if strings.Count(text[:len(text)-len(rest)], pemBegin) != 1 {
		return nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok || key.N.BitLen() < minKeyBits {
		return nil
	}
	return key
}
