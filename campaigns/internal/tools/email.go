package tools

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

// SendEmailArgs supplies arguments for the corresponding MCP tool.
type SendEmailArgs struct {
	Piece   string `json:"piece" mcp:"required"`
	To      string `json:"to" mcp:"required"`
	Subject string `json:"subject" mcp:"required"`
	Body    string `json:"body" mcp:"required"`
}

// UnsubscribedArgs supplies arguments for the corresponding MCP tool.
type UnsubscribedArgs struct {
	Page  *string `json:"page" description:"Continues a previous answer: pass the next value it returned, with the same filters. Leave out for the first page."`
	Limit *int    `json:"limit" description:"Most entries to return, 1 to 500; 25 when left out."`
}

// UnsubscribedAddress is one address on the do-not-mail list.
type UnsubscribedAddress struct {
	Address string `json:"address"`
	Added   string `json:"added"`
}

// UnsubscribedList is a window of the do-not-mail list.
type UnsubscribedList struct {
	Unsubscribed []UnsubscribedAddress `json:"unsubscribed"`
	Next         *string               `json:"next" description:"Present when more entries follow; pass it back as page to get them."`
}

// unmarked is a piece whose email Google took, or may have taken, and that was
// not marked. The latest is still blank: a call holds the one it came at, and
// those filled in from there on happened while it waited.
type unmarked struct {
	piece string
	next  *unmarked
}

func (h handlers) sendEmail(ctx context.Context, c identity.Caller, in SendEmailArgs) (PieceChange, error) {
	to := strings.TrimSpace(in.To)
	if !store.ValidAddress(to) {
		return PieceChange{}, invalid()
	}
	came := h.latest.Load()
	// What is read below holds until the piece is marked: no other call sends meanwhile.
	select {
	case h.sending <- struct{}{}:
		defer func() { <-h.sending }()
	case <-ctx.Done():
		return PieceChange{}, storeError(ctx.Err(), false)
	}
	listed, e := h.Store.IsUnsubscribed(ctx, to)
	if e != nil {
		return PieceChange{}, storeError(e, false)
	}
	if listed {
		return PieceChange{}, refusal(RefusalInvalid, RefuseUnsubscribed)
	}
	if !store.ValidText(in.Subject) || !store.ValidText(in.Body) || strings.ContainsFunc(in.Subject, unicode.IsControl) {
		return PieceChange{}, invalid()
	}
	if e = h.sendable(ctx, in.Piece); e != nil {
		return PieceChange{}, e
	}
	for ; came.next != nil; came = came.next {
		if came.piece == in.Piece {
			return PieceChange{}, refusal(RefusalUnavailable, RefuseMaybeSent)
		}
	}
	// A caller that goes away now must not lose what became of the email.
	ctx = context.WithoutCancel(ctx)
	if e = h.Email.Send(ctx, email.Message{To: to, Subject: in.Subject, Body: in.Body}); errors.Is(e, email.ErrMaybeSent) {
		return PieceChange{}, h.maybeSent(came, in.Piece)
	} else if e != nil {
		return PieceChange{}, sendError(e)
	}
	p, ch, e := h.Store.PieceSent(ctx, store.PieceAction{Piece: in.Piece, UserID: c.UserID, UserEmail: c.Email})
	if e != nil {
		return PieceChange{}, h.maybeSent(came, in.Piece)
	}
	if ch {
		trail.PieceDelivered(ctx, h.Telemetry, h.Events, p.Campaign, p.Candidate, p.ID, p.Channel, p.How)
	}
	return PieceChange{record(p), ch}, nil
}

// maybeSent fills in the latest unmarked piece, so that the calls waiting for it
// send nothing, and refuses the call whose email it was.
func (h handlers) maybeSent(latest *unmarked, piece string) error {
	latest.piece, latest.next = piece, &unmarked{}
	h.latest.Store(latest.next)
	return refusal(RefusalUnavailable, RefuseMaybeSent)
}

// sendable refuses a piece no email may be sent for.
func (h handlers) sendable(ctx context.Context, id string) error {
	if !validPiece(id) {
		return missing()
	}
	r, e := h.Store.GetPiece(ctx, id)
	if e != nil {
		return storeError(e, false)
	}
	if r.Piece.Channel != store.ChannelEmail {
		return refusal(RefusalInvalid, RefuseNotEmail)
	}
	if r.Piece.State == store.StateDelivered {
		return refusal(RefusalInvalid, RefuseDelivered)
	}
	m, e := h.Store.GetMember(ctx, r.Piece.Campaign, r.Piece.Candidate)
	if e != nil {
		return storeError(e, false)
	}
	if r.Piece.State != store.StatePlanned || m.Member.Rejected {
		return refusal(RefusalInvalid, RefuseState)
	}
	return nil
}

func sendError(err error) error {
	switch {
	case errors.Is(err, email.ErrDenied):
		return refusal(RefusalUnavailable, RefuseDenied)
	case errors.Is(err, email.ErrRefused):
		return refusal(RefusalInvalid, RefuseEmail)
	default:
		return refusal(RefusalUnavailable, RefuseGoogle)
	}
}

func (h handlers) unsubscribed(ctx context.Context, _ identity.Caller, in UnsubscribedArgs) (UnsubscribedList, error) {
	var added, address string
	z, err := window("unsubscribed", in.Page, in.Limit, &added, &address)
	if err != nil {
		return UnsubscribedList{}, err
	}
	rows, err := h.Store.ListUnsubscribed(ctx, added, address, z+1)
	if err != nil {
		return UnsubscribedList{}, storeError(err, false)
	}
	out := UnsubscribedList{Unsubscribed: []UnsubscribedAddress{}}
	for i, r := range rows {
		if i == z {
			end := rows[i-1]
			out.Next = next("unsubscribed", stamp(end.Added), end.Address)
			break
		}
		out.Unsubscribed = append(out.Unsubscribed, UnsubscribedAddress{r.Address, stamp(r.Added)})
	}
	return out, nil
}
