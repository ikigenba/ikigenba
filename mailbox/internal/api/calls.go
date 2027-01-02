package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

var pages = paging.Token{Tool: "list"}

func (s *Server) register(w http.ResponseWriter, r *http.Request, b *body) {
	session, name := b.session(r), b.optional("name", isName)
	if b.bad {
		http.Error(w, BadRequest, http.StatusBadRequest)
		return
	}
	if isService(name) || isService(session.ID) {
		http.Error(w, Reserved, http.StatusUnprocessableEntity)
		return
	}
	address, held, err := s.cfg.Store.Register(r.Context(), session, name)
	if err != nil {
		refuse(w, err)
		return
	}
	answer(w, struct {
		Address string `json:"address"`
		Held    string `json:"held,omitempty"`
	}{address, held})
}

func (s *Server) end(w http.ResponseWriter, r *http.Request, b *body) {
	session := store.Session{User: user(r), Host: b.required("host", isHost), ID: b.optional("session", isKey), Process: b.required("process", isKey)}
	if b.bad {
		http.Error(w, BadRequest, http.StatusBadRequest)
		return
	}
	if err := s.cfg.Store.End(r.Context(), session); err != nil {
		refuse(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) send(w http.ResponseWriter, r *http.Request, b *body) {
	session, to := b.session(r), b.required("to", isRecipient)
	text := b.required("text", func(text string) bool { return text != "" })
	if b.bad {
		http.Error(w, BadRequest, http.StatusBadRequest)
		return
	}
	if len(text) > MaxText {
		http.Error(w, TooLarge, http.StatusRequestEntityTooLarge)
		return
	}
	address, number, err := s.cfg.Store.Send(r.Context(), session, to, text)
	if err != nil {
		s.unreached(w, r, to, err)
		return
	}
	answer(w, struct {
		Address string `json:"address"`
		Number  int64  `json:"number"`
	}{address, number})
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request, b *body) {
	session, to := b.session(r), b.required("to", isRecipient)
	if b.bad {
		http.Error(w, BadRequest, http.StatusBadRequest)
		return
	}
	if err := s.cfg.Store.Watch(r.Context(), session, to); err != nil {
		s.unreached(w, r, to, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// unreached refuses a send or a watch. When to reaches several sessions it
// answers with the address of each, a page at a time.
func (s *Server) unreached(w http.ResponseWriter, r *http.Request, to string, err error) {
	if !errors.Is(err, store.ErrAmbiguous) {
		refuse(w, err)
		return
	}
	last := "" // the host of the last address written
	for more := true; more; {
		var addresses []store.Address
		addresses, more, err = s.cfg.Store.Matches(r.Context(), user(r), to, last, paging.MaxLimit)
		if err != nil {
			if last == "" {
				refuse(w, err)
			}
			return
		}
		if last == "" {
			http.Error(w, Ambiguous, http.StatusUnprocessableEntity)
		}
		var lines strings.Builder
		for _, a := range addresses {
			lines.WriteString(a.String() + "\n")
			last = a.Host
		}
		if _, err := w.Write([]byte(lines.String())); err != nil {
			return
		}
	}
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	all := query.Get("all")
	filter := store.Filter{State: query.Get("state"), Host: query.Get("host"), Name: query.Get("name"), All: all == "true"}
	var asked *int
	if text := query.Get("limit"); text != "" {
		n, ok := whole(text)
		if !ok {
			http.Error(w, BadRequest, http.StatusBadRequest)
			return
		}
		asked = &n
	}
	if err != nil || !isState(filter.State) || filter.Host != "" && !isHost(filter.Host) || filter.Name != "" && !isPattern(filter.Name) || all != "" && all != "true" && all != "false" {
		http.Error(w, BadRequest, http.StatusBadRequest)
		return
	}
	limit, err := paging.Window(asked)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var after store.Address
	if page := query.Get("page"); page != "" && pages.Decode(page, &after.Name, &after.Host, &after.Session) != nil {
		http.Error(w, paging.BadPage, http.StatusBadRequest)
		return
	}
	addresses, more, err := s.cfg.Store.List(r.Context(), user(r), filter, after, limit)
	if err != nil {
		refuse(w, err)
		return
	}
	type entry struct {
		Address   string `json:"address"`
		State     string `json:"state"`
		LastHeard string `json:"last_heard"`
		Session   string `json:"session,omitempty"`
	}
	list := struct {
		Addresses []entry `json:"addresses"`
		Next      string  `json:"next,omitempty"`
	}{Addresses: make([]entry, 0, len(addresses))}
	for _, a := range addresses {
		list.Addresses = append(list.Addresses, entry{a.String(), a.State, stamp(a.LastHeard), a.Session})
	}
	if more {
		last := addresses[len(addresses)-1]
		list.Next = pages.Encode(last.Name, last.Host, last.Session)
	}
	answer(w, list)
}

// isState says whether the text is a state, or empty for any.
func isState(text string) bool {
	switch text {
	case "", store.Registered, store.Listening, store.Silent, store.Ended:
		return true
	}
	return false
}
