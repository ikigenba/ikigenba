package standin_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/settings"
	"github.com/ikigenba/ikigenba/campaigns/internal/standin"
)

func keyText(t *testing.T) string {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(map[string]string{
		"client_email": "sender@project.example.com", "private_key_id": "key-one",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// The two addresses the stand-in is given, the test's own.
const (
	accessURL = "https://google.example.com/access"
	sendURL   = "https://google.example.com/send"
)

// send sends one email about subject over c to the addresses given.
func send(t *testing.T, c *http.Client, key, access, handOver, subject string) {
	t.Helper()
	s := email.New(email.Config{
		HTTP: c, Key: key, Account: "owner@example.com", Page: "https://example.com/unsubscribe/",
		TokenURL: access, SendURL: handOver, Scope: "https://google.example.com/scope", Timeout: time.Minute, Now: time.Now,
	})
	if err := s.Send(t.Context(), email.Message{To: "mgreenly+one@gmail.com", Subject: subject, Body: "Un café"}); err != nil {
		t.Fatal(err)
	}
}

// names lists what the folder of messages under dir holds.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "mails"))
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, entry := range entries {
		all = append(all, entry.Name())
	}
	return all
}

// tap passes every request on and keeps the message a send carries.
type tap struct {
	to       http.RoundTripper
	messages [][]byte
}

func (p *tap) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == sendURL {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		var body struct{ Raw string }
		if err := json.Unmarshal(data, &body); err != nil {
			return nil, err
		}
		message, err := base64.URLEncoding.DecodeString(body.Raw)
		if err != nil {
			return nil, err
		}
		p.messages = append(p.messages, message)
	}
	return p.to.RoundTrip(r)
}

// noNetwork stands in for the default transport and fails the test when used.
type noNetwork struct{ t *testing.T }

func (n noNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	n.t.Errorf("%s was asked over the network", r.URL)
	return nil, http.ErrServerClosed
}

// R-3YL8-GXTV
func TestClientKeepsEachMessage(t *testing.T) {
	// Not parallel: it replaces the default transport.
	network := http.DefaultTransport
	http.DefaultTransport = noNetwork{t}
	t.Cleanup(func() { http.DefaultTransport = network })

	dir := filepath.Join(t.TempDir(), "state", "google")
	client := standin.Client(dir, accessURL, sendURL)
	through := &tap{to: client.Transport}
	key := keyText(t)
	kept := func(name string) []byte {
		t.Helper()
		data, err := fs.ReadFile(os.DirFS(filepath.Join(dir, "mails")), name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	send(t, &http.Client{Transport: through}, key, accessURL, sendURL, "one")
	send(t, &http.Client{Transport: through}, key, accessURL, sendURL, "two")
	for i, name := range []string{"000001.eml", "000002.eml"} {
		if !bytes.Equal(kept(name), through.messages[i]) {
			t.Errorf("%s is not the message sent", name)
		}
	}

	// The number follows the highest, not the count, and other names count for nothing.
	for _, name := range []string{"000041.eml", "000099.txt", "77.eml"} {
		if err := os.WriteFile(filepath.Join(dir, "mails", name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	through.to = standin.Client(dir, accessURL, sendURL).Transport
	send(t, &http.Client{Transport: through}, key, accessURL, sendURL, "three")
	if !bytes.Equal(kept("000042.eml"), through.messages[2]) {
		t.Error("000042.eml is not the message sent")
	}
	if got, want := names(t, dir), []string{"000001.eml", "000002.eml", "000041.eml", "000042.eml", "000099.txt", "77.eml"}; !slices.Equal(got, want) {
		t.Errorf("the folder holds %v, want %v", got, want)
	}
}

// R-3YL8-GXTV
func TestClientAnswersAnyTwoAddresses(t *testing.T) {
	t.Parallel()
	key := keyText(t)
	// A request spells some of these otherwise than they are given.
	for _, c := range [][2]string{
		{sendURL, accessURL},
		{"HTTPS://Google.example.com", "HTTPS://Google.example.com/"},
		{"http://[::1]:8080/a?b=c", "hTTp://[::1]:8080/a?b=d"},
		{"https://google.example.com:/access", "https://google.example.com:/send"},
		{"http://[::1]:/access", "http://[::1]:/send"},
		{"https://google.example.com/\"a|", "https://user@google.example.com/#a^"},
	} {
		dir := t.TempDir()
		send(t, standin.Client(dir, c[0], c[1]), key, c[0], c[1], "one")
		if got := names(t, dir); !slices.Equal(got, []string{"000001.eml"}) {
			t.Errorf("%q: the folder holds %v", c, got)
		}
	}
}

// R-BFW2-2QRB
func TestClientAnswersNowhereElse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	client := standin.Client(dir, accessURL, sendURL)
	ask := func(address string) {
		t.Helper()
		// A body that would be kept at the address for sending.
		body := `{"raw":"` + base64.URLEncoding.EncodeToString([]byte("a message")) + `"}`
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, address, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err = res.Body.Close(); err != nil {
			t.Error(err)
		}
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s is answered %d", address, res.StatusCode)
		}
	}
	google := settings.Defaults()
	elsewhere := []string{google.GoogleTokenURL, google.GoogleSendURL, "https://google.example.com/", sendURL + "/", sendURL + "?a=b", "http" + strings.TrimPrefix(sendURL, "https"), "https://example.com/send"}
	for _, address := range elsewhere {
		ask(address)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("the folder holds %v, %v", entries, err)
	}
	send(t, client, keyText(t), accessURL, sendURL, "one")
	message := func() []byte {
		t.Helper()
		data, err := fs.ReadFile(os.DirFS(dir), "mails/000001.eml")
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := message()
	for _, address := range elsewhere {
		ask(address)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"000001.eml"}) || !bytes.Equal(message(), before) {
		t.Errorf("the folder changed and holds %v", got)
	}
}
