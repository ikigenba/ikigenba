package cli_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/cli"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/tools"
)

const (
	integrationAccess  = "fixture-access-token"
	integrationAccount = "sender@example.com"
	integrationLeave   = "https://example.com/leave/"
	integrationTo      = "mgreenly+one@gmail.com"
)

// integrationKey is one key for every test, since making one is slow.
var integrationKey = sync.OnceValue(func() string {
	k, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		panic(e)
	}
	der, e := x509.MarshalPKCS8PrivateKey(k)
	if e != nil {
		panic(e)
	}
	text, e := json.Marshal(map[string]string{"client_email": "campaigns@project.example.com", "private_key_id": "one", "private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))})
	if e != nil {
		panic(e)
	}
	return string(text)
})

// integrationNoKey requires that b holds no secret line of the key, and quotes
// nothing when it does.
func integrationNoKey(t *testing.T, b []byte) {
	t.Helper()
	var members map[string]string
	if e := json.Unmarshal([]byte(integrationKey()), &members); e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(strings.TrimSpace(members["private_key"]), "\n")
	for _, line := range lines[1 : len(lines)-1] {
		if strings.Contains(string(b), line) {
			t.Fatal("the key was told")
		}
	}
}

// seedEmailPiece makes a campaign with one member and answers its email piece.
func seedEmailPiece(t *testing.T, dir string) string {
	t.Helper()
	d := integrationDatabase(t, dir)
	st := store.New(d, store.Config{Now: func() time.Time { return integrationTime }, Rand: &integrationRandom{}})
	c, err := st.CreateCampaign(context.Background(), store.Campaign{Name: "emails", CreatedUserID: "owner", Channels: []string{store.ChannelEmail}, Destination: integrationPage})
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := st.AddMember(context.Background(), store.MemberInput{Campaign: c.ID, Candidate: "cand_0000000000000001", UserID: "owner", Channels: c.Channels})
	if err = errors.Join(err, d.Close()); err != nil {
		t.Fatal(err)
	}
	return m.Pieces[0].Piece.ID
}

func emailTo(piece string) map[string]any {
	return map[string]any{"piece": piece, "to": integrationTo, "subject": "chosen subject", "body": "chosen body"}
}

// emailEnv is the environment of a run that can send.
func emailEnv(more map[string]string) map[string]string {
	env := map[string]string{"CAMPAIGNS_GOOGLE_KEY": integrationKey(), "CAMPAIGNS_GOOGLE_ACCOUNT": integrationAccount, "CAMPAIGNS_UNSUBSCRIBE_PAGE": integrationLeave}
	for k, v := range more {
		env[k] = v
	}
	return env
}

// checkMessage requires the message to be the one emailTo asks for, by the settings emailEnv gives and
// the run's clock.
func checkMessage(t *testing.T, raw string) {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	date, err := m.Header.Date()
	if err != nil || !date.Equal(integrationTime.Truncate(time.Second)) {
		t.Errorf("date %v %v", date, err)
	}
	from, err := mail.ParseAddress(m.Header.Get("From"))
	if err != nil || from.Address != integrationAccount {
		t.Errorf("from %v %v", from, err)
	}
	to, err := mail.ParseAddress(m.Header.Get("To"))
	if err != nil || to.Address != integrationTo {
		t.Errorf("to %v %v", to, err)
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	part, err := multipart.NewReader(m.Body, params["boundary"]).NextPart()
	if err != nil {
		t.Fatal(err)
	}
	var body io.Reader = part
	if part.Header.Get("Content-Transfer-Encoding") == "base64" {
		body = base64.NewDecoder(base64.StdEncoding, part)
	}
	text, err := io.ReadAll(body)
	if err != nil || !strings.Contains(string(text), "chosen body") || !strings.Contains(string(text), integrationLeave+"#e="+url.QueryEscape(integrationTo)) {
		t.Errorf("text %q %v", text, err)
	}
}

// folder returns the files under dir by name.
func folder(t *testing.T, dir string) map[string]string {
	t.Helper()
	held := os.DirFS(dir)
	entries, err := fs.ReadDir(held, ".")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, entry := range entries {
		content, err := fs.ReadFile(held, entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = string(content)
	}
	return files
}

// R-K4EJ-SKQP R-NNSR-9P4V R-NIX5-QM63
func TestRunInASandboxKeepsEveryEmail(t *testing.T) {
	for name, value := range map[string]string{"empty": "", "zero": "0", "named": "wip"} {
		for _, noHTTP := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				piece := seedEmailPiece(t, dir)
				r := startIntegration(t, integrationOptions{dir: dir, nilHTTP: noHTTP, env: emailEnv(map[string]string{"IKIGENBA_SANDBOX": value})})
				integrationTree(t, dir)
				var sent tools.PieceChange
				r.call("send_email", emailTo(piece), &sent)
				if !sent.Changed {
					t.Errorf("sent %+v", sent)
				}
				integrationTree(t, dir, "sandbox-google")
				// A page is still asked for through HTTP.
				want := []string{}
				if !noHTTP {
					r.create("checked")
					want = append(want, "GET "+integrationPage)
				}
				if code := r.stop(); code != cli.ExitSuccess {
					t.Fatal(code)
				}
				integrationTree(t, dir, "sandbox-google")
				if asked := r.site.requests(); !slices.Equal(asked, want) {
					t.Errorf("asked %v, want %v", asked, want)
				}
				kept := folder(t, filepath.Join(dir, "state", "sandbox-google", "mails"))
				if len(kept) != 1 {
					t.Fatalf("kept %v", kept)
				}
				checkMessage(t, kept["000001.eml"])
			})
		}
	}
}

// R-K4EJ-SKQP R-NIX5-QM63
func TestRunSendsEmailThroughHTTP(t *testing.T) {
	dir := t.TempDir()
	piece := seedEmailPiece(t, dir)
	mails := filepath.Join(dir, "state", "sandbox-google", "mails")
	if err := os.MkdirAll(mails, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mails, "000001.eml"), []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := startIntegration(t, integrationOptions{dir: dir, env: emailEnv(nil)})
	r.call("send_email", emailTo(piece), nil)
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
	if kept := folder(t, mails); len(kept) != 1 || kept["000001.eml"] != "earlier" {
		t.Errorf("the stand-in's folder holds %v", kept)
	}
	if asked := r.site.requests(); len(asked) != 2 || asked[0] != "POST "+email.AccessURL || asked[1] != "POST "+email.SendURL {
		t.Fatalf("asked %v", asked)
	}
	form, err := url.ParseQuery(r.site.posted(email.AccessURL)[0])
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(form.Get("assertion"), ".")
	if len(parts) != 3 {
		t.Fatalf("statement of %d parts", len(parts))
	}
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claimed struct{ Iss, Sub string }
	if err = json.Unmarshal(claims, &claimed); err != nil || claimed.Iss != "campaigns@project.example.com" || claimed.Sub != integrationAccount {
		t.Errorf("claimed %+v %v", claimed, err)
	}
	checkMessage(t, postedMessage(t, r.site))
}

// postedMessage is the one message the site was asked to send.
func postedMessage(t *testing.T, site *integrationSite) string {
	t.Helper()
	posted := site.posted(email.SendURL)
	if len(posted) != 1 {
		t.Fatalf("%d messages were posted", len(posted))
	}
	var sent struct{ Raw string }
	if err := json.Unmarshal([]byte(posted[0]), &sent); err != nil {
		t.Fatal(err)
	}
	message, err := base64.URLEncoding.DecodeString(sent.Raw)
	if err != nil {
		t.Fatal(err)
	}
	return string(message)
}

// R-5VEV-1IOG
func TestRunSendsEmailUnderTheOwnersName(t *testing.T) {
	const owner = "Zoë Fixture, \"Owner\""
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"set":                {map[string]string{"CAMPAIGNS_OWNER_NAME": owner}, owner},
		"unset":              {nil, ""},
		"set in a sandbox":   {map[string]string{"CAMPAIGNS_OWNER_NAME": owner, "IKIGENBA_SANDBOX": "1"}, owner},
		"unset in a sandbox": {map[string]string{"IKIGENBA_SANDBOX": "1"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			piece := seedEmailPiece(t, dir)
			r := startIntegration(t, integrationOptions{dir: dir, env: emailEnv(tc.env)})
			r.call("send_email", emailTo(piece), nil)
			if code := r.stop(); code != cli.ExitSuccess {
				t.Fatal(code)
			}
			var raw string
			if _, sandboxed := tc.env["IKIGENBA_SANDBOX"]; sandboxed {
				raw = folder(t, filepath.Join(dir, "state", "sandbox-google", "mails"))["000001.eml"]
			} else {
				raw = postedMessage(t, r.site)
			}
			m, err := mail.ReadMessage(strings.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			from, err := mail.ParseAddress(m.Header.Get("From"))
			if err != nil {
				t.Fatal(err)
			}
			if from.Name != tc.want {
				t.Errorf("from %q, want %q", from.Name, tc.want)
			}
		})
	}
}

// R-K4EJ-SKQP R-NIX5-QM63
func TestRunThatCannotSend(t *testing.T) {
	for name, tc := range map[string]struct {
		env     map[string]string
		nilHTTP bool
		want    string
	}{
		"no client":           {emailEnv(nil), true, tools.RefuseGoogle},
		"no key":              {nil, false, tools.RefuseDenied},
		"no key in a sandbox": {map[string]string{"IKIGENBA_SANDBOX": "1"}, false, tools.RefuseDenied},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			piece := seedEmailPiece(t, dir)
			r := startIntegration(t, integrationOptions{dir: dir, nilHTTP: tc.nilHTTP, env: tc.env})
			r.refuse("send_email", emailTo(piece), tc.want)
			if code := r.stop(); code != cli.ExitSuccess {
				t.Fatal(code)
			}
			integrationTree(t, dir)
			if asked := r.site.requests(); len(asked) != 0 {
				t.Errorf("asked %v", asked)
			}
		})
	}
}
