// Package links records visits and sends visitors to where their links lead.
package links

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

// Config supplies the visit store, the trail and bus, the homepage, the
// limiter of unknown codes and the checker of pages.
type Config struct {
	Store              *store.Store
	Telemetry          *telemetry.Writer
	Events             *events.Emitter
	DefaultDestination string
	Unknown            *Limiter
	Pages              *checks.Checker
}

// Handler returns the identity-independent tracking route.
func Handler(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destination := cfg.DefaultDestination
		code, under := strings.CutPrefix(r.URL.Path, "/t/")
		if under && code != "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			ref := r.URL.Query().Get("r")
			if ref == "" {
				ref = r.Header.Get("Referer")
			}
			in := visitInput(r, ref)
			err := store.ErrNotFound
			if tokenShape(code) {
				var led string
				if led, err = cfg.visit(r.Context(), code, in); err == nil {
					destination = led
				}
			}
			if errors.Is(err, store.ErrNotFound) {
				// The visitor is sent on whether or not the code could be kept.
				_ = cfg.keepUnknown(r.Context(), code, in)
			}
		}
		w.Header().Set("Location", destination)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusFound)
	})
}

func visitInput(r *http.Request, referrer string) store.VisitInput {
	return store.VisitInput{UserAgent: r.Header.Get("User-Agent"), Referrer: referrer, Address: r.Header.Get("X-Real-IP")}
}

// visit records and tells a visit of the code and answers where it leads.
func (cfg Config) visit(ctx context.Context, code string, in store.VisitInput) (string, error) {
	v, err := cfg.Store.Visit(ctx, strings.ToLower(code), in)
	if err != nil {
		return "", err
	}
	if v.Piece == "" {
		trail.TrackingVisited(ctx, cfg.Telemetry, v.TrackingID)
		if v.Opened {
			trail.TrackingOpened(ctx, cfg.Telemetry, cfg.Events, v.TrackingID, v.Candidate, v.First)
		}
	} else {
		trail.Visited(ctx, cfg.Telemetry, v.Campaign, v.Piece)
		if v.Opened {
			trail.MemberOpened(ctx, cfg.Telemetry, cfg.Events, v.Campaign, v.Candidate, v.First)
		}
	}
	if v.Page.URL == "" || v.Page.Failing || !cfg.Pages.Allowed(v.Page.URL) {
		return cfg.DefaultDestination, nil
	}
	return v.Page.URL, nil
}

func (cfg Config) keepUnknown(ctx context.Context, code string, in store.VisitInput) error {
	if !cfg.Unknown.Allow(in.Address) {
		return nil
	}
	return cfg.Store.RecordUnknown(ctx, code, in)
}

func tokenShape(s string) bool {
	if len(s) != 26 {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}
