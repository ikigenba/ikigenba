package pages

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// What the owner asked for, as an outcome tells it.
const (
	actionOpen   = "open"
	actionMove   = "move"
	actionLength = "length"
)

// What became of it.
const (
	resultDone   = "done"
	resultBusy   = "busy"
	resultUnread = "unread"
	resultTaken  = "taken"
)

// changeResults are the results a move or a new length has when the engine returns
// one of these errors.
var changeResults = map[string]error{
	resultBusy:   calls.ErrBusy,
	resultTaken:  store.ErrTaken,
	"begun":      calls.ErrBegun,
	"gone":       calls.ErrGone,
	"past":       calls.ErrPast,
	resultUnread: calls.ErrUnread,
	"refused":    calls.ErrRefused,
	"unsure":     calls.ErrUnsure,
}

// openOutcome is the screen with what became of opening an hour. The outcomes in
// its address are read by outcome.
func openOutcome(result string, start time.Time) string {
	return ownerPath + "?" + url.Values{"action": {actionOpen}, "result": {result}, "time": {when.ID(start)}}.Encode() + "#outcome"
}

func (h *handler) postMove(w http.ResponseWriter, r *http.Request) {
	h.postChange(w, r, func(b store.Booking, form url.Values) (url.Values, error) {
		date, err := time.Parse(time.DateOnly, form.Get("date"))
		hour, ok := number(form.Get("hour"))
		if err != nil || !ok {
			return url.Values{"action": {actionMove}}, calls.ErrPast
		}
		start, ok := h.grid.Hour(date, hour)
		if !ok {
			return url.Values{"action": {actionMove}}, calls.ErrPast
		}
		_, err = h.cfg.Calls.Move(r.Context(), b.ID, start)
		return url.Values{"action": {actionMove}, "time": {when.ID(start)}}, err
	})
}

func (h *handler) postLength(w http.ResponseWriter, r *http.Request) {
	h.postChange(w, r, func(b store.Booking, form url.Values) (url.Values, error) {
		minutes, ok := lengthOf(form.Get("minutes"))
		if !ok {
			return nil, store.ErrNotFound
		}
		_, err := h.cfg.Calls.SetLength(r.Context(), b.ID, minutes)
		return url.Values{"action": {actionLength}, "minutes": {strconv.Itoa(minutes)}}, err
	})
}

// postChange has change do what a form asks of the booking in the query, and
// answers with the outcome. change returns what the address of the outcome says of
// what was asked for, and store.ErrNotFound when there is none to tell.
func (h *handler) postChange(w http.ResponseWriter, r *http.Request, change func(store.Booking, url.Values) (url.Values, error)) {
	form, err := readForm(r)
	if err != nil {
		h.notFound(w, r)
		return
	}
	id := r.URL.Query().Get("call")
	b, err := h.cfg.Calls.FindID(r.Context(), id)
	var query url.Values
	if err == nil {
		query, err = change(b, form)
	}
	if errors.Is(err, store.ErrNotFound) {
		redirect(w, http.StatusSeeOther, ownerPath)
		return
	}
	result := resultDone
	if err != nil {
		if result = resultOf(err); result == "" {
			h.wentWrong(w, r)
			return
		}
	}
	now := h.cfg.Now()
	mondays := h.mondays(now)
	hours, err := h.cfg.Calls.Hours(r.Context(), from(mondays, h.owner))
	if err != nil {
		h.wentWrong(w, r)
		return
	}
	at := "#outcome"
	if _, selected := h.weeks(mondays, hours, id, now); selected != nil {
		at = "#details"
	}
	query.Set("call", id)
	query.Set("result", result)
	redirect(w, http.StatusSeeOther, ownerPath+"?"+query.Encode()+at)
}

// resultOf is the result an error of Move or SetLength tells, empty for a failure.
func resultOf(err error) string {
	for result, is := range changeResults {
		if errors.Is(err, is) {
			return result
		}
	}
	return ""
}

// outcome reads what became of something the owner pressed from the query of the
// screen's address, nil for a query that tells of nothing. Its Hidden is for the
// caller to say.
func (h *handler) outcome(ctx context.Context, query url.Values) (*outcome, error) {
	out := &outcome{Action: query.Get("action"), Result: query.Get("result")}
	start, timed := when.Parse(query.Get("time"))
	switch out.Action {
	case actionOpen:
		if !timed || out.Result != resultBusy && out.Result != resultUnread {
			return nil, nil
		}
		out.Hours = []when.Moment{h.hourAt(start)}
		return out, nil
	case actionMove, actionLength:
	default:
		return nil, nil
	}
	if _, told := changeResults[out.Result]; !told && out.Result != resultDone {
		return nil, nil
	}
	b, err := h.cfg.Calls.FindID(ctx, query.Get("call"))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if out.Result == resultBusy || out.Result == resultTaken {
		// These tell the time the call would have had.
		minutes, long := lengthOf(query.Get("minutes"))
		switch {
		case out.Action == actionMove && timed:
			b.Start = start
		case out.Action == actionLength && long:
			b.Minutes = minutes
		default:
			return nil, nil
		}
	}
	out.Name, out.When = b.Name, when.At(b.Start, b.End(), h.owner)
	return out, nil
}

// lengthOf reads a length a call can have, in minutes.
func lengthOf(text string) (int, bool) {
	n, ok := number(text)
	return n, ok && n >= calls.LengthStep && n <= calls.MaxLength && n%calls.LengthStep == 0
}

// number reads a number as the forms send it.
func number(text string) (int, bool) {
	n, err := strconv.Atoi(text)
	return n, err == nil && strconv.Itoa(n) == text
}
