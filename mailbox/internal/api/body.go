package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// body is the JSON object a POST carried. Reading a member that is not what the
// call states makes it bad.
type body struct {
	members map[string]json.RawMessage
	bad     bool
}

// post reads the body and hands it to the call.
func post(w http.ResponseWriter, r *http.Request, call func(w http.ResponseWriter, r *http.Request, b *body)) {
	if !allowed(w, r, http.MethodPost) {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, TooLarge, http.StatusRequestEntityTooLarge)
		return
	}
	// The members are kept by their exact names: a struct would take "Host" for
	// "host". A body that is null has no members, and every call needs some.
	var b body
	if err != nil || !utf8.Valid(raw) || json.Unmarshal(raw, &b.members) != nil {
		http.Error(w, BadRequest, http.StatusBadRequest)
		return
	}
	call(w, r, &b)
}

// member is the value of a member, and whether it is there and not null.
func (b *body) member(name string) (json.RawMessage, bool) {
	raw := b.members[name]
	return raw, raw != nil && string(raw) != "null"
}

// required reads a text that must be there.
func (b *body) required(name string, valid func(string) bool) string {
	if _, given := b.member(name); !given {
		b.bad = true
	}
	return b.optional(name, valid)
}

// optional reads a text, which is empty when it is not there.
func (b *body) optional(name string, valid func(string) bool) string {
	raw, given := b.member(name)
	if !given {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || !paired(raw) || !valid(value) {
		b.bad = true
	}
	return value
}

// count reads a whole number that is not negative, and absent when it is not
// there.
func (b *body) count(name string, absent int) int {
	raw, given := b.member(name)
	if !given {
		return absent
	}
	n, ok := whole(string(raw))
	if !ok || n < 0 {
		b.bad = true
	}
	return n
}

// session reads the three members that name the caller's session.
func (b *body) session(r *http.Request) store.Session {
	return store.Session{User: user(r), Host: b.required("host", isHost), ID: b.required("session", isKey), Process: b.required("process", isKey)}
}

// whole reads a whole number, written as digits that a sign may precede, with no
// fraction or exponent. One too large for an int is the largest or smallest int.
func whole(text string) (int, bool) {
	n, err := strconv.Atoi(text)
	if errors.Is(err, strconv.ErrRange) {
		// It stopped at the digit that was too many, whatever follows.
		return n, strings.Trim(text[1:], "0123456789") == ""
	}
	return n, err == nil
}

// paired says whether every surrogate escaped in the JSON value is half of a
// pair. A single one is no character, and decoding would put another in its place.
func paired(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		first := escaped(raw[i:])
		if !utf16.IsSurrogate(first) {
			continue
		}
		i += len("uXXXX")
		if raw[i] != '\\' || utf16.DecodeRune(first, escaped(raw[i+1:])) == unicode.ReplacementChar {
			return false
		}
		i += len("uXXXX")
	}
	return true
}

// escaped is the code unit of an escape uXXXX, and 0 for any other escape.
func escaped(escape []byte) rune {
	if escape[0] != 'u' {
		return 0
	}
	n, _ := strconv.ParseUint(string(escape[1:5]), 16, 16)
	return rune(n)
}

func isName(text string) bool    { return spelled(text, 64, "") }
func isPattern(text string) bool { return spelled(text, 64, "*") }
func isHost(text string) bool    { return spelled(text, 255, "") }

// isKey says whether the text can be a session's id or process.
func isKey(text string) bool { return text != "" && len(text) <= 255 }

// isService says whether the text is the service's own name. A letter that only
// Unicode folds to an ASCII one is longer than it.
func isService(text string) bool {
	return len(text) == len(store.Service) && strings.EqualFold(text, store.Service)
}

// isRecipient says whether the text is a name or an address.
func isRecipient(text string) bool {
	name, host, whole := strings.Cut(text, "@")
	return isName(name) && (!whole || isHost(host))
}

// spelled says whether the text is 1 to most of the characters of names and
// hosts and the further ones.
func spelled(text string, most int, further string) bool {
	return text != "" && len(text) <= most && !strings.ContainsFunc(text, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._-"+further, r)
	})
}
