package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

const (
	recipient    = "mgreenly+one@gmail.com"
	googleAccess = "https://google.example.com/access"
	googleSend   = "https://google.example.com/send"
)

// googleKey is one key for every test, since making one is slow.
var googleKey = sync.OnceValue(func() string {
	k, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		panic(e)
	}
	der, e := x509.MarshalPKCS8PrivateKey(k)
	if e != nil {
		panic(e)
	}
	text, e := json.Marshal(map[string]string{"client_email": "sender@project.example.com", "private_key_id": "one", "private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))})
	if e != nil {
		panic(e)
	}
	return string(text)
})

// google answers the token and the send, a zero status being 200, and records both.
type google struct {
	mu          sync.Mutex
	token, send int
	asked       []string
	mails       [][]byte
	during      func() // runs while a send is under way
}

func (g *google) sender() *email.Sender {
	return email.New(email.Config{HTTP: &http.Client{Transport: g}, Key: googleKey(), Account: "owner@example.com", Page: homepage + "unsubscribe/", TokenURL: googleAccess, SendURL: googleSend, Timeout: time.Minute, Now: fixtureTime})
}

func (g *google) RoundTrip(r *http.Request) (*http.Response, error) {
	status, during, e := g.record(r)
	if e != nil {
		return nil, e
	}
	if during != nil {
		during()
	}
	if e = r.Context().Err(); e != nil {
		return nil, e
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"access_token":"fixture"}`)), Request: r}, nil
}

func (g *google) record(r *http.Request) (int, func(), error) {
	body, e := io.ReadAll(r.Body)
	if e != nil {
		return 0, nil, e
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, r.URL.String())
	status, during := g.token, (func())(nil)
	if r.URL.String() == googleSend {
		status, during = g.send, g.during
		var sent struct{ Raw string }
		if e = json.Unmarshal(body, &sent); e != nil {
			return 0, nil, e
		}
		message, e := base64.URLEncoding.DecodeString(sent.Raw)
		if e != nil {
			return 0, nil, e
		}
		g.mails = append(g.mails, message)
	}
	if status == 0 {
		status = http.StatusOK
	}
	return status, during, nil
}

func (g *google) answer(token, send int, during func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.token, g.send, g.during = token, send, during
}

// take returns what was asked and sent since the last take.
func (g *google) take() ([]string, [][]byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	asked, mails := append([]string{}, g.asked...), g.mails
	g.asked, g.mails = nil, nil
	return asked, mails
}

// emailMember records a campaign's one member with a piece per channel, mail then email.
func (f *fixture) emailMember() store.MemberRow {
	f.t.Helper()
	k, e := f.cfg.Store.CreateCampaign(context.Background(), store.Campaign{Name: "fixture", Channels: []string{"mail", "email"}, Destination: homepage, CreatedUserID: "u_maker"})
	if e != nil {
		f.t.Fatal(e)
	}
	r, _, e := f.cfg.Store.AddMember(context.Background(), store.MemberInput{Campaign: k.ID, Candidate: id(1), Channels: k.Channels, UserID: "u_adder"})
	if e != nil {
		f.t.Fatal(e)
	}
	return r
}

func (f *fixture) emailPiece() store.Piece {
	f.t.Helper()
	return f.emailMember().Pieces[1].Piece
}

func (f *fixture) unsubscribe(address string) {
	f.t.Helper()
	if e := f.cfg.Store.Unsubscribe(context.Background(), address); e != nil {
		f.t.Fatal(e)
	}
}

func (f *fixture) act(do func(context.Context, store.PieceAction) (store.Piece, bool, error), piece string) {
	f.t.Helper()
	if _, _, e := do(context.Background(), store.PieceAction{Piece: piece, UserID: "u_hand"}); e != nil {
		f.t.Fatal(e)
	}
}

func (f *fixture) rejectMember(m store.Member) {
	f.t.Helper()
	if _, _, e := f.cfg.Store.RejectMember(context.Background(), store.Rejection{Campaign: m.Campaign, Candidate: m.Candidate, Why: "why", UserID: "u_hand"}); e != nil {
		f.t.Fatal(e)
	}
}

// deliveries are the deliveries told to the bus and the trail.
func (f *fixture) deliveries() ([]events.Event, int) {
	f.t.Helper()
	f.flush()
	return f.bus.Events(), len(changeTrail(f.log.Events()))
}

func (f *fixture) toldNothing(t *testing.T) {
	t.Helper()
	bus, traced := f.deliveries()
	if len(bus) != 0 || traced != 0 {
		t.Fatalf("told the bus %d and the trail %d", len(bus), traced)
	}
}

// R-K5MG-6CHE
func TestEmailShapes(t *testing.T) {
	limit, page := 7, "a"
	equal(t, encoded(t, SendEmailArgs{"a", "b", "c", "d"}), `{"piece":"a","to":"b","subject":"c","body":"d"}`)
	equal(t, encoded(t, UnsubscribedArgs{&page, &limit}), `{"page":"a","limit":7}`)
	outputValue(t, UnsubscribedAddress{}, []string{"address", "added"})
	equal(t, encoded(t, UnsubscribedAddress{"1", "2"}), `{"address":"1","added":"2"}`)
	for _, rows := range [][]UnsubscribedAddress{nil, {}} {
		equal(t, string(outputValue(t, UnsubscribedList{rows, nil}, []string{"unsubscribed"})["unsubscribed"]), "[]")
	}
}

// R-KAI1-PFG6 R-JESN-RE64
func TestSendEmailMarksThePiece(t *testing.T) {
	f := setup(t)
	f.start()
	piece := f.emailPiece()
	*f.at = fixtureTime().Add(time.Minute)
	got := decode[PieceChange](t, f.ok("send_email", SendEmailArgs{piece.ID, " \t" + recipient + "\n", "chosen subject", "first chosen\n\nsecond chosen"}))
	held := pieceRow(t, f, piece.ID).Piece
	equal(t, got, PieceChange{expectedRecord(held), true})
	equal(t, []string{got.Piece.State, got.Piece.How, got.Piece.DeliveredBy, got.Piece.DeliveredEmail, got.Piece.Delivered}, []string{store.StateDelivered, store.HowSystem, testCaller.UserID, testCaller.Email, "2026-02-03T03:06:06Z"})

	asked, mails := f.google.take()
	equal(t, asked, []string{googleAccess, googleSend})
	message, e := mail.ReadMessage(bytes.NewReader(mails[0]))
	if e != nil {
		t.Fatal(e)
	}
	to, e := message.Header.AddressList("To")
	if e != nil || len(to) != 1 || to[0].Address != recipient || message.Header.Get("Subject") != "chosen subject" {
		t.Fatalf("sent to %v about %q, %v", to, message.Header.Get("Subject"), e)
	}
	_, params, e := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if e != nil {
		t.Fatal(e)
	}
	part, e := multipart.NewReader(message.Body, params["boundary"]).NextPart()
	if e != nil {
		t.Fatal(e)
	}
	text, e := io.ReadAll(part)
	if _, after, found := strings.Cut(string(text), "first chosen"); e != nil || !found || !strings.Contains(after, "second chosen") {
		t.Fatalf("sent %q, %v", text, e)
	}

	expected := setup(t)
	ctx := events.NewContext(identity.NewContext(context.Background(), testCaller), events.Cause{ID: "evt_8c3f1a6e2d9b4075", Depth: 1})
	trail.PieceDelivered(ctx, expected.cfg.Telemetry, expected.cfg.Events, held.Campaign, held.Candidate, held.ID, "email", "system")
	f.flush()
	expected.flush()
	equal(t, f.bus.Events(), expected.bus.Events())
	equal(t, changeTrail(f.log.Events()), changeTrail(expected.log.Events()))
}

// R-KAI1-PFG6 R-JDKR-DMFF
func TestSendEmailWhenThePieceMovedMeanwhile(t *testing.T) {
	f := setup(t)
	f.start()
	piece := f.emailPiece()
	f.google.answer(0, 0, func() { f.act(f.cfg.Store.DeliverPiece, piece.ID) })
	got := decode[PieceChange](t, f.ok("send_email", SendEmailArgs{piece.ID, recipient, "subject", "body"}))
	equal(t, got, PieceChange{expectedRecord(pieceRow(t, f, piece.ID).Piece), false})
	equal(t, got.Piece.How, store.HowHand)

	piece = f.emailPiece()
	f.google.answer(0, 0, func() { f.act(f.cfg.Store.DropPiece, piece.ID) })
	f.refuse("send_email", SendEmailArgs{piece.ID, recipient, "subject", "body"}, RefusalUnavailable, RefuseMaybeSent)

	piece = f.emailPiece()
	f.google.answer(0, 0, func() { f.d.SetFailing(true) })
	f.refuse("send_email", SendEmailArgs{piece.ID, recipient, "subject", "body"}, RefusalUnavailable, RefuseMaybeSent)
	f.d.SetFailing(false)
	equal(t, pieceRow(t, f, piece.ID).Piece, piece)
	f.toldNothing(t)
}

// R-K9A5-BNPH
func TestSendEmailRefusals(t *testing.T) {
	f := setup(t)
	f.start()
	planned := f.emailPiece()
	pair := f.emailMember()
	mailed, dropped := pair.Pieces[0].Piece, pair.Pieces[1].Piece
	f.act(f.cfg.Store.DeliverPiece, mailed.ID)
	f.act(f.cfg.Store.DropPiece, dropped.ID)
	pair = f.emailMember()
	unmailed, delivered := pair.Pieces[0].Piece, pair.Pieces[1].Piece
	f.act(f.cfg.Store.DropPiece, unmailed.ID)
	f.act(f.cfg.Store.DeliverPiece, delivered.ID)
	f.rejectMember(pair.Member)
	pair = f.emailMember()
	rejected := pair.Pieces[1].Piece
	f.rejectMember(pair.Member)
	gone := f.emailPiece()
	if _, _, e := f.cfg.Store.DeleteCampaign(context.Background(), gone.Campaign); e != nil {
		t.Fatal(e)
	}
	f.unsubscribe("dana@example.com")
	before := f.records()
	for _, c := range []struct {
		piece, to, subject, body string
		word, text               string
	}{
		{"bad", "", "subject", "body", RefusalInvalid, RefuseInvalid},
		{"bad", "a@b", "subject", "body", RefusalInvalid, RefuseInvalid},
		{delivered.ID, recipient + ", dana@example.com", "subject", "body", RefusalInvalid, RefuseInvalid},
		{planned.ID, "dana@example.com", "subject", "body", RefusalInvalid, RefuseUnsubscribed},
		{planned.ID, " DANA@Example.com ", " ", " ", RefusalInvalid, RefuseUnsubscribed},
		{planned.ID, "dana@example.com", "a\nb", "body", RefusalInvalid, RefuseUnsubscribed},
		{"bad", "DANA@EXAMPLE.COM", "subject", "body", RefusalInvalid, RefuseUnsubscribed},
		{mailed.ID, "DANA@EXAMPLE.COM", "subject", "body", RefusalInvalid, RefuseUnsubscribed},
		{delivered.ID, "DANA@EXAMPLE.COM", "subject", "body", RefusalInvalid, RefuseUnsubscribed},
		{"bad", recipient, " ", "body", RefusalInvalid, RefuseInvalid},
		{"bad", recipient, "subject", "\n", RefusalInvalid, RefuseInvalid},
		{"bad", recipient, "a\r\nb", "body", RefusalInvalid, RefuseInvalid},
		{"bad", recipient, "a\tb", "body", RefusalInvalid, RefuseInvalid},
		{delivered.ID, recipient, "a\u0085b", "body", RefusalInvalid, RefuseInvalid},
		{"bad", recipient, "subject", "body", RefusalNotFound, RefuseNotFound},
		{"piece_ffffffffffffffff", recipient, "subject", "body", RefusalNotFound, RefuseNotFound},
		{gone.ID, recipient, "subject", "body", RefusalNotFound, RefuseNotFound},
		{mailed.ID, recipient, "subject", "body", RefusalInvalid, RefuseNotEmail},
		{unmailed.ID, recipient, "subject", "body", RefusalInvalid, RefuseNotEmail},
		{delivered.ID, recipient, "subject", "body", RefusalInvalid, RefuseDelivered},
		{dropped.ID, recipient, "subject", "body", RefusalInvalid, RefuseState},
		{rejected.ID, recipient, "subject", "body", RefusalInvalid, RefuseState},
	} {
		f.refuse("send_email", SendEmailArgs{c.piece, c.to, c.subject, c.body}, c.word, c.text)
	}
	f.unchanged(t, before, "send_email")
	asked, _ := f.google.take()
	equal(t, len(asked), 0)
}

// R-SZJB-VZ3F
func TestSendEmailThatGoogleDoesNotTake(t *testing.T) {
	f := setup(t)
	f.start()
	piece := f.emailPiece()
	args := SendEmailArgs{piece.ID, recipient, "subject", "body"}
	before := f.records()
	for _, c := range []struct {
		token, send int
		word, text  string
	}{
		{http.StatusUnauthorized, 0, RefusalUnavailable, RefuseDenied},
		{0, http.StatusForbidden, RefusalUnavailable, RefuseDenied},
		{0, http.StatusServiceUnavailable, RefusalUnavailable, RefuseGoogle},
		{0, http.StatusGatewayTimeout, RefusalUnavailable, RefuseMaybeSent},
		{0, http.StatusBadRequest, RefusalInvalid, RefuseEmail},
	} {
		f.google.answer(c.token, c.send, nil)
		f.refuse("send_email", args, c.word, c.text)
		f.unchanged(t, before, c.text)
	}
	f.toldNothing(t)
	f.google.answer(0, 0, nil)
	equal(t, decode[PieceChange](t, f.ok("send_email", args)).Changed, true)
}

// outcome is how a call made beside others was answered.
type outcome struct {
	result mcp.Result
	err    error
}

// begin makes a call without waiting for its answer.
func (f *fixture) begin(ctx context.Context, args SendEmailArgs) <-chan outcome {
	f.t.Helper()
	raw, e := json.Marshal(args)
	if e != nil {
		f.t.Fatal(e)
	}
	done := make(chan outcome, 1)
	go func() {
		r, e := f.client.CallTool(ctx, testCaller, "send_email", raw)
		done <- outcome{r, e}
	}()
	return done
}

// R-KAI1-PFG6
func TestSendEmailAtOnceSendsOne(t *testing.T) {
	const calls = 8
	f := setup(t)
	var arrived atomic.Int32
	all := make(chan struct{})
	f.around = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if arrived.Add(1) == calls {
				close(all)
			}
			next.ServeHTTP(w, r)
		})
	}
	f.start()
	piece := f.emailPiece()
	// The first email is under way until every call has come.
	f.google.answer(0, 0, func() { <-all })
	begun := []<-chan outcome{}
	for range calls {
		begun = append(begun, f.begin(t.Context(), SendEmailArgs{piece.ID, recipient, "subject", "body"}))
	}
	answered := 0
	for _, done := range begun {
		o := <-done
		if o.err != nil {
			t.Fatal(o.err)
		}
		if !o.result.IsError() {
			answered++
			continue
		}
		b, e := o.result.MarshalJSON()
		if e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(string(b), RefuseDelivered) {
			t.Fatalf("refused %s", b)
		}
	}
	_, mails := f.google.take()
	equal(t, []int{answered, len(mails)}, []int{1, 1})
	bus, traced := f.deliveries()
	equal(t, []int{len(bus), traced}, []int{1, 1})
}

// waitingContext tells when a call first waits on it.
type waitingContext struct {
	context.Context
	waits func()
}

func (c waitingContext) Done() <-chan struct{} {
	c.waits()
	return c.Context.Done()
}

// beginHandler calls the handler itself, since only its own wait shows that a
// call has come: waits closes when it does, and done holds its error.
func beginHandler(t *testing.T, h handlers, id string) (waits <-chan struct{}, done <-chan error) {
	t.Helper()
	waiting, ended := make(chan struct{}), make(chan error, 1)
	ctx := waitingContext{t.Context(), sync.OnceFunc(func() { close(waiting) })}
	go func() {
		_, e := h.sendEmail(ctx, testCaller, SendEmailArgs{id, recipient, "subject", "body"})
		ended <- e
	}()
	return waiting, ended
}

// R-KAI1-PFG6 R-SZJB-VZ3F
func TestSendEmailAtOnceWhenThePieceIsNotMarked(t *testing.T) {
	t.Run("the piece cannot be marked", func(t *testing.T) { atOnceUnmarked(t, 0, true) })
	t.Run("the answer is lost", func(t *testing.T) { atOnceUnmarked(t, http.StatusGatewayTimeout, false) })
}

// atOnceUnmarked makes calls at once while the first's send is answered with status.
func atOnceUnmarked(t *testing.T, status int, unmarkable bool) {
	t.Helper()
	f := setup(t)
	piece, other := f.emailPiece(), f.emailPiece()
	alter := func(statement string) {
		t.Helper()
		if e := f.d.Write(t.Context(), func(tx *sql.Tx) error { _, e := tx.Exec(statement); return e }); e != nil {
			t.Fatal(e)
		}
	}
	if unmarkable {
		alter("CREATE TRIGGER unmarkable BEFORE UPDATE ON pieces WHEN OLD.id='" + piece.ID + "' BEGIN SELECT RAISE(ABORT,'fixture'); END")
	}
	h := newHandlers(f.cfg)
	sending, release := make(chan struct{}), make(chan struct{})
	f.google.answer(0, status, func() { close(sending); <-release })
	_, first := beginHandler(t, h, piece.ID)
	<-sending
	f.google.answer(0, 0, nil)
	waits, second := beginHandler(t, h, piece.ID)
	<-waits
	waits, third := beginHandler(t, h, other.ID)
	<-waits
	close(release)
	want := RefusalUnavailable + ": " + RefuseMaybeSent
	for _, done := range []<-chan error{first, second} {
		if e := <-done; e == nil || e.Error() != want {
			t.Fatalf("answered %v, want %s", e, want)
		}
	}
	if e := <-third; e != nil {
		t.Fatal(e)
	}
	_, mails := f.google.take()
	// One for the piece and one for the other.
	equal(t, len(mails), 2)

	// One that comes afterwards may send.
	alter("DROP TRIGGER IF EXISTS unmarkable")
	_, later := beginHandler(t, h, piece.ID)
	if e := <-later; e != nil {
		t.Fatal(e)
	}
	_, mails = f.google.take()
	equal(t, len(mails), 1)
}

// R-KAI1-PFG6
func TestSendEmailAtOnceAfterOneNotSent(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusBadRequest, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := setup(t)
			piece := f.emailPiece()
			h := newHandlers(f.cfg)
			sending, release := make(chan struct{}), make(chan struct{})
			f.google.answer(0, status, func() { close(sending); <-release })
			_, first := beginHandler(t, h, piece.ID)
			<-sending
			f.google.answer(0, 0, nil)
			waits, second := beginHandler(t, h, piece.ID)
			<-waits
			close(release)
			if e := <-first; e == nil {
				t.Fatal("the first was answered as sent")
			}
			if e := <-second; e != nil {
				t.Fatal(e)
			}
			_, mails := f.google.take()
			equal(t, len(mails), 2)
		})
	}
}

// R-KAI1-PFG6
func TestSendEmailAtOnceAfterTwoLostAnswers(t *testing.T) {
	f := setup(t)
	piece, other := f.emailPiece(), f.emailPiece()
	h := newHandlers(f.cfg)
	sending, release := make(chan struct{}), make(chan struct{})
	f.google.answer(0, http.StatusGatewayTimeout, func() { close(sending); <-release })
	_, first := beginHandler(t, h, other.ID)
	<-sending
	f.google.answer(0, http.StatusGatewayTimeout, nil)
	// Whichever of the two goes first loses its answer too, and the one left waited through both.
	waits, second := beginHandler(t, h, piece.ID)
	<-waits
	waits, third := beginHandler(t, h, piece.ID)
	<-waits
	close(release)
	want := RefusalUnavailable + ": " + RefuseMaybeSent
	for _, done := range []<-chan error{first, second, third} {
		if e := <-done; e == nil || e.Error() != want {
			t.Fatalf("answered %v, want %s", e, want)
		}
	}
	asked, _ := f.google.take()
	equal(t, asked, []string{googleAccess, googleSend, googleAccess, googleSend})
}

// served is a call the server has taken: gone closes when its caller leaves, done when it ends.
type served struct{ gone, done <-chan struct{} }

// startServed starts the server and returns the calls it takes.
func (f *fixture) startServed() <-chan served {
	f.t.Helper()
	calls := make(chan served, 2)
	f.around = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			done := make(chan struct{})
			defer close(done)
			calls <- served{r.Context().Done(), done}
			next.ServeHTTP(w, r)
		})
	}
	f.start()
	return calls
}

// R-KAI1-PFG6
func TestSendEmailOutlivesItsCaller(t *testing.T) {
	f := setup(t)
	calls := f.startServed()
	piece := f.emailPiece()
	sending, release := make(chan struct{}), make(chan struct{})
	f.google.answer(0, 0, func() { close(sending); <-release })
	ctx, leave := context.WithCancel(t.Context())
	first := f.begin(ctx, SendEmailArgs{piece.ID, recipient, "subject", "body"})
	<-sending
	taken := <-calls
	leave()
	<-first
	<-taken.gone
	close(release)
	<-taken.done
	equal(t, pieceRow(t, f, piece.ID).Piece.State, store.StateDelivered)
	_, mails := f.google.take()
	equal(t, len(mails), 1)
	bus, traced := f.deliveries()
	equal(t, []int{len(bus), traced}, []int{1, 1})
}

func TestSendEmailWaitingEndsWithItsCaller(t *testing.T) {
	f := setup(t)
	calls := f.startServed()
	piece, other := f.emailPiece(), f.emailPiece()
	sending, release := make(chan struct{}), make(chan struct{})
	f.google.answer(0, 0, func() { close(sending); <-release })
	first := f.begin(t.Context(), SendEmailArgs{piece.ID, recipient, "subject", "body"})
	<-sending
	<-calls
	ctx, leave := context.WithCancel(t.Context())
	second := f.begin(ctx, SendEmailArgs{other.ID, recipient, "subject", "body"})
	waited := <-calls
	leave()
	<-second
	<-waited.done
	close(release)
	<-first
	equal(t, pieceRow(t, f, other.ID).Piece, other)
	// The first call's alone.
	_, mails := f.google.take()
	equal(t, len(mails), 1)
}

// R-T0R8-9QU4
func TestUnsubscribedWindows(t *testing.T) {
	f := setup(t)
	f.start()
	equal(t, decode[UnsubscribedList](t, f.ok("unsubscribed", UnsubscribedArgs{})), UnsubscribedList{[]UnsubscribedAddress{}, nil})
	want := make([]UnsubscribedAddress, 7)
	for n := range want {
		// Several share a second, so the walk leans on the address.
		*f.at = fixtureTime().Add(time.Duration(n/3) * time.Second)
		address := fmt.Sprintf("a%d@example.com", n)
		f.unsubscribe(address)
		want[len(want)-1-n] = UnsubscribedAddress{address, timeText(*f.at)}
	}
	equal(t, decode[UnsubscribedList](t, f.ok("unsubscribed", UnsubscribedArgs{})), UnsubscribedList{want, nil})
	addresses := []string{}
	for _, row := range want {
		addresses = append(addresses, row.Address)
	}
	token := func(n int) string {
		return (paging.Token{Tool: "unsubscribed"}).Encode(want[n].Added, want[n].Address)
	}
	names, sizes, tokens := walk(t, f, "unsubscribed", map[string]any{}, "unsubscribed", "address", 2)
	equal(t, names, addresses)
	equal(t, sizes, []int{2, 2, 2, 1})
	equal(t, tokens, []string{token(1), token(3), token(5)})
	// A page that ends with the last entry promises no more.
	_, sizes, tokens = walk(t, f, "unsubscribed", map[string]any{}, "unsubscribed", "address", 7)
	equal(t, sizes, []int{7})
	equal(t, len(tokens), 0)
	for _, args := range []map[string]any{{"page": nil, "limit": nil}, {"page": "", "limit": paging.MaxLimit}} {
		equal(t, decode[UnsubscribedList](t, f.ok("unsubscribed", args)), UnsubscribedList{want, nil})
	}
	for n := range 20 {
		f.unsubscribe(fmt.Sprintf("b%d@example.com", n))
	}
	equal(t, len(decode[UnsubscribedList](t, f.ok("unsubscribed", UnsubscribedArgs{})).Unsubscribed), paging.DefaultLimit)

	f.d.SetFailing(true)
	defer f.d.SetFailing(false)
	for _, limit := range []int{0, -1, paging.MaxLimit + 1} {
		_, e := paging.Window(&limit)
		f.refuse("unsubscribed", map[string]any{"limit": limit, "page": "bogus"}, "", e.Error())
	}
	for _, page := range []string{"bogus", (paging.Token{Tool: "campaigns"}).Encode("time", "id"), (paging.Token{Tool: "unsubscribed"}).Encode(int64(1))} {
		f.refuse("unsubscribed", UnsubscribedArgs{Page: &page}, "", paging.BadPage)
	}
}
