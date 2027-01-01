package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// whole is a number spelled as it is in the body.
func whole(text string) json.RawMessage { return json.RawMessage(text) }

// R-C6UH-JSXQ
func TestWait(t *testing.T) {
	f := newFixture(t)
	a, b := on("ld01", "a", "p"), on("ld02", "b", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	odd := []string{"plain", " \t\n\r\n ", "<a href=\"x\">&amp;</a>", "\u2028\u2029", "\x00\x01\x7f", "\ufffd\ufeff", "日本 😀 e\u0301", `\ud83d "quoted" \`, "null"}
	// Every number of messages around the limits of what is read at a time.
	for count := 1; count <= 2*store.BatchSize+1; count++ {
		want := []any{}
		last := int64(0)
		for i := range count {
			f.advance(time.Second)
			from, address := a, "alpha@ld01"
			if i%2 == 1 {
				from, address = b, "beta@ld02"
			}
			last = f.send(from, "beta", odd[i])
			want = append(want, map[string]any{"number": float64(last), "from": address, "sent": f.stamp(), "text": odd[i]})
			f.send(b, "alpha", "for another")
		}
		eq(t, object(t, f.post("wait", b, nil)), m{"messages": want})
		eq(t, object(t, f.post("wait", b, m{"hold": 0})), m{"messages": want})
		eq(t, f.peek(b, m{"confirm": last}), []string{})
	}
	f.neverHeld()
}

// R-C82D-XKOF
func TestTimes(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "a", "p")
	f.register(s, "alpha")
	f.send(s, "alpha", "x")
	// The fixture's clock stands at 13:00:00.75, six hours behind UTC.
	const at = "2030-03-04T19:00:00Z"
	f.expect("alpha@ld01", store.Registered, at)
	message := object(t, f.post("wait", s, nil))["messages"].([]any)[0].(map[string]any)
	eq(t, message["sent"], any(at))
	f.expect("alpha@ld01", store.Listening, at)
	f.advance(300 * time.Millisecond)
	f.peek(s, nil)
	f.expect("alpha@ld01", store.Listening, "2030-03-04T19:00:01Z")
}

// firstWrite does something just before the first write of an answer.
type firstWrite struct {
	*httptest.ResponseRecorder
	do func()
}

func (w *firstWrite) Write(p []byte) (int, error) {
	if w.do != nil {
		w.do()
		w.do = nil
	}
	return w.ResponseRecorder.Write(p)
}

// R-ES63-ZDME, R-EQY7-LLVP
func TestWaitBreaksOff(t *testing.T) {
	a, sender := on("ld01", "a", "p"), on("ld02", "b", "p")
	for name, lose := range map[string]func(f *fixture){
		"database": func(f *fixture) { f.d.SetFailing(true) },
		"ended":    func(f *fixture) { f.end(a) },
		"taken":    func(f *fixture) { f.register(on("ld01", "c", "p"), "alpha") },
		"renamed":  func(f *fixture) { f.register(a, "other") },
		"nothing":  func(*fixture) {},
	} {
		for _, count := range []int{store.BatchSize + 1, 2 * store.BatchSize, 2*store.BatchSize + 1} {
			for _, held := range []bool{false, true} {
				t.Run(fmt.Sprint(name, count, held), func(t *testing.T) {
					var f *fixture
					fill := func() {
						for i := range count {
							f.send(sender, "alpha@ld01", fmt.Sprintf("alpha %d.", i))
						}
					}
					f = newFixture(t, func(c *api.Config) {
						c.After = func(time.Duration) <-chan time.Time {
							fill()
							return nil
						}
					})
					f.register(a, "other")
					f.register(sender, "sender")
					for range store.BatchSize + 1 {
						f.send(sender, "other", "from elsewhere")
					}
					f.register(a, "alpha")
					if !held {
						fill()
					}
					w := &firstWrite{httptest.NewRecorder(), func() { lose(f) }}
					f.h.ServeHTTP(w, request(t.Context(), "ann", http.MethodPost, "/api/wait", encode(t, a.with(nil))))
					if name == "nothing" {
						eq(t, len(texts(t, w.ResponseRecorder)), count)
						return
					}
					eq(t, w.Code, http.StatusOK)
					eq(t, w.Header().Get("Content-Type"), "application/json")
					body := w.Body.String()
					if json.Valid([]byte(body)) {
						t.Errorf("the body %q is whole", body)
					}
					if strings.Contains(body, "elsewhere") {
						t.Errorf("the body %q holds messages of another address", body)
					}
					for i := store.BatchSize; i < count; i++ {
						if strings.Contains(body, fmt.Sprintf("alpha %d.", i)) {
							t.Errorf("the body %q holds message %d", body, i)
						}
					}
				})
			}
		}
	}
}

// R-CAI6-P45T
func TestHeld(t *testing.T) {
	f := newFixture(t)
	a, b := on("ld01", "a", "p"), on("ld01", "b", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	// One of its messages confirmed, one of another address waiting.
	last := f.send(a, "beta", "before")
	f.send(a, "alpha", "for another")
	waits := []*waiting{f.hold(b, m{"confirm": last}), f.hold(b, m{"hold": 5}), f.hold(b, nil)}
	f.send(b, "alpha", "for another")
	number := f.send(a, "beta", "now")
	for _, held := range waits {
		eq(t, object(t, held.answer()), m{"messages": []any{map[string]any{"number": float64(number), "from": "alpha@ld01", "sent": f.stamp(), "text": "now"}}})
	}

	// A message sent just before the wait is held is not missed.
	f.peek(b, m{"confirm": number})
	f.server = api.New(api.Config{Store: f.store, Hold: hold, MaxWaits: 1, After: func(time.Duration) <-chan time.Time {
		f.send(a, "beta", "just before")
		return nil
	}})
	f.h = identity.Require(f.server)
	eq(t, texts(t, f.start(b, nil).answer()), []string{"just before"})
}

// R-CBQ3-2VWI
func TestHoldRunsOut(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "a", "p")
	f.register(s, "alpha")
	for range 2 {
		first, second := f.hold(s, nil), f.hold(s, m{"hold": 7})
		second.fire <- f.clock()
		eq(t, object(t, second.answer()), m{"messages": []any{}})
		first.fire <- f.clock()
		eq(t, object(t, first.answer()), m{"messages": []any{}})
	}
}

// R-CBQ3-2VWI
func TestHoldRunsOutBesideMessage(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "a", "p")
	f.register(s, "alpha")
	// The hold is over from the start, and another wait has confirmed the message
	// that would wake this one.
	f.server = api.New(api.Config{Store: f.store, Hold: hold, MaxWaits: 1, After: func(time.Duration) <-chan time.Time {
		f.peek(s, m{"confirm": f.send(s, "alpha", "x")})
		over := make(chan time.Time, 1)
		over <- f.clock()
		return over
	}})
	f.h = identity.Require(f.server)
	// Which of the two the server sees first is chance, so that one wait proves
	// little and a hundred leave nothing to it.
	for range 100 {
		object(t, f.start(s, nil).answer())
	}
}

// R-CCXZ-GNN7
func TestHoldLength(t *testing.T) {
	s := on("ld01", "a", "p")
	for _, tc := range []struct {
		longest time.Duration
		hold    string
		want    time.Duration
	}{
		{hold, "null", hold},
		{hold, "1", time.Second},
		{hold, "1799", hold - time.Second},
		{hold, "1800", hold},
		{hold, "1801", hold},
		{hold, "9223372037", hold}, // overflows a duration
		{hold, "18446744074", hold},
		{hold, "9223372036854775807", hold},
		{hold, "99999999999999999999999999", hold}, // overflows an int64
		{1500 * time.Millisecond, "1", time.Second},
		{1500 * time.Millisecond, "2", 1500 * time.Millisecond},
	} {
		f := newFixture(t, func(c *api.Config) { c.Hold = tc.longest })
		f.register(s, "alpha")
		held := f.hold(s, m{"hold": whole(tc.hold)})
		eq(t, held.d, tc.want)
		f.neverHeld()
		held.leave()
	}

	f := newFixture(t)
	f.register(s, "alpha")
	held := f.hold(s, nil)
	eq(t, held.d, hold)
	held.leave()
	for _, zero := range []string{"0", "-0"} {
		eq(t, object(t, f.post("wait", s, m{"hold": whole(zero)})), m{"messages": []any{}})
	}
	f.send(s, "alpha", "x")
	eq(t, f.peek(s, nil), []string{"x"})
	for _, wrong := range []string{"-1", "-99999999999999999999999999", "1.5", `"5"`, "true", "[5]"} {
		refused(t, f.post("wait", s, m{"hold": whole(wrong)}), http.StatusBadRequest, api.BadRequest)
	}
	f.neverHeld()
}

// R-P17D-GCWY
func TestConfirm(t *testing.T) {
	f := newFixture(t)
	a, b, c := on("ld01", "a", "p"), on("ld01", "b", "p"), on("ld01", "c", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	var numbers []int64
	for _, text := range []string{"one", "two", "three", "four"} {
		f.send(b, "alpha", "between")
		numbers = append(numbers, f.send(a, "beta", text))
	}
	all := []string{"one", "two", "three", "four"}
	eq(t, f.peek(b, nil), all)
	eq(t, f.peek(b, m{"confirm": 0}), all)
	eq(t, f.peek(b, m{"confirm": numbers[1]}), all[2:])
	for _, lower := range []int64{0, numbers[0], numbers[1]} {
		eq(t, f.peek(b, m{"confirm": lower}), all[2:])
		eq(t, f.peek(b, nil), all[2:])
	}
	f.register(c, "beta")
	eq(t, f.peek(c, nil), all[2:])
	eq(t, f.peek(c, m{"confirm": numbers[2]}), all[3:])
	f.end(c)
	f.register(b, "beta")
	eq(t, f.peek(b, nil), all[3:])
	eq(t, len(f.peek(a, nil)), 4)
	// It stands while the wait is held, and when it is answered.
	held := f.hold(b, m{"confirm": numbers[3]})
	eq(t, f.peek(b, nil), []string{})
	f.send(a, "beta", "five")
	eq(t, texts(t, held.answer()), []string{"five"})
	eq(t, f.peek(b, nil), []string{"five"})
}

// R-P2F9-U4NN
func TestConfirmRefusals(t *testing.T) {
	f := newFixture(t)
	a, b := on("ld01", "a", "p"), on("ld01", "b", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	first := f.send(a, "beta", "one")
	foreign := f.send(a, "alpha", "foreign")
	last := f.send(a, "beta", "two")
	newest := f.send(a, "alpha", "foreign")
	for _, confirm := range []any{foreign, newest, last + 99, whole("9223372036854775807"), whole("99999999999999999999999999")} {
		refused(t, f.post("wait", b, m{"confirm": confirm}), http.StatusBadRequest, api.BadConfirm)
		eq(t, f.peek(b, nil), []string{"one", "two"})
	}
	for _, confirm := range []string{"-1", "-99999999999999999999999999", fmt.Sprint(last, ".5"), fmt.Sprintf("%q", fmt.Sprint(last)), "true"} {
		refused(t, f.post("wait", b, m{"confirm": whole(confirm)}), http.StatusBadRequest, api.BadRequest)
		eq(t, f.peek(b, nil), []string{"one", "two"})
	}
	// A number of the name the session held before.
	f.register(b, "gamma")
	refused(t, f.post("wait", b, m{"confirm": first}), http.StatusBadRequest, api.BadConfirm)
	f.register(b, "beta")
	eq(t, f.peek(b, nil), []string{"one", "two"})
	f.neverHeld()
}

// R-CGLO-LYVA
func TestNotHolding(t *testing.T) {
	f := newFixture(t)
	s, resumed, other := on("ld01", "a", "p"), on("ld01", "a", "q"), on("ld01", "b", "p")
	lost := func(s session, status int, text string) {
		t.Helper()
		refused(t, f.post("send", s, m{"to": "alpha@ld01", "text": "x"}), status, text)
		refused(t, f.post("wait", s, nil), status, text)
		refused(t, f.post("wait", s, m{"hold": 0}), status, text)
	}
	f.register(other, "alpha")
	lost(s, http.StatusGone, api.NoName)
	f.register(s, "alpha")
	lost(other, http.StatusConflict, api.Taken)
	lost(resumed, http.StatusGone, api.NoName)
	f.register(resumed, "alpha")
	lost(s, http.StatusConflict, api.Taken)
	f.end(resumed)
	lost(resumed, http.StatusGone, api.NoName)
	f.register(s, "alpha")
	f.register(resumed, "beta")
	lost(s, http.StatusGone, api.NoName)
	lost(on("ld02", "a", "q"), http.StatusGone, api.NoName)
	f.neverHeld()
}

// R-CHTK-ZQLZ
func TestHeldLosesName(t *testing.T) {
	f := newFixture(t)
	s, resumed, other := on("ld01", "a", "p"), on("ld01", "a", "q"), on("ld01", "b", "p")
	for name, tc := range map[string]struct {
		lose   func()
		status int
		text   string
	}{
		"another session": {func() { f.register(other, "alpha") }, http.StatusConflict, api.Taken},
		"another process": {func() { f.register(resumed, "alpha") }, http.StatusConflict, api.Taken},
		"without a name":  {func() { object(t, f.post("register", resumed, nil)) }, http.StatusConflict, api.Taken},
		"ended":           {func() { f.end(s) }, http.StatusGone, api.NoName},
		"process ended": {func() {
			eq(t, f.do("ann", http.MethodPost, "/api/end", `{"host":"ld01","process":"p"}`).Code, http.StatusNoContent)
		}, http.StatusGone, api.NoName},
		"renamed":                      {func() { f.register(s, "beta") }, http.StatusGone, api.NoName},
		"renamed from another process": {func() { f.register(resumed, "beta") }, http.StatusGone, api.NoName},
	} {
		t.Run(name, func(t *testing.T) {
			f.register(s, "alpha")
			first, second := f.hold(s, nil), f.hold(s, nil)
			tc.lose()
			refused(t, first.answer(), tc.status, tc.text)
			refused(t, second.answer(), tc.status, tc.text)
		})
	}
}

// R-CJ1H-DICO
func TestBusy(t *testing.T) {
	f := newFixture(t, func(c *api.Config) { c.MaxWaits = 2 })
	a, b := on("ld01", "a", "p"), on("ld01", "b", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	first := f.send(a, "beta", "one")
	last := f.send(a, "beta", "two")
	// Waits that are not held take no place.
	for range 3 {
		eq(t, f.peek(a, nil), []string{})
		eq(t, texts(t, f.post("wait", b, nil)), []string{"one", "two"})
	}
	one, two := f.hold(a, nil), f.hold(a, nil)
	busy := func(s session, confirm int64) {
		t.Helper()
		refused(t, f.post("wait", s, m{"confirm": confirm}), http.StatusServiceUnavailable, api.Busy)
		f.neverHeld()
	}
	busy(a, 0)
	eq(t, texts(t, f.post("wait", b, m{"confirm": first})), []string{"two"})
	busy(b, last)
	eq(t, f.peek(b, nil), []string{})
	// A place is free again once its wait is answered.
	one.fire <- f.clock()
	eq(t, texts(t, one.answer()), []string{})
	three := f.hold(b, nil)
	busy(a, 0)
	f.send(a, "beta", "three")
	eq(t, texts(t, three.answer()), []string{"three"})
	four := f.hold(a, nil)
	busy(a, 0)
	f.send(b, "alpha", "four")
	eq(t, texts(t, two.answer()), []string{"four"})
	eq(t, texts(t, four.answer()), []string{"four"})
}

// R-CK9D-RA3D
func TestClientGone(t *testing.T) {
	f := newFixture(t, func(c *api.Config) { c.MaxWaits = 1 })
	a, b := on("ld01", "a", "p"), on("ld01", "b", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	held := f.hold(a, nil)
	f.advance(silent)
	f.expect("alpha@ld01", store.Listening, f.stamp())
	held.leave()
	gone := f.stamp()
	held = f.hold(b, nil)
	f.advance(silent)
	f.expect("alpha@ld01", store.Silent, gone)
	f.expect("beta@ld01", store.Listening, f.stamp())
	held.leave()
}

// R-CMP6-ITKR
func TestStop(t *testing.T) {
	f := newFixture(t, func(c *api.Config) { c.MaxWaits = 2 })
	a, b := on("ld01", "a", "p"), on("ld01", "b", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	one, two := f.hold(a, nil), f.hold(b, nil)
	var calls sync.WaitGroup
	for range 4 {
		calls.Go(f.server.Stop)
		calls.Go(func() { f.get("ann", "") })
	}
	calls.Wait()
	empty := m{"messages": []any{}}
	eq(t, object(t, one.answer()), empty)
	eq(t, object(t, two.answer()), empty)
	for range 3 {
		eq(t, object(t, f.post("wait", a, nil)), empty)
		eq(t, object(t, f.post("wait", a, m{"hold": 0})), empty)
	}
	f.server.Stop()
	f.neverHeld()

	number := f.send(a, "beta", "one")
	f.send(a, "beta", "two")
	eq(t, texts(t, f.post("wait", b, nil)), []string{"one", "two"})
	eq(t, texts(t, f.post("wait", b, m{"confirm": number})), []string{"two"})
	refused(t, f.post("wait", b, m{"confirm": 1 << 40}), http.StatusBadRequest, api.BadConfirm)
	eq(t, names(t, f.get("ann", "")), []string{"alpha@ld01", "beta@ld01"})
	f.end(a)
	refused(t, f.post("wait", a, nil), http.StatusGone, api.NoName)
	f.register(a, "alpha")
}
