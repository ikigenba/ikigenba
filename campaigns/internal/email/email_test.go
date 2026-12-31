package email_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	htmltemplate "html/template"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/mail"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
)

const (
	account     = "owner@example.com"
	clientEmail = "sender@project.example.com"
	keyID       = "key-one"
	bearer      = "bearer-of-the-test"
	pageURL     = "https://michaelgreenly.dev/unsubscribe/"
	to          = "mgreenly+one@gmail.com"
)

var now = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// signer makes the one key the tests share, since making one is slow.
var signer = sync.OnceValue(func() *rsa.PrivateKey { return newRSA(2048) })

func newRSA(bits int) *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		panic(err)
	}
	return k
}

func pkcs8(t *testing.T, k any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func object(t *testing.T, members map[string]any) string {
	t.Helper()
	data, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func keyText(t *testing.T) string {
	t.Helper()
	return object(t, map[string]any{"client_email": clientEmail, "private_key_id": keyID, "private_key": pkcs8(t, signer())})
}

// request is what Google was asked.
type request struct {
	method, url string
	header      http.Header
	body        []byte
	left        time.Duration // until the request's deadline, 0 without one
}

// google answers the token and the send, and records both.
type google struct {
	token, send func(r *http.Request) (*http.Response, error)
	asked       []request
}

func (g *google) RoundTrip(r *http.Request) (*http.Response, error) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	seen := request{method: r.Method, url: r.URL.String(), header: r.Header.Clone(), body: data}
	if deadline, ok := r.Context().Deadline(); ok {
		seen.left = time.Until(deadline)
	}
	g.asked = append(g.asked, seen)
	if r.URL.String() == email.AccessURL {
		return g.token(r)
	}
	return g.send(r)
}

func answers(status int, body string) func(*http.Request) (*http.Response, error) {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
}

func fails(err error) func(*http.Request) (*http.Response, error) {
	return func(*http.Request) (*http.Response, error) { return nil, err }
}

func granted() func(*http.Request) (*http.Response, error) {
	return answers(http.StatusOK, `{"access_token":"`+bearer+`","expires_in":3600,"token_type":"Bearer"}`)
}

func working() *google { return &google{token: granted(), send: answers(http.StatusOK, "{}")} }

func sender(t *testing.T, transport http.RoundTripper) *email.Sender {
	t.Helper()
	return email.New(email.Config{
		HTTP: &http.Client{Transport: transport}, Key: keyText(t), Account: account, Page: pageURL,
		Now: func() time.Time { return now },
	})
}

// sent returns the message the one send carried.
func sent(t *testing.T, g *google) []byte {
	t.Helper()
	if len(g.asked) != 2 {
		t.Fatalf("Google was asked %d times, want 2", len(g.asked))
	}
	var body map[string]string
	if err := json.Unmarshal(g.asked[1].body, &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 {
		t.Fatalf("the send has %d members, want 1", len(body))
	}
	message, err := base64.URLEncoding.DecodeString(body["raw"])
	if err != nil {
		t.Fatal(err)
	}
	return message
}

// R-NLCY-I5NH
func TestExports(t *testing.T) {
	t.Parallel()
	_ = struct {
		HTTP               *http.Client
		Key, Account, Page string
		Now                func() time.Time
	}(email.Config{})
	_ = struct{ To, Subject, Body string }(email.Message{})
	_ = struct {
		build func(email.Config) *email.Sender
		send  func(*email.Sender, context.Context, email.Message) error
		valid func(string) bool
	}{email.New, (*email.Sender).Send, email.ValidKey}
	kinds := kinds()
	for i, a := range kinds {
		for j, b := range kinds {
			if a == nil || errors.Is(a, b) != (i == j) {
				t.Errorf("errors %d and %d are nil or not distinct", i, j)
			}
		}
	}
	const timeout time.Duration = email.Timeout
	if email.AccessURL != "https://oauth2.googleapis.com/token" ||
		email.SendURL != "https://gmail.googleapis.com/gmail/v1/users/me/messages/send" ||
		email.Scope != "https://www.googleapis.com/auth/gmail.send" || timeout != 10*time.Second {
		t.Error("a constant differs")
	}
}

func kinds() []error {
	return []error{email.ErrDenied, email.ErrRefused, email.ErrUnavailable, email.ErrMaybeSent}
}

// R-JX35-HYAJ
func TestValidKey(t *testing.T) {
	t.Parallel()
	good := pkcs8(t, signer())
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkcs1 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(signer())}))
	with := func(name string, value any) string {
		members := map[string]any{"client_email": clientEmail, "private_key_id": keyID, "private_key": good}
		if value == nil {
			delete(members, name)
		} else {
			members[name] = value
		}
		return object(t, members)
	}
	for name, c := range map[string]struct {
		text string
		want bool
	}{
		"whole":            {keyText(t), true},
		"other members":    {with("universe_domain", []int{1}), true},
		"no email":         {with("client_email", nil), false},
		"empty email":      {with("client_email", ""), false},
		"email no string":  {with("client_email", 7), false},
		"no id":            {with("private_key_id", nil), false},
		"empty id":         {with("private_key_id", ""), false},
		"no key":           {with("private_key", nil), false},
		"key no PEM":       {with("private_key", "secret"), false},
		"key PKCS 1":       {with("private_key", pkcs1), false},
		"key no RSA":       {with("private_key", pkcs8(t, curve)), false},
		"key short":        {with("private_key", pkcs8(t, newRSA(1024))), false},
		"names in capital": {strings.Replace(keyText(t), "client_email", "Client_Email", 1), false},
		"empty":            {"", false},
		"null":             {"null", false},
		"a list":           {"[" + keyText(t) + "]", false},
		"two objects":      {keyText(t) + keyText(t), false},
	} {
		if got := email.ValidKey(c.text); got != c.want {
			t.Errorf("%s: ValidKey is %v, want %v", name, got, c.want)
		}
	}
}

// counted counts what is read of an endless answer.
type counted struct{ read int }

func (c *counted) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	c.read += len(p)
	return len(p), nil
}
func (c *counted) Close() error { return nil }

func (c *counted) answer(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: c, Request: r}, nil
}

// R-NMKU-VXE6
func TestSendAsksForATokenAndSendsOnce(t *testing.T) {
	t.Parallel()
	g := working()
	if err := sender(t, g).Send(t.Context(), email.Message{To: to, Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if len(sent(t, g)) == 0 {
		t.Error("no message was sent")
	}
	token, send := g.asked[0], g.asked[1]
	for _, r := range g.asked {
		if r.method != http.MethodPost || r.left <= 0 || r.left > email.Timeout {
			t.Errorf("%s %s with %v left", r.method, r.url, r.left)
		}
	}
	if token.url != email.AccessURL || send.url != email.SendURL {
		t.Errorf("asked %s and then %s", token.url, send.url)
	}
	if got := send.header.Get("Authorization"); got != "Bearer "+bearer {
		t.Errorf("the send's authorization is %q", got)
	}
	if got := token.header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
		t.Errorf("the token request's type is %q", got)
	}

	form, err := url.ParseQuery(string(token.body))
	if err != nil {
		t.Fatal(err)
	}
	if got := form.Get("grant_type"); len(form) != 2 || got != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		t.Errorf("%d members and the grant type %q", len(form), got)
	}
	pieces := strings.Split(form.Get("assertion"), ".")
	if len(pieces) != 3 {
		t.Fatalf("the statement has %d parts", len(pieces))
	}
	var decoded [3][]byte
	for i, piece := range pieces {
		if decoded[i], err = base64.RawURLEncoding.DecodeString(piece); err != nil {
			t.Fatal(err)
		}
	}
	digest := sha256.Sum256([]byte(pieces[0] + "." + pieces[1]))
	if err := rsa.VerifyPKCS1v15(&signer().PublicKey, crypto.SHA256, digest[:], decoded[2]); err != nil {
		t.Error(err)
	}
	var header map[string]string
	if err := json.Unmarshal(decoded[0], &header); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"alg": "RS256", "typ": "JWT", "kid": keyID}; !reflect.DeepEqual(header, want) {
		t.Errorf("the statement's header is %v", header)
	}
	var claims struct {
		Iss, Sub, Scope, Aud string
		Iat, Exp             int64
	}
	if err := json.Unmarshal(decoded[1], &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Iss != clientEmail || claims.Sub != account || claims.Scope != email.Scope || claims.Aud != email.AccessURL {
		t.Errorf("the statement claims %+v", claims)
	}
	if claims.Iat > now.Unix() || claims.Exp <= now.Unix() || claims.Exp-claims.Iat > 3600 {
		t.Errorf("the statement runs from %d to %d", claims.Iat, claims.Exp)
	}
}

// R-NMKU-VXE6
func TestSendFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	redirects := func(r *http.Request) (*http.Response, error) {
		res, err := answers(http.StatusTemporaryRedirect, "")(r)
		res.Header.Set("Location", "https://elsewhere.example.com/")
		return res, err
	}
	for want, g := range map[int]*google{
		1: {token: redirects, send: answers(http.StatusOK, "{}")},
		2: {token: granted(), send: redirects},
	} {
		if err := sender(t, g).Send(t.Context(), email.Message{To: to}); err == nil {
			t.Error("a redirect passed for a success")
		}
		if len(g.asked) != want {
			t.Errorf("%d requests, want %d", len(g.asked), want)
		}
	}
}

// R-NMKU-VXE6
func TestSendReadsLittleOfAnAnswer(t *testing.T) {
	t.Parallel()
	const most = 64 << 10
	var long counted
	g := &google{token: long.answer, send: answers(http.StatusOK, "{}")}
	if err := sender(t, g).Send(t.Context(), email.Message{To: to}); !errors.Is(err, email.ErrUnavailable) {
		t.Errorf("an endless token answer gives %v", err)
	}
	if long.read > most {
		t.Errorf("%d bytes were read of the token's answer", long.read)
	}
	long = counted{}
	g = &google{token: granted(), send: long.answer}
	if err := sender(t, g).Send(t.Context(), email.Message{To: to}); err != nil {
		t.Error(err)
	}
	if long.read > most {
		t.Errorf("%d bytes were read of the send's answer", long.read)
	}
}

// wire answers the token itself and passes the send on to a real transport.
type wire struct{ send http.RoundTripper }

func (w wire) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == email.AccessURL {
		return granted()(r)
	}
	return w.send.RoundTrip(r)
}

// R-NMKU-VXE6 R-JZIY-9HRX
func TestSendSaysWhatBecameOfTheEmail(t *testing.T) {
	t.Parallel()
	statement := func(status int) func(*http.Request) (*http.Response, error) {
		// An answer that repeats what it was asked with, as Google's may.
		return func(r *http.Request) (*http.Response, error) {
			return answers(status, r.Header.Get("Authorization")+" "+keyID)(r)
		}
	}
	ok := answers(http.StatusOK, "{}")
	cut := errors.New("cut off with " + bearer)
	late := func(r *http.Request) (*http.Response, error) {
		trace := httptrace.ContextClientTrace(r.Context())
		trace.GetConn("")
		trace.GotConn(httptrace.GotConnInfo{})
		return nil, context.DeadlineExceeded
	}
	cases := map[string]struct {
		g    *google
		want error
	}{
		"token without answer": {&google{token: fails(cut), send: ok}, email.ErrUnavailable},
		"token unreadable":     {&google{token: answers(200, "no"), send: ok}, email.ErrUnavailable},
		"token missing":        {&google{token: answers(200, "{}"), send: ok}, email.ErrUnavailable},
		"token with a break":   {&google{token: answers(200, `{"access_token":"a\nb"}`), send: ok}, email.ErrUnavailable},
		"send without answer":  {&google{token: granted(), send: fails(cut)}, email.ErrMaybeSent},
		"send undialled":       {&google{token: granted(), send: fails(&net.OpError{Op: "dial", Err: cut})}, email.ErrUnavailable},
		"send cut off":         {&google{token: granted(), send: fails(&net.OpError{Op: "read", Err: cut})}, email.ErrMaybeSent},
		"send timed out":       {&google{token: granted(), send: late}, email.ErrMaybeSent},
	}
	for status, want := range map[int]error{
		204: email.ErrUnavailable, 302: email.ErrUnavailable, 400: email.ErrDenied, 401: email.ErrDenied, 403: email.ErrDenied,
		404: email.ErrDenied, 408: email.ErrUnavailable, 429: email.ErrUnavailable, 500: email.ErrUnavailable,
		502: email.ErrUnavailable, 503: email.ErrUnavailable, 504: email.ErrUnavailable,
	} {
		cases["token "+http.StatusText(status)] = struct {
			g    *google
			want error
		}{&google{token: statement(status), send: ok}, want}
	}
	for status, want := range map[int]error{
		204: email.ErrUnavailable, 302: email.ErrUnavailable, 400: email.ErrRefused, 401: email.ErrDenied, 403: email.ErrDenied,
		404: email.ErrRefused, 408: email.ErrUnavailable, 413: email.ErrRefused, 429: email.ErrUnavailable, 500: email.ErrUnavailable,
		502: email.ErrMaybeSent, 503: email.ErrUnavailable, 504: email.ErrMaybeSent,
	} {
		cases["send "+http.StatusText(status)] = struct {
			g    *google
			want error
		}{&google{token: granted(), send: statement(status)}, want}
	}
	for name, c := range cases {
		only(t, name, sender(t, c.g).Send(t.Context(), email.Message{To: to}), c.want)
		// Nothing is asked again, whatever the answer.
		want := []string{email.AccessURL}
		if strings.HasPrefix(name, "send ") {
			want = append(want, email.SendURL)
		}
		var asked []string
		for _, r := range c.g.asked {
			asked = append(asked, r.url)
		}
		if !reflect.DeepEqual(asked, want) {
			t.Errorf("%s: asked %v, want %v", name, asked, want)
		}
	}
}

// R-JZIY-9HRX
func TestSendWithoutAKeyOrAClient(t *testing.T) {
	t.Parallel()
	g := working()
	cfg := email.Config{HTTP: &http.Client{Transport: g}, Key: "{}", Account: account, Page: pageURL, Now: func() time.Time { return now }}
	only(t, "no key", email.New(cfg).Send(t.Context(), email.Message{To: to}), email.ErrDenied)
	if len(g.asked) != 0 {
		t.Error("Google was asked without a key")
	}
	cfg.HTTP, cfg.Key = nil, keyText(t)
	only(t, "no client", email.New(cfg).Send(t.Context(), email.Message{To: to}), email.ErrUnavailable)
}

// R-JZIY-9HRX
func TestSendOverARealTransport(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer server.Close()
	var dialer net.Dialer
	lost := &http.Transport{DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, server.Listener.Addr().String())
	}}
	only(t, "answer lost", sender(t, wire{lost}).Send(t.Context(), email.Message{To: to}), email.ErrMaybeSent)
	unreached := &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no route")
	}}
	only(t, "no connection", sender(t, wire{unreached}).Send(t.Context(), email.Message{To: to}), email.ErrUnavailable)
}

// only checks that err matches want and no other kind, and tells no secret.
func only(t *testing.T, name string, err, want error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", name)
		return
	}
	for _, kind := range kinds() {
		if errors.Is(err, kind) != errors.Is(want, kind) {
			t.Errorf("%s: got %v, want %v", name, err, want)
		}
	}
	for _, secret := range []string{bearer, keyID, "PRIVATE KEY"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error tells a secret", name)
		}
	}
}

// written sends m and returns the message read back, with its two bodies.
func written(t *testing.T, m email.Message) (raw []byte, header mail.Header, bodies [2]string) {
	t.Helper()
	g := working()
	if err := sender(t, g).Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	raw = sent(t, g)
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	media, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil || media != "multipart/alternative" {
		t.Fatalf("the message is %q, %v", media, err)
	}
	parts := multipart.NewReader(message.Body, params["boundary"])
	for i, want := range []string{"text/plain", "text/html"} {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		media, params, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil || media != want || !strings.EqualFold(params["charset"], "utf-8") {
			t.Errorf("part %d is %q in %q, %v", i, media, params["charset"], err)
		}
		data, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		bodies[i] = strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	if _, err := parts.NextPart(); !errors.Is(err, io.EOF) {
		t.Errorf("after the two parts comes %v", err)
	}
	return raw, message.Header, bodies
}

// piece and data are what the templates are given.
type piece struct{ Text, URL string }

type data struct {
	Paragraphs     [][][]piece
	UnsubscribeURL string
}

// rendered is what the templates give for d.
func rendered(t *testing.T, d data) (bodies [2]string) {
	t.Helper()
	var text, page strings.Builder
	if err := template.Must(template.ParseFS(campaigns.Assets(), "email.txt")).ExecuteTemplate(&text, "email", d); err != nil {
		t.Fatal(err)
	}
	if err := htmltemplate.Must(htmltemplate.ParseFS(campaigns.Assets(), "email.html")).ExecuteTemplate(&page, "email", d); err != nil {
		t.Fatal(err)
	}
	return [2]string{text.String(), page.String()}
}

const leadsTo = "https://michaelgreenly.dev/unsubscribe/#e=mgreenly%2Bone%40gmail.com"

// R-K0QU-N9IM
func TestMessage(t *testing.T) {
	t.Parallel()
	const line = "Un café <b>=_ and = at the end ="
	_, header, bodies := written(t, email.Message{To: to, Subject: "é <b>", Body: line})
	for name, want := range map[string]string{"From": account, "To": to} {
		list, err := header.AddressList(name)
		if err != nil || len(header[name]) != 1 || len(list) != 1 || list[0].Address != want || list[0].Name != "" {
			t.Errorf("%s is %v, %v", name, header[name], err)
		}
	}
	for _, name := range []string{"Cc", "Bcc"} {
		if header.Get(name) != "" {
			t.Errorf("the message has a %s", name)
		}
	}
	if date, err := header.Date(); err != nil || !date.Equal(now) {
		t.Errorf("the date is %v, %v", date, err)
	}
	if want := rendered(t, data{[][][]piece{{{{Text: line}}}}, leadsTo}); bodies != want {
		t.Errorf("the bodies are %q, want %q", bodies, want)
	}
	if !strings.Contains(bodies[0], line) {
		t.Error("the plain text does not hold the body as given")
	}
}

// R-K0QU-N9IM
func TestSubjectReadsBackAsGiven(t *testing.T) {
	t.Parallel()
	for _, subject := range []string{
		"", "plain words", "é <b>", " spaces around ", "=?utf-8?q?words?=", "a\r\nBcc: other@example.com",
		strings.Repeat("long ", 500) + "end", strings.Repeat("aé€😀", 300),
	} {
		raw, header, _ := written(t, email.Message{To: to, Subject: subject, Body: "b"})
		got, err := new(mime.WordDecoder).DecodeHeader(header.Get("Subject"))
		if err != nil || got != subject {
			t.Errorf("the subject %q reads back as %q, %v", subject, got, err)
		}
		if header.Get("Bcc") != "" {
			t.Errorf("the subject %q became another field", subject)
		}
		for line := range bytes.SplitSeq(raw, []byte("\r\n")) {
			if len(line) > 998 || bytes.ContainsFunc(line, func(r rune) bool { return r > '~' }) {
				t.Errorf("a line mail can't carry: %q", line)
			}
		}
	}
}

// R-K0QU-N9IM
func TestOneAddressAlone(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "a@example.com, b@example.com", "A <a@example.com>", "a@example.com\r\nBcc: b@example.com"} {
		g := working()
		only(t, bad, sender(t, g).Send(t.Context(), email.Message{To: bad}), email.ErrUnavailable)
		if len(g.asked) != 0 {
			t.Errorf("Google was asked to send to %q", bad)
		}
	}
}

// R-K1YR-119B
func TestData(t *testing.T) {
	t.Parallel()
	const a = "https://example.com/a"
	for body, want := range map[string][][][]piece{
		"":                                     nil,
		"\n \t\r\n\n":                          nil,
		"one":                                  {{{{Text: "one"}}}},
		"one\ntwo\r\nthree\r\n":                {{{{Text: "one"}}, {{Text: "two"}}, {{Text: "three"}}}},
		"\n\none\r\n\r\ntwo\n  \n\nthree\n":    {{{{Text: "one"}}}, {{{Text: "two"}}}, {{{Text: "three"}}}},
		"  kept as given ":                     {{{{Text: "  kept as given "}}}},
		"See [my page](" + a + ").":            {{{{Text: "See "}, {"my page", a}, {Text: "."}}}},
		"[x](" + a + ")[y](" + a + "?b=1&c=é)": {{{{"x", a}, {"y", a + "?b=1&c=é"}}}},
		"[x](http://example.com/) [](" + a + ") [x] (" + a + ")": {{{{Text: "[x](http://example.com/) [](" + a + ") [x] (" + a + ")"}}}},
		"[x](https://example.com/a b) [[x](" + a + ")":           {{{{Text: "[x](https://example.com/a b) ["}, {"x", a}}}},
	} {
		_, _, bodies := written(t, email.Message{To: to, Body: body})
		if want := rendered(t, data{want, leadsTo}); bodies != want {
			t.Errorf("the body %q gives %q, want %q", body, bodies, want)
		}
	}
}
