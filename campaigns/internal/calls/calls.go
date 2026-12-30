// Package calls answers the scheduler: it keeps calls against the tracking ids
// they came from and says what codes stand for.
package calls

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// MaxBody is the largest request body answered, in bytes.
const MaxBody = 65536

const maxCallBytes = 200

// time.Parse also takes a one-digit hour, a comma for the point and an offset
// beyond a day, which RFC 3339 does not.
var shape = regexp.MustCompile(`^[0-9-]{10}T[0-9:]{8}(\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

var errBody = errors.New("unusable body")

// Handler answers /calls and /tracking, whoever asks.
func Handler(st *store.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var answer func(context.Context, *store.Store, map[string]json.RawMessage) (any, error)
		switch r.URL.Path {
		case "/calls":
			answer = record
		case "/tracking":
			answer = lookup
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// A map, since a struct would take members named in another letter case.
		var members map[string]json.RawMessage
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
		if err != nil || json.Unmarshal(body, &members) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out, err := answer(r.Context(), st, members)
		// The year 1 at midnight UTC is a valid text but the store's zero time,
		// which it refuses; telling it again would not help, so it is no 503.
		if errors.Is(err, errBody) || errors.Is(err, store.ErrInvalid) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		text, err := json.Marshal(out)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(text)
	})
}

type known struct {
	Known bool `json:"known"`
}

func record(ctx context.Context, st *store.Store, members map[string]json.RawMessage) (any, error) {
	call, okCall := text(members["call"])
	code, okCode := text(members["code"])
	start, okStart := moment(members["start"])
	confirmed, okConfirmed := moment(members["confirmed"])
	cancelled, okCancelled := optional(members["cancelled"])
	if !okCall || call == "" || len(call) > maxCallBytes || !okCode || !okStart || !okConfirmed || !okCancelled {
		return nil, errBody
	}
	k, err := st.RecordCall(ctx, strings.ToLower(code), store.Call{Call: call, Start: start, Confirmed: confirmed, Cancelled: cancelled})
	return known{k}, err
}

// text reads a JSON string; null is not one.
func text(raw json.RawMessage) (string, bool) {
	var s *string
	if json.Unmarshal(raw, &s) != nil || s == nil {
		return "", false
	}
	return *s, true
}

func moment(raw json.RawMessage) (time.Time, bool) {
	s, ok := text(raw)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil && shape.MatchString(s)
}

// optional reads a moment that may be absent, null or empty.
func optional(raw json.RawMessage) (time.Time, bool) {
	if raw == nil || string(raw) == "null" {
		return time.Time{}, true
	}
	if s, ok := text(raw); ok && s == "" {
		return time.Time{}, true
	}
	return moment(raw)
}

type tracked struct {
	Code      string `json:"code"`
	ID        string `json:"id"`
	Candidate string `json:"candidate"`
	Label     string `json:"label"`
}

type tracking struct {
	Tracking []tracked `json:"tracking"`
}

func lookup(ctx context.Context, st *store.Store, members map[string]json.RawMessage) (any, error) {
	var given []*string
	if json.Unmarshal(members["codes"], &given) != nil || len(given) == 0 || len(given) > store.MaxLookup {
		return nil, errBody
	}
	lower := make([]string, len(given))
	for i, code := range given {
		if code == nil {
			return nil, errBody
		}
		lower[i] = strings.ToLower(*code)
	}
	ids, err := st.LookupCodes(ctx, lower)
	if err != nil {
		return nil, err
	}
	byCode := make(map[string]store.TrackingID, len(ids))
	for _, id := range ids {
		byCode[id.Code] = id
	}
	out := tracking{Tracking: []tracked{}}
	seen := make(map[string]bool, len(given))
	for i, code := range given {
		id, ok := byCode[lower[i]]
		if !ok || seen[*code] {
			continue
		}
		seen[*code] = true
		out.Tracking = append(out.Tracking, tracked{Code: *code, ID: id.ID, Candidate: id.Candidate, Label: id.Label})
	}
	return out, nil
}
