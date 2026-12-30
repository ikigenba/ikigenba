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

// MaxBody is the most bytes a visit call's body may have.
const MaxBody = 65536

type visitAnswer struct {
	Known       bool   `json:"known"`
	Destination string `json:"destination"`
}

// Visitor returns the route on which the owner's site tells a visit and asks
// where to go.
func Visitor(cfg Config) http.Handler {
	origin := siteOrigin(cfg.DefaultDestination)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != "/visitor/visit" {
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
		code, referrer, ok := visitCall(r.Body)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		in := visitInput(r, referrer)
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
	})
}

// visitCall reads a visit call's code and referrer. The keys are read by hand
// because a struct would match them in any letter case.
func visitCall(body io.Reader) (code, referrer string, ok bool) {
	data, err := io.ReadAll(io.LimitReader(body, MaxBody+1))
	if err != nil || len(data) > MaxBody {
		return "", "", false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || json.Unmarshal(fields["code"], &code) != nil || code == "" {
		return "", "", false
	}
	if json.Unmarshal(fields["referrer"], &referrer) != nil {
		referrer = ""
	}
	return code, referrer, true
}

// siteOrigin is the Origin a browser sends from the homepage's site.
func siteOrigin(homepage string) string {
	u, err := url.Parse(homepage)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
