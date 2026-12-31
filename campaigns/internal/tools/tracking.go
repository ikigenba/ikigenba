package tools

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/ikigenba/ikigenba/appkit/candidates"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// maxPages bounds a call's time, since one page check can take five seconds.
const maxPages = 5

func tooMany() error { return refusal(RefusalInvalid, RefuseTooMany) }

func pageRefusal(reason string) error {
	text := RefusePageUnreachable
	switch reason {
	case checks.ReasonOutside:
		text = RefusePageOutside
	case checks.ReasonStatus:
		text = RefusePageStatus
	case checks.ReasonRedirect:
		text = RefusePageRedirect
	case checks.ReasonNotHTML:
		text = RefusePageNotHTML
	}
	return refusal(RefusalInvalid, text)
}

// checkPages records the passes only once every page has passed.
func (h handlers) checkPages(ctx context.Context, pages []string) error {
	for _, page := range pages {
		if reason := h.Pages.Check(ctx, page); reason != "" {
			return pageRefusal(reason)
		}
	}
	for _, page := range pages {
		if err := h.Store.PageChecked(ctx, page, ""); err != nil {
			return storeError(err, false)
		}
	}
	return nil
}

// findCandidates goes on after a failure, since an unknown business is refused before one that can't be asked about.
func (h handlers) findCandidates(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if !store.ValidCandidateID(id) {
			return unknownCandidate()
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if h.Candidates == nil {
		return candidateFailure()
	}
	var failed error
	for _, id := range ids {
		_, err := h.Candidates.Candidate(ctx, id)
		if errors.Is(err, candidates.ErrNotFound) {
			return unknownCandidate()
		}
		if err != nil {
			failed = candidateFailure()
		}
		if ctx.Err() != nil {
			break
		}
	}
	return failed
}

func (h handlers) leadsTo(page store.PageState) string {
	if page.URL != "" && !page.Failing && h.Pages.Allowed(page.URL) {
		return page.URL
	}
	return h.DefaultDestination
}

func (h handlers) trackingAnswer(r store.TrackingRow) TrackingID {
	id := r.TrackingID
	return TrackingID{
		ID: id.ID, Code: id.Code, Link: h.LinkPrefix + id.Code, Candidate: id.Candidate, Label: id.Label, Page: id.Page,
		LeadsTo: h.leadsTo(r.Page), PageFailing: r.Page.Failing, PageReason: r.Page.Reason, PageChecked: stamp(r.Page.Checked),
		Campaign: r.Campaign, Piece: r.Piece, Channel: r.Channel, CampaignDeleted: r.CampaignDeleted,
		Created: stamp(id.Created), CreatedBy: id.CreatedUserID, CreatedEmail: id.CreatedUserEmail,
		Visits: r.Visits, First: stamp(r.First), Last: stamp(r.Last), Calls: r.Calls, Cancelled: r.Cancelled,
	}
}

func (h handlers) trackingIDs(ctx context.Context, _ identity.Caller, in TrackingIDsArgs) (TrackingIDList, error) {
	var created, id string
	z, err := window("tracking_ids", in.Page, in.Limit, &created, &id)
	if err != nil {
		return TrackingIDList{}, err
	}
	if in.Candidate != "" && !store.ValidCandidateID(in.Candidate) {
		return TrackingIDList{}, unknownCandidate()
	}
	if in.Campaign != "" && !store.ValidCampaignID(in.Campaign) {
		return TrackingIDList{}, missing()
	}
	filter := store.TrackingFilter{Campaign: in.Campaign, Words: strings.Fields(in.Label)}
	if in.Candidate != "" {
		if in.Campaign != "" {
			// Only this read knows a deleted campaign from an unknown one.
			if _, err = h.Store.ListTrackingIDs(ctx, store.TrackingFilter{Campaign: in.Campaign}, "", "", 1); err != nil {
				return TrackingIDList{}, storeError(err, false)
			}
		}
		if filter.Candidates, err = h.mergedCandidates(ctx, in.Candidate); err != nil {
			return TrackingIDList{}, err
		}
	}
	rows, err := h.Store.ListTrackingIDs(ctx, filter, created, id, z+1)
	if err != nil {
		return TrackingIDList{}, storeError(err, false)
	}
	out := TrackingIDList{TrackingIDs: []TrackingID{}}
	for i, r := range rows {
		if i == z {
			last := rows[i-1].TrackingID
			out.Next = next("tracking_ids", stamp(last.Created), last.ID)
			break
		}
		out.TrackingIDs = append(out.TrackingIDs, h.trackingAnswer(r))
	}
	return out, nil
}

func (h handlers) mergedCandidates(ctx context.Context, candidate string) ([]string, error) {
	if h.Candidates == nil {
		return nil, candidateFailure()
	}
	merged, more, err := h.Candidates.MergedIDs(ctx, candidate)
	if errors.Is(err, candidates.ErrNotFound) {
		return []string{candidate}, nil
	}
	if err != nil {
		return nil, candidateFailure()
	}
	if more {
		return nil, tooMany()
	}
	return append([]string{candidate}, merged...), nil
}

func (h handlers) trackingID(ctx context.Context, _ identity.Caller, in TrackingIDArgs) (TrackingID, error) {
	r, err := h.trackingRow(ctx, in.TrackingID)
	if err != nil {
		return TrackingID{}, err
	}
	return h.trackingAnswer(r), nil
}

func (h handlers) trackingRow(ctx context.Context, id string) (store.TrackingRow, error) {
	if !store.ValidTrackingID(id) {
		return store.TrackingRow{}, missing()
	}
	r, err := h.Store.GetTrackingID(ctx, id)
	return r, storeError(err, false)
}

func (h handlers) createTrackingIDs(ctx context.Context, c identity.Caller, in CreateTrackingIDsArgs) (TrackingIDsMade, error) {
	if len(in.TrackingIDs) > store.MaxCreate {
		return TrackingIDsMade{}, tooMany()
	}
	var businesses, pages []string
	inputs := make([]store.TrackingInput, 0, len(in.TrackingIDs))
	valid := len(in.TrackingIDs) > 0
	for _, x := range in.TrackingIDs {
		if x.Candidate == "" && x.Label == "" || x.Label != "" && !store.ValidText(x.Label) {
			valid = false
		}
		if x.Candidate != "" && !slices.Contains(businesses, x.Candidate) {
			businesses = append(businesses, x.Candidate)
		}
		if x.Page != "" && !slices.Contains(pages, x.Page) {
			pages = append(pages, x.Page)
		}
		inputs = append(inputs, store.TrackingInput{Candidate: x.Candidate, Label: x.Label, Page: x.Page})
	}
	if len(pages) > maxPages {
		return TrackingIDsMade{}, tooMany()
	}
	if !valid {
		return TrackingIDsMade{}, invalid()
	}
	if err := h.findCandidates(ctx, businesses); err != nil {
		return TrackingIDsMade{}, err
	}
	if err := h.checkPages(ctx, pages); err != nil {
		return TrackingIDsMade{}, err
	}
	rows, err := h.Store.CreateTrackingIDs(ctx, inputs, c.UserID, c.Email)
	if err != nil {
		return TrackingIDsMade{}, storeError(err, false)
	}
	out := TrackingIDsMade{TrackingIDs: make([]TrackingID, 0, len(rows))}
	for _, r := range rows {
		out.TrackingIDs = append(out.TrackingIDs, h.trackingAnswer(r))
	}
	return out, nil
}

func (h handlers) editTrackingID(ctx context.Context, _ identity.Caller, in EditTrackingIDArgs) (TrackingIDChange, error) {
	if in.Label != nil && *in.Label != "" && !store.ValidText(*in.Label) {
		return TrackingIDChange{}, invalid()
	}
	held, err := h.trackingRow(ctx, in.TrackingID)
	if err != nil {
		return TrackingIDChange{}, err
	}
	if err = editRefusal(held, in); err != nil {
		return TrackingIDChange{}, err
	}
	if in.Candidate != nil && *in.Candidate != "" && *in.Candidate != held.TrackingID.Candidate {
		if err = h.findCandidates(ctx, []string{*in.Candidate}); err != nil {
			return TrackingIDChange{}, err
		}
	}
	if in.Page != nil && *in.Page != "" && *in.Page != held.TrackingID.Page {
		if err = h.checkPages(ctx, []string{*in.Page}); err != nil {
			return TrackingIDChange{}, err
		}
	}
	r, changed, err := h.Store.EditTrackingID(ctx, store.TrackingEdit{ID: in.TrackingID, Candidate: in.Candidate, Label: in.Label, Page: in.Page})
	if errors.Is(err, store.ErrInvalid) {
		// A visit, a call or another edit came since the read above, so the refusal is by what is held now.
		if held, now := h.trackingRow(ctx, in.TrackingID); now == nil {
			if refused := editRefusal(held, in); refused != nil {
				return TrackingIDChange{}, refused
			}
		}
	}
	if err != nil {
		return TrackingIDChange{}, storeError(err, true)
	}
	return TrackingIDChange{h.trackingAnswer(r), changed}, nil
}

// editRefusal says why an id as it is held can't take an edit, nil when it can.
func editRefusal(held store.TrackingRow, in EditTrackingIDArgs) error {
	candidate, label := held.TrackingID.Candidate, held.TrackingID.Label
	if in.Candidate != nil {
		candidate = *in.Candidate
	}
	if in.Label != nil {
		label = *in.Label
	}
	if candidate == "" && label == "" {
		return invalid()
	}
	if candidate != held.TrackingID.Candidate && (held.Piece != "" || held.Visits > 0 || held.Calls > 0) {
		return refusal(RefusalInvalid, RefuseState)
	}
	return nil
}

func (h handlers) trackingVisits(ctx context.Context, _ identity.Caller, in TrackingListArgs) (TrackingVisits, error) {
	var seq int64
	z, err := window("tracking_visits", in.Page, in.Limit, &seq)
	if err != nil {
		return TrackingVisits{}, err
	}
	if !store.ValidTrackingID(in.TrackingID) {
		return TrackingVisits{}, missing()
	}
	rows, err := h.Store.ListTrackingVisits(ctx, in.TrackingID, seq, z+1)
	if err != nil {
		return TrackingVisits{}, storeError(err, false)
	}
	out := TrackingVisits{Visits: []Visit{}}
	for i, v := range rows {
		if i == z {
			out.Next = next("tracking_visits", rows[i-1].Seq)
			break
		}
		out.Visits = append(out.Visits, Visit{stamp(v.At), v.UserAgent, v.Referrer, v.Address, v.Page})
	}
	return out, nil
}

func (h handlers) trackingCalls(ctx context.Context, _ identity.Caller, in TrackingListArgs) (TrackingCalls, error) {
	var confirmed, call string
	z, err := window("tracking_calls", in.Page, in.Limit, &confirmed, &call)
	if err != nil {
		return TrackingCalls{}, err
	}
	if !store.ValidTrackingID(in.TrackingID) {
		return TrackingCalls{}, missing()
	}
	rows, err := h.Store.ListCalls(ctx, in.TrackingID, confirmed, call, z+1)
	if err != nil {
		return TrackingCalls{}, storeError(err, false)
	}
	out := TrackingCalls{Calls: []Call{}}
	for i, r := range rows {
		if i == z {
			last := rows[i-1]
			out.Next = next("tracking_calls", stamp(last.Confirmed), last.Call)
			break
		}
		out.Calls = append(out.Calls, Call{r.Call, stamp(r.Start), stamp(r.Confirmed), stamp(r.Cancelled)})
	}
	return out, nil
}

func (h handlers) unknownCodes(ctx context.Context, _ identity.Caller, in UnknownCodesArgs) (UnknownCodes, error) {
	var last, code string
	z, err := window("unknown_codes", in.Page, in.Limit, &last, &code)
	if err != nil {
		return UnknownCodes{}, err
	}
	rows, err := h.Store.ListUnknownCodes(ctx, last, code, z+1)
	if err != nil {
		return UnknownCodes{}, storeError(err, false)
	}
	out := UnknownCodes{Codes: []UnknownCode{}}
	for i, r := range rows {
		if i == z {
			end := rows[i-1]
			out.Next = next("unknown_codes", stamp(end.Last), end.Code)
			break
		}
		out.Codes = append(out.Codes, UnknownCode{r.Code, r.Cut, stamp(r.First), stamp(r.Last), r.Count, r.UserAgent, r.Referrer, r.Address})
	}
	return out, nil
}
