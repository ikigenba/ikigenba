package google

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

const (
	hidden = "[secret]"
	// telling is how many bytes of a secret in a row are too many to show.
	telling = 20
)

// tooMany are the reasons of the 403s that only mean too many requests.
var tooMany = []string{"rateLimitExceeded", "userRateLimitExceeded", "quotaExceeded", "dailyLimitExceeded"}

// DeniedError means Google refuses the scheduler itself, so a person has to
// act. Code and Description are what Google said, and are not in its text.
type DeniedError struct {
	Operation         string
	Status            int
	Code, Description string
}

func (e *DeniedError) Error() string {
	return fmt.Sprintf("%s: status %d: google: access denied", e.Operation, e.Status)
}

func unavailable(operation, why string) error {
	return fmt.Errorf("%s: %s: %w", operation, why, ErrUnavailable)
}

// maybeSent is an unavailable that leaves open whether the message went out.
func maybeSent(operation, why string) error {
	return fmt.Errorf("%s: %s: %w: %w", operation, why, ErrMaybeSent, ErrUnavailable)
}

func statusError(operation string, status int, kind error) error {
	return fmt.Errorf("%s: status %d: %w", operation, status, kind)
}

func denied(operation string, status int, code, description, secret string) error {
	return &DeniedError{
		Operation: operation, Status: status,
		Code: sanitised(code, secret, MaxCode), Description: sanitised(description, secret, MaxDescription),
	}
}

// passing reports whether an unwanted status says nothing against the request.
func passing(status int) bool {
	return status < 400 || status > 499 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests
}

// relayed reports whether a status is a gateway's that does not know what became
// of the request.
func relayed(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusGatewayTimeout
}

// refusal says what an unwanted answer to a request made with token means, and
// throws the token away when it is denied.
func (c *Client) refusal(operation, token string, response *http.Response) error {
	status := response.StatusCode
	switch {
	case operation == opSend && relayed(status):
		return maybeSent(operation, fmt.Sprintf("status %d", status))
	case passing(status):
		return statusError(operation, status, ErrUnavailable)
	case status != http.StatusUnauthorized && status != http.StatusForbidden:
		return statusError(operation, status, ErrRefused)
	}
	fault := members(said(response.Body)["error"])
	why := reason(fault)
	if status == http.StatusForbidden && slices.Contains(tooMany, why) {
		return statusError(operation, status, ErrUnavailable)
	}
	c.tokens.drop(token)
	return denied(operation, status, why, word(fault["message"]), token)
}

// reason is what Google names the fault by.
func reason(fault map[string]json.RawMessage) string {
	var all []json.RawMessage
	if json.Unmarshal(fault["errors"], &all) == nil && len(all) > 0 {
		if raw, ok := members(all[0])["reason"]; ok {
			return word(raw)
		}
	}
	return word(fault["status"])
}

// said reads the members of a refusal, none when it is no object or too long.
func said(body io.Reader) map[string]json.RawMessage {
	data, err := read("", body, MaxAnswer)
	if err != nil || members(data) == nil {
		return nil
	}
	// Decoding would put a mark in place of invalid UTF-8, so it goes first.
	return members(bytes.ToValidUTF8(data, nil))
}

// sanitised makes what Google said fit to show: one line, at most limit
// characters, with no part of secret that would tell anything.
func sanitised(s, secret string, limit int) string {
	words := strings.FieldsFunc(strings.ToValidUTF8(s, ""), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
	pieces := map[string]bool{}
	for i := 0; i+telling <= len(secret); i++ {
		pieces[secret[i:i+telling]] = true
	}
	for i, w := range words {
		tells := strings.Contains(w, secret)
		for j := 0; !tells && j+telling <= len(w); j++ {
			tells = pieces[w[j:j+telling]]
		}
		if tells {
			words[i] = hidden
		}
	}
	line := []rune(strings.Join(words, " "))
	return string(line[:min(len(line), limit)])
}

// read reads an answer of at most limit bytes.
func read(operation string, body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, unavailable(operation, "unreadable answer")
	}
	if int64(len(data)) > limit {
		return nil, unavailable(operation, "answer too long")
	}
	return data, nil
}

// members returns the members of the one JSON object data is, or nil.
func members(data []byte) map[string]json.RawMessage {
	var all map[string]json.RawMessage
	if json.Unmarshal(data, &all) != nil {
		return nil
	}
	return all
}

// word returns the string raw is, empty when it is none.
func word(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}
