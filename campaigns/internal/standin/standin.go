// Package standin is the Google a sandbox has in place of the real one: it
// keeps each email as a file and sends nothing anywhere.
package standin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var mailForm = regexp.MustCompile(`^([0-9]{6})\.eml$`)

// Client returns a client whose every request is answered from here: one to
// tokenURL with a token, one to sendURL by keeping its email under dir, and any
// other with a 404.
func Client(dir, tokenURL, sendURL string) *http.Client {
	return &http.Client{Transport: &transport{mails: filepath.Join(dir, "mails"), access: requested(tokenURL), send: requested(sendURL)}}
}

// requested is address as a request to it spells it, which may differ from how
// it was given.
func requested(address string) string {
	r, err := http.NewRequest(http.MethodPost, address, nil)
	if err != nil {
		return address
	}
	return r.URL.String()
}

type transport struct {
	mails, access, send string
	mu                  sync.Mutex // held while a message takes its number
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	status, body := http.StatusNotFound, "{}"
	switch r.URL.String() {
	case t.access:
		status, body = http.StatusOK, `{"access_token":"stand-in","expires_in":3600,"token_type":"Bearer"}`
	case t.send:
		status = t.take(r.Body)
	}
	return &http.Response{
		Status: strconv.Itoa(status) + " " + http.StatusText(status), StatusCode: status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       r,
	}, nil
}

// take keeps the message a send holds and returns the status to answer.
func (t *transport) take(body io.Reader) int {
	var sent struct {
		Raw string `json:"raw"`
	}
	if body == nil || json.NewDecoder(body).Decode(&sent) != nil {
		return http.StatusBadRequest
	}
	message, err := base64.URLEncoding.DecodeString(sent.Raw)
	if err != nil {
		return http.StatusBadRequest
	}
	if t.keep(message) != nil {
		return http.StatusInternalServerError
	}
	return http.StatusOK
}

// keep writes the message under the number after the highest.
func (t *transport) keep(message []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := os.MkdirAll(t.mails, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(t.mails)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	last, err := highest(root)
	if err != nil {
		return err
	}
	file, err := root.OpenFile(fmt.Sprintf("%06d.eml", last+1), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(message)
	return errors.Join(err, file.Close())
}

// highest returns the highest number a message has, 0 when there is none.
func highest(root *os.Root) (int, error) {
	dir, err := root.Open(".")
	if err != nil {
		return 0, err
	}
	defer func() { _ = dir.Close() }()
	last := 0
	for {
		entries, err := dir.ReadDir(100)
		for _, entry := range entries {
			if m := mailForm.FindStringSubmatch(entry.Name()); m != nil {
				n, err := strconv.Atoi(m[1])
				if err != nil {
					return 0, err
				}
				last = max(last, n)
			}
		}
		if errors.Is(err, io.EOF) {
			return last, nil
		}
		if err != nil {
			return 0, err
		}
	}
}
