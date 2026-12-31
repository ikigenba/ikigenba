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
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/email"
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

// tap passes every request on and keeps the message a send carries.
type tap struct {
	to       http.RoundTripper
	messages [][]byte
}

func (p *tap) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == email.SendURL {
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

// R-NHP9-CUFE
func TestClientKeepsEachMessage(t *testing.T) {
	// Not parallel: it replaces the default transport.
	network := http.DefaultTransport
	http.DefaultTransport = noNetwork{t}
	t.Cleanup(func() { http.DefaultTransport = network })

	dir := filepath.Join(t.TempDir(), "state", "google")
	client := standin.Client(dir)
	through := &tap{to: client.Transport}
	key := keyText(t)
	send := func(c *http.Client, subject string) {
		t.Helper()
		s := email.New(email.Config{
			HTTP: c, Key: key, Account: "owner@example.com", Page: "https://example.com/unsubscribe/", Now: time.Now,
		})
		if err := s.Send(t.Context(), email.Message{To: "mgreenly+one@gmail.com", Subject: subject, Body: "Un café"}); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(name string) []byte {
		t.Helper()
		data, err := fs.ReadFile(os.DirFS(filepath.Join(dir, "mails")), name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder is there before a message is: %v", err)
	}

	send(&http.Client{Transport: through}, "one")
	send(&http.Client{Transport: through}, "two")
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
	through.to = standin.Client(dir).Transport
	send(&http.Client{Transport: through}, "three")
	if !bytes.Equal(kept("000042.eml"), through.messages[2]) {
		t.Error("000042.eml is not the message sent")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "mails"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"000001.eml", "000002.eml", "000041.eml", "000042.eml", "000099.txt", "77.eml"}; !slices.Equal(names, want) {
		t.Errorf("the folder holds %v, want %v", names, want)
	}
}
