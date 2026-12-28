package pages

import (
	"encoding/base64"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// The cookies, which only the details page is sent.
const (
	// holdCookie keeps the correcting secret of the hold a browser made.
	holdCookie = "hold"
	// typedCookie keeps what a browser sent when the address had a hold.
	typedCookie = "typed"
)

const (
	typedFor = time.Hour
	// maxTyped bounds the bytes of the four fields together. In base64 they and
	// the hour stay well inside a cookie, and an answer's header inside nginx's
	// buffer.
	maxTyped = 2450
	// typedMark parts what the cookie holds. No clean field has it: the only
	// control characters one can hold are a note's white space.
	typedMark = "\x00"
)

// The most characters of a clean name and a clean phone number.
const (
	maxName  = 100
	maxPhone = 40
)

// detailsCookie lasts the whole seconds of life; one with none is removed.
func detailsCookie(name, value string, life time.Duration) *http.Cookie {
	seconds := int(life / time.Second)
	if seconds <= 0 {
		seconds = -1 // which net/http spells as a Max-Age of 0
	}
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/details",
		MaxAge:   seconds,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
}

// packTyped spells an hour and the clean fields sent for it as a cookie's
// value, the end of the note left out when they are too long.
func packTyped(start time.Time, f visitor.Fields) string {
	room := maxTyped - len(f.Name) - len(f.Email) - len(f.Phone)
	for i, c := range f.Note {
		if i+utf8.RuneLen(c) > room {
			f.Note = f.Note[:i]
			break
		}
	}
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join([]string{when.ID(start), f.Name, f.Email, f.Phone, f.Note}, typedMark)))
}

// readTyped returns what the request's cookie holds for the hour, and nil when
// it holds nothing packTyped could have written for it: anybody can make one up.
func readTyped(r *http.Request, start time.Time) *visitor.Fields {
	c, err := r.Cookie(typedCookie)
	if err != nil {
		return nil
	}
	text, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return nil
	}
	parts := strings.Split(string(text), typedMark)
	if len(parts) != 5 || parts[0] != when.ID(start) {
		return nil
	}
	f := visitor.Fields{Name: parts[1], Email: parts[2], Phone: parts[3], Note: parts[4]}
	if f.Name == "" || !isLine(f.Name, maxName) || !settings.ValidEmail(f.Email) || !isLine(f.Phone, maxPhone) || !isNote(f.Note) ||
		len(f.Name)+len(f.Email)+len(f.Phone)+len(f.Note) > maxTyped {
		return nil
	}
	return &f
}

// isLine says whether text could be a clean one-line field of so many
// characters.
func isLine(text string, characters int) bool {
	return utf8.ValidString(text) && !strings.ContainsFunc(text, unicode.IsControl) && utf8.RuneCountInString(text) <= characters
}

// isNote says whether text could be a clean note, or the start of one. That may
// end in white space, which a clean one does not, so it is cleaned with more
// after it, which is cut off again when the text is as long as a note can be.
func isNote(text string) bool {
	const end = "."
	clean := visitor.Clean(visitor.Fields{Note: text + end}).Note
	return clean == text+end || clean == text
}
