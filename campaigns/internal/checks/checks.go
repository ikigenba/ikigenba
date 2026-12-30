// Package checks decides which pages a link may lead to and whether they open.
package checks

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// The bounds of a check and of a pass.
const (
	Timeout      = 5 * time.Second
	MaxRedirects = 3
	MaxBody      = 65536
	MaxPage      = 2000
	BatchSize    = 100
)

// What a check says of itself to the site.
const (
	UserAgent = "ikigenba-campaigns page check"
	Cookie    = "ikigenba_visitor=vis_0000000000000000"
)

// The reasons a check fails for.
const (
	ReasonOutside     = "outside"
	ReasonUnreachable = "unreachable"
	ReasonStatus      = "status"
	ReasonRedirect    = "redirect"
	ReasonNotHTML     = "not_html"
)

// Checker checks pages of the homepage's site.
type Checker struct {
	transport http.RoundTripper
	home      *url.URL
}

// New builds a checker that sends through client's Transport; with a nil
// client every check of an allowed page fails.
func New(client *http.Client, homepage string) *Checker {
	c := &Checker{}
	if home, err := url.Parse(homepage); err == nil && home.Host != "" {
		c.home = home
	}
	if client != nil {
		c.transport = client.Transport
		if c.transport == nil {
			// The default transport would read the proxy variables.
			c.transport = Client().Transport
		}
	}
	return c
}

// Client returns the client of the running program, which asks no proxy.
func Client() *http.Client {
	return &http.Client{Transport: &http.Transport{
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    Timeout,
		IdleConnTimeout:        30 * time.Second,
		MaxIdleConns:           2,
		MaxResponseHeaderBytes: MaxBody,
	}}
}

// Allowed reports whether page is on the homepage's site and is not one of its
// tracking addresses.
func (c *Checker) Allowed(page string) bool {
	if c.home == nil || page == "" || len(page) > MaxPage || !plain(page) {
		return false
	}
	u, err := url.Parse(page)
	if err != nil || u.User != nil || !sameFold(u.Scheme, c.home.Scheme) || !sameFold(u.Host, c.home.Host) {
		return false
	}
	p := path.Clean("/" + u.Path)
	return p != "/c" && p != "/t" && !strings.HasPrefix(p, "/c/") && !strings.HasPrefix(p, "/t/")
}

// plain reports whether s is visible ASCII without a backslash, which browsers
// read as a slash.
func plain(s string) bool {
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7e || s[i] == '\\' {
			return false
		}
	}
	return true
}

// sameFold compares lengths too, since some letters outside ASCII fold to ASCII ones.
func sameFold(a, b string) bool { return len(a) == len(b) && strings.EqualFold(a, b) }

// Check asks for page and returns the reason it fails, or the empty string
// when it passes.
func (c *Checker) Check(ctx context.Context, page string) string {
	if !c.Allowed(page) {
		return ReasonOutside
	}
	if c.transport == nil {
		return ReasonUnreachable
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	for redirects := 0; ; redirects++ {
		next, reason := c.ask(ctx, page)
		if next == "" {
			return reason
		}
		if redirects == MaxRedirects {
			return ReasonRedirect
		}
		page = next
	}
}

// ask sends one request and returns the allowed page it redirects to, or how
// the check ended. It goes to the transport itself, so that no redirect,
// cookie jar or timeout of the client's has a part in it.
func (c *Checker) ask(ctx context.Context, page string) (next, reason string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return "", ReasonUnreachable
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Cookie", Cookie)
	req.Header.Set("Accept", "text/html")
	res, err := c.transport.RoundTrip(req)
	if err != nil || res == nil {
		return "", ReasonUnreachable
	}
	if res.Body == nil {
		res.Body = http.NoBody
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		next = c.follow(req.URL, res.Header.Get("Location"))
		if next == "" {
			return "", ReasonRedirect
		}
		return next, ""
	case http.StatusOK:
	default:
		return "", ReasonStatus
	}
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(media), "text/html") {
		return "", ReasonNotHTML
	}
	n, err := io.Copy(io.Discard, io.LimitReader(res.Body, MaxBody))
	if err != nil {
		return "", ReasonUnreachable
	}
	if n == 0 {
		return "", ReasonNotHTML
	}
	return "", ""
}

// follow resolves location against from, or returns the empty string when it
// may not be asked for.
func (c *Checker) follow(from *url.URL, location string) string {
	// Resolving would escape a backslash and hide it from Allowed, but a browser
	// reads it as a slash, which can lead to another host.
	if location == "" || strings.Contains(location, "\\") {
		return ""
	}
	u, err := from.Parse(location)
	if err != nil || !c.Allowed(u.String()) {
		return ""
	}
	return u.String()
}

// StartPass checks every page due in the background and closes the channel it
// returns when the pass has ended.
func StartPass(ctx context.Context, st *store.Store, c *Checker) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		pass(ctx, st, c)
	}()
	return done
}

func pass(ctx context.Context, st *store.Store, c *Checker) {
	for {
		pages, err := st.DuePages(ctx, BatchSize)
		if err != nil || len(pages) == 0 {
			return
		}
		for _, page := range pages {
			if ctx.Err() != nil {
				return
			}
			reason := c.Check(ctx, page)
			// A check cut off says nothing about the page.
			if ctx.Err() != nil {
				return
			}
			if st.PageChecked(ctx, page, reason) != nil {
				return
			}
		}
	}
}
