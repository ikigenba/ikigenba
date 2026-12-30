package google_test

import (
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
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

func pemOf(t *testing.T, kind string, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

func keyText(t *testing.T, members map[string]any) string {
	t.Helper()
	text, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// wholeFile has the members of the file Google hands over, with an address of
// its own for the token endpoint.
func wholeFile(t *testing.T) map[string]any {
	t.Helper()
	file := map[string]any{"client_email": keyEmail, "private_key_id": keyID, "private_key": pemOf(t, "PRIVATE KEY", private())}
	for name, value := range map[string]string{
		"type": "service_account", "project_id": "p", "client_id": "1", "universe_domain": "googleapis.com",
	} {
		file[name] = value
	}
	file["token_uri"] = "https://elsewhere.example.com/token"
	return file
}

func TestParseKey(t *testing.T) {
	// R-5A98-2U89
	usable := pemOf(t, "PRIVATE KEY", private())
	with := func(name string, value any) string {
		all := map[string]any{"client_email": keyEmail, "private_key_id": keyID, "private_key": usable}
		all[name] = value
		if value == nil {
			delete(all, name)
		}
		return keyText(t, all)
	}
	whole := with("type", "service_account")
	for name, text := range map[string]string{
		"three members":    with("", nil),
		"whole file":       keyText(t, wholeFile(t)),
		"spaces around":    " \n" + whole + "\n",
		"text after block": with("private_key", usable+"and more"),
	} {
		key, err := google.ParseKey(text)
		if err != nil || key.Email != keyEmail || key.ID != keyID || !private().Equal(key.Private) {
			t.Errorf("%s: %v", name, err)
		}
	}

	small, err := rsa.GenerateKey(rand.Reader, private().N.BitLen()-1)
	if err != nil {
		t.Fatal(err)
	}
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	older := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private())}))
	refused := map[string]string{
		"empty":               "",
		"null":                "null",
		"array":               "[" + whole + "]",
		"string":              `"` + keyEmail + `"`,
		"cut short":           whole[:len(whole)/2],
		"cut at the end":      whole[:len(whole)-1],
		"two objects":         whole + whole,
		"no email":            with("client_email", nil),
		"empty email":         with("client_email", ""),
		"email not a string":  with("client_email", []string{keyEmail}),
		"no id":               with("private_key_id", nil),
		"empty id":            with("private_key_id", ""),
		"id not a string":     with("private_key_id", 7),
		"no key":              with("private_key", nil),
		"empty key":           with("private_key", ""),
		"key not a string":    with("private_key", map[string]string{"pem": usable}),
		"key not PEM":         with("private_key", "made-up words"),
		"key cut short":       with("private_key", usable[:len(usable)/2]),
		"text before block":   with("private_key", "x\n"+usable),
		"broken block before": with("private_key", "-----BEGIN PRIVATE KEY-----\n!!\n"+usable),
		"other block before":  with("private_key", older+usable),
		"PKCS #1":             with("private_key", older),
		"wrong type":          with("private_key", pemOf(t, "RSA PRIVATE KEY", private())),
		"EC key":              with("private_key", pemOf(t, "PRIVATE KEY", curve)),
		"small key":           with("private_key", pemOf(t, "PRIVATE KEY", small)),
	}
	// Other members' names are not these.
	refused["other case"] = strings.Replace(whole, "client_email", "Client_Email", 1)
	for name, text := range refused {
		key, err := google.ParseKey(text)
		if err == nil || key != (google.Key{}) {
			t.Errorf("%s: accepted, or a key returned: %v", name, err)
			continue
		}
		for _, told := range []string{keyEmail, keyID, "made-up words", "BEGIN", usable[40:60]} {
			if strings.Contains(err.Error(), told) {
				t.Errorf("%s: %q holds %q", name, err, told)
			}
		}
	}
}

func TestTokenRequest(t *testing.T) {
	// R-5CP0-UDPN
	r := newRig(t, answer(200, `{}`))
	r.clock.add(900 * time.Millisecond)
	key, err := google.ParseKey(keyText(t, wholeFile(t)))
	if err != nil {
		t.Fatal(err)
	}
	cfg := r.config(&http.Client{Transport: r.google})
	cfg.Key = key
	if err := methods()[4].run(google.New(cfg)); err != nil {
		t.Fatal(err)
	}
	asked := r.google.asked()
	if len(asked) != 1 {
		t.Fatalf("%d token requests, want 1", len(asked))
	}
	request := asked[0]
	if request.method != http.MethodPost || request.url != google.AccessURL || request.header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("asked %s %s %v", request.method, request.url, request.header)
	}
	form, err := url.ParseQuery(string(request.body))
	if err != nil {
		t.Fatal(err)
	}
	if len(form) != 2 || len(form["assertion"]) != 1 || !reflect.DeepEqual(form["grant_type"], []string{"urn:ietf:params:oauth:grant-type:jwt-bearer"}) {
		t.Fatalf("form %v", form)
	}
	parts := strings.Split(form.Get("assertion"), ".")
	if len(parts) != 3 {
		t.Fatalf("%d parts", len(parts))
	}
	var decoded [3][]byte
	for i, part := range parts {
		if decoded[i], err = base64.RawURLEncoding.DecodeString(part); err != nil {
			t.Fatal(err)
		}
	}
	requireObject(t, decoded[0], map[string]any{"alg": "RS256", "typ": "JWT", "kid": keyID})
	issued := float64(fixedNow().Unix() - 60)
	requireObject(t, decoded[1], map[string]any{
		"iss": keyEmail, "sub": account, "aud": google.AccessURL, "scope": google.CalendarScope + " " + google.MailScope,
		"iat": issued, "exp": issued + 3600,
	})
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&private().PublicKey, crypto.SHA256, digest[:], decoded[2]); err != nil {
		t.Error(err)
	}
	if sent := onlyRequest(t, r.google); strings.Contains(sent.url+string(sent.body), parts[2]) || strings.Contains(sent.header.Get("Authorization"), parts[2]) {
		t.Error("the assertion went to Gmail too")
	}
}

func TestAssertionFollowsNoRedirect(t *testing.T) {
	// R-5CP0-UDPN
	for _, status := range []int{301, 302, 303, 307, 308} {
		r := newRig(t)
		client := &http.Client{Transport: r.google, CheckRedirect: func(*http.Request, []*http.Request) error { return nil }}
		redirect := func() reply {
			return reply{status: status, body: strings.NewReader(""), header: http.Header{"Location": {"https://elsewhere.example.com/token"}}}
		}
		r.google.grants = []reply{redirect()}
		requireKind(t, methods()[0].run(google.New(r.config(client))), google.ErrUnavailable)
		if asked, others := r.google.asked(), r.google.seen(); len(asked) != 1 || len(others) != 0 {
			t.Errorf("status %d: %d token requests and %d others", status, len(asked), len(others))
		}

		// The client handed in still follows one.
		r.google.replies = []reply{redirect(), answer(200, "")}
		response, err := client.Get("https://start.example.com/")
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if n := len(r.google.seen()); n != 2 {
			t.Errorf("status %d: the client handed in made %d requests, want 2", status, n)
		}
	}
}

// sent gives n answers that a message was sent.
func sent(n int) []reply {
	var replies []reply
	for range n {
		replies = append(replies, answer(200, `{}`))
	}
	return replies
}

func TestTokenIsShared(t *testing.T) {
	// R-5DWX-85GC
	send := methods()[4]
	for _, c := range []struct {
		seconds string
		good    time.Duration
	}{
		{"3600", 55 * time.Minute},
		{"3599", 55*time.Minute - time.Second},
		{"7200", 55 * time.Minute},
		{"1e400", 55 * time.Minute},
		{"6e2", 5 * time.Minute},
		{"301", time.Second},
	} {
		r := newRig(t, sent(3)...)
		r.google.grants = []reply{grant("token-one", c.seconds), grant("token-two", "3600")}
		for i, step := range []time.Duration{0, c.good - time.Nanosecond, time.Nanosecond} {
			r.clock.add(step)
			if err := send.run(r.client); err != nil {
				t.Fatal(err)
			}
			if want := 1 + i/2; len(r.google.asked()) != want {
				t.Errorf("expires_in %s: %d token requests after call %d, want %d", c.seconds, len(r.google.asked()), i+1, want)
			}
		}
		for i, want := range []string{"token-one", "token-one", "token-two"} {
			if got := r.google.seen()[i].secret(); got != want {
				t.Errorf("expires_in %s: call %d used %q, want %q", c.seconds, i+1, got, want)
			}
		}
	}

	t.Run("by every method", func(t *testing.T) {
		r := newRig(t)
		for _, m := range methods() {
			r.google.replies = append(r.google.replies, m.ok())
			if err := m.run(r.client); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(r.google.asked()); n != 1 {
			t.Errorf("%d token requests, want 1", n)
		}
	})
	t.Run("never good", func(t *testing.T) {
		r := newRig(t, sent(2)...)
		r.google.grants = []reply{grant("token-one", "300"), grant("token-two", "1")}
		for i, want := range []string{"token-one", "token-two"} {
			if err := send.run(r.client); err != nil {
				t.Fatal(err)
			}
			if got := r.google.seen()[i].secret(); got != want {
				t.Errorf("used %q, want %q", got, want)
			}
		}
	})
	t.Run("counted from the asking", func(t *testing.T) {
		r := newRig(t, sent(2)...)
		slow := reply{status: 200, quote: func(seen) string {
			r.clock.add(10 * time.Minute)
			return `{"access_token":"token-one","expires_in":3600}`
		}}
		r.google.grants = []reply{slow}
		for _, step := range []time.Duration{0, 45 * time.Minute} {
			r.clock.add(step)
			if err := send.run(r.client); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(r.google.asked()); n != 2 {
			t.Errorf("%d token requests, want 2", n)
		}
	})
}

func TestTokenAnswers(t *testing.T) {
	// R-5DWX-85GC
	const body = `{"access_token":"token-one","expires_in":3600}`
	padded := func(n int) reply { return answer(200, body+strings.Repeat(" ", n-len(body))) }
	r := newRig(t, sent(1)...)
	r.google.grants = []reply{padded(google.MaxAnswer)}
	if err := methods()[4].run(r.client); err != nil {
		t.Errorf("an answer of the most bytes: %v", err)
	}
	answers := []reply{
		padded(google.MaxAnswer + 1),
		answer(200, `{"expires_in":3600}`), answer(200, `{"access_token":"","expires_in":3600}`), answer(200, `{"access_token":7,"expires_in":3600}`),
		answer(200, `{"access_token":"token-one"}`),
	}
	for _, seconds := range []string{"0", "-1", "1.5", `"3600"`, "null", "true"} {
		answers = append(answers, grant("token-one", seconds))
	}
	for _, body := range unreadable() {
		answers = append(answers, reply{status: 200, body: body})
	}
	for _, given := range answers {
		r := newRig(t)
		r.google.grants = []reply{given}
		requireKind(t, methods()[4].run(r.client), google.ErrUnavailable)
		if n := len(r.google.seen()); n != 0 {
			t.Errorf("%d requests to Gmail without a token", n)
		}
	}
}

func TestDeniedTokenIsThrownAway(t *testing.T) {
	// R-5DWX-85GC
	for _, m := range methods() {
		for _, c := range []struct {
			refusal reply
			tokens  int
		}{
			{answer(401, `{}`), 2},
			{answer(403, `{}`), 2},
			{answer(403, `{"error":{"status":"quotaExceeded"}}`), 1},
			{answer(400, `{}`), 1},
			{answer(503, `{}`), 1},
		} {
			status := c.refusal.status
			r := newRig(t, c.refusal, m.ok())
			r.google.grants = []reply{grant("token-one", "3600"), grant("token-two", "3600")}
			if m.run(r.client) == nil {
				t.Fatalf("%s %d: no error", m.operation, status)
			}
			if err := m.run(r.client); err != nil {
				t.Fatal(err)
			}
			want := []string{"token-one", "token-one", "token-two"}[c.tokens]
			if got := r.google.seen()[1].secret(); len(r.google.asked()) != c.tokens || got != want {
				t.Errorf("%s %d: %d token requests, then used %q", m.operation, status, len(r.google.asked()), got)
			}
		}
	}
}

func start(m method, c *google.Client) <-chan error {
	result := make(chan error, 1)
	go func() { result <- m.run(c) }()
	return result
}

func TestTokenDeniedOnTheWayToALinkIsThrownAway(t *testing.T) {
	// R-5DWX-85GC
	for name, p := range positions() {
		for _, status := range []int{401, 403} {
			r := newRig(t, append(p.before(), answer(status, `{}`), answer(200, `{}`))...)
			r.google.grants = []reply{grant("token-one", "3600"), grant("token-two", "3600")}
			requireKind(t, methods()[2].run(r.client), errDenied)
			if got := steps(t, r, call); got != p.steps {
				t.Fatalf("%s %d: asked %s, want %s", name, status, got, p.steps)
			}
			if err := methods()[4].run(r.client); err != nil {
				t.Fatal(err)
			}
			requests := r.google.seen()
			if n, used := len(r.google.asked()), requests[len(requests)-1].secret(); n != 2 || used != "token-two" {
				t.Errorf("%s %d: %d token requests, then used %q", name, status, n, used)
			}
		}
	}
}

func TestLateDenialKeepsNewerToken(t *testing.T) {
	// R-5DWX-85GC
	send, late := methods()[4], newGate()
	r := newRig(t, append([]reply{{status: 401, body: strings.NewReader(`{}`), gate: late}}, sent(2)...)...)
	r.google.grants = []reply{grant("token-one", "3600"), grant("token-two", "3600")}
	first := start(send, r.client)
	late.wait(t)
	r.clock.add(time.Hour)
	if err := send.run(r.client); err != nil {
		t.Fatal(err)
	}
	close(late.open)
	requireKind(t, <-first, errDenied)
	if err := send.run(r.client); err != nil {
		t.Fatal(err)
	}
	if n, used := len(r.google.asked()), r.google.seen()[2].secret(); n != 2 || used != "token-two" {
		t.Errorf("%d token requests, then used %q", n, used)
	}
}

func TestDeniedTokenIsNotKeptByALateGrant(t *testing.T) {
	// R-5DWX-85GC
	send, refusal, granting := methods()[4], newGate(), newGate()
	r := newRig(t, append([]reply{{status: 401, body: strings.NewReader(`{}`), gate: refusal}}, sent(2)...)...)
	again := grant("token-one", "3600")
	again.gate = granting
	r.google.grants = []reply{grant("token-one", "3600"), again, grant("token-two", "3600")}
	first := start(send, r.client)
	refusal.wait(t)
	r.clock.add(time.Hour)
	second := start(send, r.client)
	granting.wait(t)
	close(refusal.open)
	requireKind(t, <-first, errDenied)
	close(granting.open)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if err := send.run(r.client); err != nil {
		t.Fatal(err)
	}
	if n, used := len(r.google.asked()), r.google.seen()[2].secret(); n != 3 || used != "token-two" {
		t.Errorf("%d token requests, then used %q", n, used)
	}
}

func TestManyAtOnce(t *testing.T) {
	// R-5DWX-85GC R-5F4T-LX71
	const each = 20
	send := methods()[4]
	r := newRig(t)
	for range each {
		r.google.replies = append(r.google.replies, answer(200, `{}`), answer(401, `{}`))
	}
	var group sync.WaitGroup
	for range 2 * each {
		group.Go(func() {
			err := send.run(r.client)
			var denied *google.DeniedError
			if err != nil && !errors.As(err, &denied) {
				t.Error(err)
			}
			r.clock.add(time.Minute)
		})
	}
	group.Wait()
	for _, request := range r.google.seen() {
		if request.secret() != accessToken {
			t.Errorf("used %q", request.secret())
		}
	}
}

func TestTokenIsSentWithEveryRequest(t *testing.T) {
	// R-5F4T-LX71
	for _, m := range methods() {
		r := newRig(t, m.ok())
		if err := m.run(r.client); err != nil {
			t.Fatal(err)
		}
		if got := onlyRequest(t, r.google).header.Values("Authorization"); !reflect.DeepEqual(got, []string{"Bearer " + accessToken}) {
			t.Errorf("%s: Authorization %q", m.operation, got)
		}
		for _, c := range []struct {
			reply reply
			want  error
		}{
			{answer(400, `{"error":"invalid_grant"}`), errDenied},
			{answer(503, `{}`), google.ErrUnavailable},
			{answer(200, `{}`), google.ErrUnavailable},
			{reply{err: errors.New("lost")}, google.ErrUnavailable},
		} {
			r := newRig(t, m.ok())
			r.google.grants = []reply{c.reply}
			err := m.run(r.client)
			requireKind(t, err, c.want)
			var denied *google.DeniedError
			if errors.As(err, &denied) && denied.Operation != "token" {
				t.Errorf("%s: %+v", m.operation, *denied)
			}
			if n := len(r.google.seen()); n != 0 {
				t.Errorf("%s: %d requests without a token", m.operation, n)
			}
		}
	}
	r := newRig(t, answer(200, `{"nextPageToken":"two"}`), answer(200, `{}`))
	if err := methods()[0].run(r.client); err != nil {
		t.Fatal(err)
	}
	for _, page := range r.google.seen() {
		if page.secret() != accessToken {
			t.Errorf("a page was asked for with %q", page.secret())
		}
	}

	r = newRig(t, found(`{}`, shows("pending", ""), `{`+hangout+`}`)...)
	if err := methods()[2].run(r.client); err != nil {
		t.Fatal(err)
	}
	if got := steps(t, r, call); got != "POST GET PATCH1 GET" {
		t.Fatalf("asked %s", got)
	}
	for _, request := range r.google.seen() {
		if got := request.header.Values("Authorization"); !reflect.DeepEqual(got, []string{"Bearer " + accessToken}) {
			t.Errorf("%s: Authorization %q", request.method, got)
		}
	}
}
