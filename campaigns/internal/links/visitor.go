package links

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// MaxBody is the most bytes the body of a call from the owner's site may have.
const MaxBody = 65536

type visitAnswer struct {
	Known       bool   `json:"known"`
	Destination string `json:"destination"`
}

// Visitor returns the route on which the owner's site tells a visit and asks
// where to go, and tells an address that unsubscribes.
func Visitor(cfg Config) http.Handler {
	origin := siteOrigin(cfg.DefaultDestination)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var answer func(http.ResponseWriter, *http.Request, map[string]json.RawMessage)
		switch r.URL.Path {
		case "/visitor/visit":
			answer = cfg.answerVisit
		case "/visitor/unsubscribe":
			answer = cfg.answerUnsubscribe
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		for _, o := range r.Header.Values("Origin") {
			if !strings.EqualFold(o, origin) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
		// The keys are read by hand because a struct would match them in any letter case.
		var fields map[string]json.RawMessage
		if err != nil || len(data) > MaxBody || json.Unmarshal(data, &fields) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		answer(w, r, fields)
	})
}

func (cfg Config) answerVisit(w http.ResponseWriter, r *http.Request, fields map[string]json.RawMessage) {
	var code string
	if json.Unmarshal(fields["code"], &code) != nil || code == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	in := visitInput(r, textOf(fields["referrer"]))
	in.Page = textOf(fields["page"])
	answer := visitAnswer{Known: true}
	var err error
	answer.Destination, err = cfg.visit(r.Context(), code, in)
	if errors.Is(err, store.ErrNotFound) {
		answer = visitAnswer{Destination: cfg.DefaultDestination}
		err = cfg.keepUnknown(r.Context(), code, in)
	}
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	body, err := json.Marshal(answer)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// textOf reads a member's string, empty when it is absent or no string.
func textOf(member json.RawMessage) string {
	var s string
	if json.Unmarshal(member, &s) != nil {
		return ""
	}
	return s
}

func (cfg Config) answerUnsubscribe(w http.ResponseWriter, r *http.Request, fields map[string]json.RawMessage) {
	var address *string // nil for a null, which is no string
	if json.Unmarshal(fields["address"], &address) != nil || address == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch err := cfg.Store.Unsubscribe(r.Context(), *address); {
	case errors.Is(err, store.ErrInvalid):
		w.WriteHeader(http.StatusBadRequest)
	case err != nil:
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		w.WriteHeader(http.StatusOK)
	}
}

// siteOrigin is the Origin a browser sends from the homepage's site.
func siteOrigin(homepage string) string {
	u, err := url.Parse(homepage)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
