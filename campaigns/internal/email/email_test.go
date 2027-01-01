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
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
)

const (
	account     = "owner@example.com"
	clientEmail = "sender@project.example.com"
	keyID       = "key-one"
	bearer      = "bearer-of-the-test"
	pageURL     = "https://michaelgreenly.dev/unsubscribe/"
	accessURL   = "https://google.example.com/access"
	sendURL     = "https://google.example.com/send"
	scope       = "https://google.example.com/scope"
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
	if r.URL.String() == accessURL {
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

func config(t *testing.T, transport http.RoundTripper) email.Config {
	t.Helper()
	return email.Config{
		HTTP: &http.Client{Transport: transport}, Key: keyText(t), Account: account, Page: pageURL,
		TokenURL: accessURL, SendURL: sendURL, Scope: scope, Timeout: time.Minute,
		Now: func() time.Time { return now },
	}
}

func sender(t *testing.T, transport http.RoundTripper) *email.Sender {
	t.Helper()
	return email.New(config(t, transport))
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

// fields lists the fields of a struct type in order, each with its type.
func fields(typ reflect.Type) []string {
	var all []string
	for i := range typ.NumField() {
		all = append(all, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	return all
}

// R-B199-HHUZ
func TestConfigFields(t *testing.T) {
	t.Parallel()
	want := []string{
		"HTTP *http.Client", "Key string", "Account string", "Name string", "Page string", "TokenURL string", "SendURL string", "Scope string",
		"Timeout time.Duration", "Now func() time.Time",
	}
	if got := fields(reflect.TypeFor[email.Config]()); !reflect.DeepEqual(got, want) {
		t.Errorf("the fields are %q, want %q", got, want)
	}
}

// R-B2H5-V9LO
func TestMessageFields(t *testing.T) {
	t.Parallel()
	want := []string{"To string", "Subject string", "Body string"}
	if got := fields(reflect.TypeFor[email.Message]()); !reflect.DeepEqual(got, want) {
		t.Errorf("the fields are %q, want %q", got, want)
	}
}

// R-B3P2-91CD
func TestFunctions(t *testing.T) {
	t.Parallel()
	// Each assignment compiles only for the exact signature.
	_ = struct {
		build func(email.Config) *email.Sender
		send  func(*email.Sender, context.Context, email.Message) error
		valid func(string) bool
	}{email.New, (*email.Sender).Send, email.ValidKey}
}

// R-B4WY-MT32
func TestErrorsAreDistinct(t *testing.T) {
	t.Parallel()
	kinds := kinds()
	for i, a := range kinds {
		for j, b := range kinds {
			if a == nil || errors.Is(a, b) != (i == j) {
				t.Errorf("errors %d and %d are nil or not distinct", i, j)
			}
		}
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

// counted counts what is read of an answer far longer than one may be.
type counted struct{ read int }

func (c *counted) Read(p []byte) (int, error) {
	if c.read >= 1<<20 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = ' '
	}
	c.read += len(p)
	return len(p), nil
}
func (c *counted) Close() error { return nil }

func (c *counted) answer(status int) func(*http.Request) (*http.Response, error) {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: c, Request: r}, nil
	}
}

// urls lists where Google was asked, in order.
func (g *google) urls() []string {
	var all []string
	for _, r := range g.asked {
		all = append(all, r.url)
	}
	return all
}

// tokenForm sends one email and returns the form its token was asked with.
func tokenForm(t *testing.T, cfg email.Config, g *google) url.Values {
	t.Helper()
	if err := email.New(cfg).Send(t.Context(), email.Message{To: to, Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if len(g.asked) == 0 || g.asked[0].url != accessURL {
		t.Fatalf("asked %v, want a token first", g.urls())
	}
	form, err := url.ParseQuery(string(g.asked[0].body))
	if err != nil {
		t.Fatal(err)
	}
	return form
}

// statement is the JWT a token was asked with: the text its signature covers,
// the signature, and the members of its header and its claims.
type statement struct {
	signed         string
	signature      []byte
	header, claims map[string]json.RawMessage
}

func parseStatement(t *testing.T, assertion string) statement {
	t.Helper()
	pieces := strings.Split(assertion, ".")
	if len(pieces) != 3 {
		t.Fatalf("the statement has %d parts, want 3", len(pieces))
	}
	var decoded [3][]byte
	for i, piece := range pieces {
		var err error
		if decoded[i], err = base64.RawURLEncoding.DecodeString(piece); err != nil {
			t.Fatal(err)
		}
	}
	s := statement{signed: pieces[0] + "." + pieces[1], signature: decoded[2]}
	if err := json.Unmarshal(decoded[0], &s.header); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(decoded[1], &s.claims); err != nil {
		t.Fatal(err)
	}
	return s
}

// stated returns the statement of one email sent with the test's config at the
// time at.
func stated(t *testing.T, at time.Time) statement {
	t.Helper()
	g := working()
	cfg := config(t, g)
	cfg.Now = func() time.Time { return at }
	return parseStatement(t, tokenForm(t, cfg, g).Get("assertion"))
}

// member reads one member of a statement, which must be there.
func member[T any](t *testing.T, members map[string]json.RawMessage, name string) T {
	t.Helper()
	var value *T
	if err := json.Unmarshal(members[name], &value); err != nil || value == nil {
		t.Fatalf("the statement's %s is %q, %v", name, members[name], err)
	}
	return *value
}

// times are far on both sides of the real clock, which must play no part.
func times() []time.Time {
	return []time.Time{
		time.Date(2001, 2, 3, 4, 5, 6, 999_999_999, time.UTC),
		time.Date(2100, 2, 3, 4, 5, 6, 0, time.UTC),
	}
}

// R-B64V-0KTR
func TestTokenIsAskedWithAForm(t *testing.T) {
	t.Parallel()
	g := working()
	form := tokenForm(t, config(t, g), g)
	asked := g.asked[0]
	if asked.method != http.MethodPost {
		t.Errorf("the token is asked for with a %s", asked.method)
	}
	if media, _, err := mime.ParseMediaType(asked.header.Get("Content-Type")); err != nil || media != "application/x-www-form-urlencoded" {
		t.Errorf("the token request's type is %q, %v", media, err)
	}
	if got, want := form["grant_type"], []string{"urn:ietf:params:oauth:grant-type:jwt-bearer"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the grant type is %q", got)
	}
	if got := form["assertion"]; len(got) != 1 {
		t.Fatalf("%d assertions, want 1", len(got))
	}
	parseStatement(t, form.Get("assertion"))
}

// R-6DPC-S2SV
func TestStatementIsSigned(t *testing.T) {
	t.Parallel()
	s := stated(t, now)
	if got := member[string](t, s.header, "alg"); got != "RS256" {
		t.Errorf("the statement says it is signed %q", got)
	}
	digest := sha256.Sum256([]byte(s.signed))
	if err := rsa.VerifyPKCS1v15(&signer().PublicKey, crypto.SHA256, digest[:], s.signature); err != nil {
		t.Error(err)
	}
}

// R-6EX9-5UJK
func TestStatementIssuer(t *testing.T) {
	t.Parallel()
	if got := member[string](t, stated(t, now).claims, "iss"); got != clientEmail {
		t.Errorf("iss is %q, want %q", got, clientEmail)
	}
}

// R-B7CR-ECKG
func TestStatementAudience(t *testing.T) {
	t.Parallel()
	// The second is asked for as the first, and still stated as given.
	for _, address := range []string{accessURL, "HTTPS" + strings.TrimPrefix(accessURL, "https")} {
		g := working()
		cfg := config(t, g)
		cfg.TokenURL = address
		if got := member[string](t, parseStatement(t, tokenForm(t, cfg, g).Get("assertion")).claims, "aud"); got != address {
			t.Errorf("aud is %q, want %q", got, address)
		}
	}
}

// R-6URY-4V6L
func TestStatementIsNotIssuedAhead(t *testing.T) {
	t.Parallel()
	for _, at := range times() {
		if iat := time.Unix(member[int64](t, stated(t, at).claims, "iat"), 0); iat.After(at) {
			t.Errorf("iat is %v, after %v", iat, at)
		}
	}
}

// R-6VZU-IMXA
func TestStatementHasNotExpired(t *testing.T) {
	t.Parallel()
	for _, at := range times() {
		if exp := time.Unix(member[int64](t, stated(t, at).claims, "exp"), 0); !exp.After(at) {
			t.Errorf("exp is %v, not after %v", exp, at)
		}
	}
}

// R-Z06L-L1ZL
func TestStatementLastsAnHourAtMost(t *testing.T) {
	t.Parallel()
	for _, at := range times() {
		claims := stated(t, at).claims
		if lasts := member[int64](t, claims, "exp") - member[int64](t, claims, "iat"); lasts > 3600 {
			t.Errorf("exp is %d seconds after iat", lasts)
		}
	}
}

// R-6IKY-B5RN
func TestStatementSubject(t *testing.T) {
	t.Parallel()
	if got := member[string](t, stated(t, now).claims, "sub"); got != account {
		t.Errorf("sub is %q, want %q", got, account)
	}
}

// R-B9SK-5W1U
func TestStatementScope(t *testing.T) {
	t.Parallel()
	if got := member[string](t, stated(t, now).claims, "scope"); got != scope {
		t.Errorf("scope is %q, want %q", got, scope)
	}
}

// R-BB0G-JNSJ
func TestSendBearsTheToken(t *testing.T) {
	t.Parallel()
	for _, token := range []string{bearer, "another-token"} {
		g := &google{token: answers(http.StatusOK, `{"access_token":"`+token+`"}`), send: answers(http.StatusOK, "{}")}
		if err := sender(t, g).Send(t.Context(), email.Message{To: to}); err != nil {
			t.Fatal(err)
		}
		posts := 0
		for _, r := range g.asked {
			if r.url != sendURL {
				continue
			}
			posts++
			if r.method != http.MethodPost {
				t.Errorf("the email is handed over with a %s", r.method)
			}
			if got, want := r.header["Authorization"], []string{"Bearer " + token}; !reflect.DeepEqual(got, want) {
				t.Errorf("the authorization is %q, want %q", got, want)
			}
		}
		if posts == 0 {
			t.Error("no email was handed over")
		}
	}
}

// R-6NGJ-U8QF
func TestSendBodyIsTheRawMessage(t *testing.T) {
	t.Parallel()
	// A run of question marks needs the letters in which the encodings differ,
	// and subjects one byte apart need every padding.
	paddings := map[int]bool{}
	for _, subject := range []string{"a", "ab", "abc"} {
		g := working()
		if err := sender(t, g).Send(t.Context(), email.Message{To: to, Subject: subject, Body: "?????????"}); err != nil {
			t.Fatal(err)
		}
		raw := sent(t, g)
		paddings[len(raw)%3] = true
		message, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if got := message.Header.Get("Subject"); got != subject {
			t.Errorf("raw is a message about %q, want %q", got, subject)
		}
	}
	if len(paddings) != 3 {
		t.Errorf("the messages need %d paddings, want all 3", len(paddings))
	}
}

// R-6OOG-80H4
func TestSendSucceedsOn200(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{"id":"one"}`, "", "not JSON"} {
		g := &google{token: granted(), send: answers(http.StatusOK, body)}
		if err := sender(t, g).Send(t.Context(), email.Message{To: to}); err != nil {
			t.Errorf("a 200 with the body %q gives %v", body, err)
		}
	}
}

// R-BC8C-XFJ8
func TestSendMakesTwoRequests(t *testing.T) {
	t.Parallel()
	both := []string{accessURL, sendURL}
	for name, c := range map[string]struct {
		g    *google
		want []string
	}{
		"sent":          {working(), both},
		"send failing":  {&google{token: granted(), send: answers(http.StatusServiceUnavailable, "")}, both},
		"send denied":   {&google{token: granted(), send: answers(http.StatusUnauthorized, "")}, both},
		"send lost":     {&google{token: granted(), send: fails(errors.New("lost"))}, both},
		"token failing": {&google{token: answers(http.StatusServiceUnavailable, ""), send: answers(http.StatusOK, "{}")}, both[:1]},
		"token lost":    {&google{token: fails(errors.New("lost")), send: answers(http.StatusOK, "{}")}, both[:1]},
	} {
		_ = sender(t, c.g).Send(t.Context(), email.Message{To: to})
		if got := c.g.urls(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: asked %v, want %v", name, got, c.want)
		}
	}
}

// R-6R48-ZJYI
func TestSendFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	const elsewhere = "https://elsewhere.example.com/"
	for _, status := range []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	} {
		redirects := func(r *http.Request) (*http.Response, error) {
			res, err := answers(status, "")(r)
			res.Header.Set("Location", elsewhere)
			return res, err
		}
		for name, c := range map[string]struct {
			g    *google
			want string // the last address asked, which answered the redirect
		}{
			"token": {&google{token: redirects, send: answers(http.StatusOK, "{}")}, accessURL},
			"send":  {&google{token: granted(), send: redirects}, sendURL},
		} {
			_ = sender(t, c.g).Send(t.Context(), email.Message{To: to})
			if got := c.g.urls(); len(got) == 0 || got[len(got)-1] != c.want {
				t.Errorf("%s answered %d: asked %v, want %s last", name, status, got, c.want)
			}
		}
	}
}

// R-BDG9-B79X
func TestSendGivesEachRequestATimeout(t *testing.T) {
	t.Parallel()
	patient, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	for name, ctx := range map[string]context.Context{"no deadline": t.Context(), "a later deadline": patient} {
		for _, timeout := range []time.Duration{5 * time.Second, time.Minute} {
			g := working()
			cfg := config(t, g)
			cfg.Timeout = timeout
			if err := email.New(cfg).Send(ctx, email.Message{To: to}); err != nil {
				t.Fatal(err)
			}
			if len(g.asked) != 2 {
				t.Fatalf("Google was asked %d times, want 2", len(g.asked))
			}
			for _, r := range g.asked {
				if r.left <= 0 || r.left > timeout {
					t.Errorf("%s: %s has %v left of %v", name, r.url, r.left, timeout)
				}
			}
		}
	}
}

// R-6TK1-R3FW
func TestSendReadsLittleOfAnAnswer(t *testing.T) {
	t.Parallel()
	const most = 65_536
	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusServiceUnavailable} {
		var token, send counted
		for _, g := range []*google{
			{token: token.answer(status), send: answers(http.StatusOK, "{}")},
			{token: granted(), send: send.answer(status)},
		} {
			_ = sender(t, g).Send(t.Context(), email.Message{To: to})
		}
		if token.read > most || send.read > most {
			t.Errorf("answered %d: %d bytes were read of the token's answer and %d of the send's", status, token.read, send.read)
		}
	}
}

// wire answers the token itself and passes the send on to a real transport.
type wire struct{ send http.RoundTripper }

func (w wire) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == accessURL {
		return granted()(r)
	}
	return w.send.RoundTrip(r)
}

// R-JZIY-9HRX
func TestSendSaysWhatBecameOfTheEmail(t *testing.T) {
	t.Parallel()
	repeats := func(status int) func(*http.Request) (*http.Response, error) {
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
		}{&google{token: repeats(status), send: ok}, want}
	}
	for status, want := range map[int]error{
		204: email.ErrUnavailable, 302: email.ErrUnavailable, 400: email.ErrRefused, 401: email.ErrDenied, 403: email.ErrDenied,
		404: email.ErrRefused, 408: email.ErrUnavailable, 413: email.ErrRefused, 429: email.ErrUnavailable, 500: email.ErrUnavailable,
		502: email.ErrMaybeSent, 503: email.ErrUnavailable, 504: email.ErrMaybeSent,
	} {
		cases["send "+http.StatusText(status)] = struct {
			g    *google
			want error
		}{&google{token: granted(), send: repeats(status)}, want}
	}
	for name, c := range cases {
		only(t, name, sender(t, c.g).Send(t.Context(), email.Message{To: to}), c.want)
		// Nothing is asked again, whatever the answer.
		want := []string{accessURL}
		if strings.HasPrefix(name, "send ") {
			want = append(want, sendURL)
		}
		if asked := c.g.urls(); !reflect.DeepEqual(asked, want) {
			t.Errorf("%s: asked %v, want %v", name, asked, want)
		}
	}
}

// R-JZIY-9HRX
func TestSendWithoutAKeyOrAClient(t *testing.T) {
	t.Parallel()
	g := working()
	cfg := config(t, g)
	cfg.Key = "{}"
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

// R-6B9K-0JBH
func TestFromBearsTheName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"", "Dana", "Dana Owner", "é", "Owner, Dana", `Dana "D" Owner`, `back\slash\`, "D. (Dana) Owner", "Dana <b@example.com>", "b@example.com",
		" spaces  around ", " ", "=?utf-8?q?words?=", "é =?utf-8?q?words?=", `é, "D"`, "a\tb", "a\r\nBcc: b@example.com",
		strings.Repeat("long ", 500) + "end", strings.Repeat(`"`, 800), strings.Repeat("aé€😀", 300),
	} {
		g := working()
		cfg := config(t, g)
		cfg.Name = name
		if err := email.New(cfg).Send(t.Context(), email.Message{To: to, Subject: "s", Body: "b"}); err != nil {
			t.Fatal(err)
		}
		raw := sent(t, g)
		message, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		from, err := message.Header.AddressList("From")
		if want := []*mail.Address{{Name: name, Address: account}}; err != nil || len(message.Header["From"]) != 1 || !reflect.DeepEqual(from, want) {
			t.Errorf("the name %q gives %q, %v", name, message.Header["From"], err)
		}
		written := message.Header.Get("From")
		if name == "" && written != account && written != "<"+account+">" {
			t.Errorf("without a name From is %q, want the account alone", written)
		}
		// Each encoded word holds whole characters, so it decodes by itself.
		for _, word := range strings.Fields(written) {
			if !strings.HasPrefix(word, "=?") {
				continue
			}
			if got, err := new(mime.WordDecoder).Decode(word); err != nil || !utf8.ValidString(got) {
				t.Errorf("the word %q of the name %q gives %q, %v", word, name, got, err)
			}
		}
		if message.Header.Get("Bcc") != "" {
			t.Errorf("the name %q became another field", name)
		}
		// RFC 5322 bounds a line, and RFC 2047 one that holds an encoded word.
		head, _, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
		for line := range bytes.SplitSeq(head, []byte("\r\n")) {
			most := 998
			if bytes.Contains(line, []byte("=?")) {
				most = 76
			}
			if len(line) > most || bytes.ContainsFunc(line, func(r rune) bool { return r > '~' }) {
				t.Errorf("a line mail can't carry: %q", line)
			}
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
