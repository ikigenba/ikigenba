package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

// TrackingIDPrefix begins every tracking id.
const TrackingIDPrefix = "trk_"

// Bounds on one call.
const (
	MaxCreate = 100
	MaxLookup = 100
)

// RetellAfter is how long a sweep leaves a first visit it, or the visit, last sent.
const RetellAfter = 30 * time.Minute

// TrackingID is something the owner put out, whose code its link carries.
type TrackingID struct {
	ID, Code, Candidate, Label, Page string
	Created                          time.Time
	CreatedUserID, CreatedUserEmail  string
}

// TrackingInput describes a tracking id to create.
type TrackingInput struct{ Candidate, Label, Page string }

// TrackingEdit names the editable fields; nil leaves a field unchanged.
type TrackingEdit struct {
	ID                     string
	Candidate, Label, Page *string
}

// TrackingRow combines a tracking id with what points at it and what was counted for it.
type TrackingRow struct {
	TrackingID               TrackingID
	Campaign, Piece, Channel string
	CampaignDeleted          bool
	Page                     PageState
	Visits                   int
	First, Last              time.Time
	Calls, Cancelled         int
}

// TrackingFilter narrows a list; an empty part matches every id.
type TrackingFilter struct {
	Candidates []string
	Campaign   string
	Words      []string
}

// TrackingOpened identifies a tracking id marked opened and its earliest visit.
type TrackingOpened struct {
	ID, Candidate string
	First         time.Time
}

// ValidTrackingID accepts tracking ids.
func ValidTrackingID(s string) bool { return validID(s, TrackingIDPrefix) }

func (s *Store) mintTrackingID(ctx context.Context, tx *sql.Tx) (string, error) {
	return s.mint(ctx, tx, TrackingIDPrefix, 8, "SELECT count(*) FROM tracking_ids WHERE id=?")
}

func (s *Store) mintCode(ctx context.Context, tx *sql.Tx) (string, error) {
	return s.mint(ctx, tx, "", 16, "SELECT (SELECT count(*) FROM pieces WHERE token=?1)+(SELECT count(*) FROM tracking_ids WHERE code=?1)")
}

func insertTrackingID(ctx context.Context, tx *sql.Tx, t TrackingID) error {
	return exec(ctx, tx, "INSERT INTO tracking_ids(id,code,candidate,label,page,created,created_user_id,created_user_email)VALUES(?,?,?,?,?,?,?,?)", t.ID, t.Code, t.Candidate, t.Label, t.Page, text(t.Created), t.CreatedUserID, t.CreatedUserEmail)
}

// pointer is the piece that points at a tracking id, with its campaign; zero when none does.
type pointer struct {
	Piece, Campaign, Candidate, Channel, Destination string
	Deleted                                          bool
}

func pointing(ctx context.Context, tx *sql.Tx, id string) (pointer, error) {
	p, e := one[pointer](ctx, tx, "SELECT p.id AS piece,p.campaign,p.candidate,p.channel,c.destination,c.deleted FROM pieces p JOIN campaigns c ON c.id=p.campaign WHERE p.tracking_id=?", id)
	if errors.Is(e, ErrNotFound) {
		return pointer{}, nil
	}
	return p, e
}

func pageInUse(t TrackingID, p pointer) string {
	if t.Page != "" || p.Deleted {
		return t.Page
	}
	return p.Destination
}

func trackingID(ctx context.Context, tx *sql.Tx, id string) (TrackingID, error) {
	return one[TrackingID](ctx, tx, "SELECT * FROM tracking_ids WHERE id=?", id)
}

func trackingRow(ctx context.Context, tx *sql.Tx, id string) (TrackingRow, error) {
	t, e := trackingID(ctx, tx, id)
	if e != nil {
		return TrackingRow{}, e
	}
	p, e := pointing(ctx, tx, id)
	if e != nil {
		return TrackingRow{}, e
	}
	r := TrackingRow{TrackingID: t, Campaign: p.Campaign, Piece: p.Piece, Channel: p.Channel, CampaignDeleted: p.Deleted}
	if r.Page, e = pageState(ctx, tx, pageInUse(t, p)); e != nil {
		return TrackingRow{}, e
	}
	var first, last sql.NullString
	if e = tx.QueryRowContext(ctx, "SELECT count(*),min(at),max(at) FROM visits WHERE tracking_id=?", id).Scan(&r.Visits, &first, &last); e != nil {
		return TrackingRow{}, e
	}
	r.First, _ = time.Parse(time.RFC3339, first.String)
	r.Last, _ = time.Parse(time.RFC3339, last.String)
	e = tx.QueryRowContext(ctx, "SELECT count(*),count(nullif(cancelled,'')) FROM calls WHERE tracking_id=?", id).Scan(&r.Calls, &r.Cancelled)
	return r, e
}

func validTracking(candidate, label string) bool {
	return (candidate != "" || label != "") && (candidate == "" || ValidCandidateID(candidate)) && (label == "" || ValidText(label))
}

// CreateTrackingIDs records one tracking id for each input, all or none.
func (s *Store) CreateTrackingIDs(ctx context.Context, in []TrackingInput, userID, userEmail string) ([]TrackingRow, error) {
	return result(ctx, s, true, func(tx *sql.Tx) ([]TrackingRow, error) {
		if userID == "" {
			return nil, ErrUnreachable
		}
		if len(in) == 0 || len(in) > MaxCreate {
			return nil, ErrInvalid
		}
		for _, v := range in {
			if !validTracking(v.Candidate, v.Label) {
				return nil, ErrInvalid
			}
		}
		at := s.stamp()
		out := make([]TrackingRow, 0, len(in))
		for _, v := range in {
			t := TrackingID{Candidate: v.Candidate, Label: v.Label, Page: v.Page, Created: at, CreatedUserID: userID, CreatedUserEmail: userEmail}
			var e error
			if t.Code, e = s.mintCode(ctx, tx); e != nil {
				return nil, e
			}
			if t.ID, e = s.mintTrackingID(ctx, tx); e != nil {
				return nil, e
			}
			if e = insertTrackingID(ctx, tx, t); e != nil {
				return nil, e
			}
			if e = usePage(ctx, tx, t.Page); e != nil {
				return nil, e
			}
			r, e := trackingRow(ctx, tx, t.ID)
			if e != nil {
				return nil, e
			}
			out = append(out, r)
		}
		return out, nil
	})
}

// GetTrackingID reads a tracking id's row, whatever became of its piece.
func (s *Store) GetTrackingID(ctx context.Context, id string) (TrackingRow, error) {
	return result(ctx, s, false, func(tx *sql.Tx) (TrackingRow, error) { return trackingRow(ctx, tx, id) })
}

// EditTrackingID changes the given fields; the candidate only while nothing was counted for it.
func (s *Store) EditTrackingID(ctx context.Context, in TrackingEdit) (TrackingRow, bool, error) {
	return change(ctx, s, func(tx *sql.Tx) (TrackingRow, bool, error) {
		r, e := trackingRow(ctx, tx, in.ID)
		if e != nil {
			return TrackingRow{}, false, e
		}
		t := r.TrackingID
		for _, p := range []struct{ dst, src *string }{{&t.Candidate, in.Candidate}, {&t.Label, in.Label}, {&t.Page, in.Page}} {
			if p.src != nil {
				*p.dst = *p.src
			}
		}
		if !validTracking(t.Candidate, t.Label) {
			return TrackingRow{}, false, ErrInvalid
		}
		if t.Candidate != r.TrackingID.Candidate && (r.Piece != "" || r.Visits > 0 || r.Calls > 0) {
			return TrackingRow{}, false, ErrInvalid
		}
		if t == r.TrackingID {
			return r, false, nil
		}
		if e = exec(ctx, tx, "UPDATE tracking_ids SET candidate=?,label=?,page=? WHERE id=?", t.Candidate, t.Label, t.Page, t.ID); e != nil {
			return TrackingRow{}, false, e
		}
		if e = usePage(ctx, tx, t.Page); e != nil {
			return TrackingRow{}, false, e
		}
		r, e = trackingRow(ctx, tx, t.ID)
		return r, true, e
	})
}

// labelled keeps the ids whose label holds every word; SQLite's lower folds ASCII letters only.
const labelled = "NOT EXISTS(SELECT 1 FROM json_each(?) w WHERE instr(lower(t.label),lower(w.value))=0)"

// The + keeps SQLite from searching all of a campaign's pieces for the one that points at an id.
const ofCampaign = "(?='' OR EXISTS(SELECT 1 FROM pieces p WHERE p.tracking_id=t.id AND +p.campaign=?))"

// TrackingFirst is the indexed SQL statement for this window.
const TrackingFirst = "SELECT t.id,t.created FROM tracking_ids t WHERE " + labelled + " ORDER BY t.created DESC,t.id DESC LIMIT ?"

// TrackingAfter is the indexed SQL statement for this window.
const TrackingAfter = "SELECT t.id,t.created FROM tracking_ids t WHERE (t.created,t.id)<(?,?) AND " + labelled + " ORDER BY t.created DESC,t.id DESC LIMIT ?"

// TrackingCandidateFirst is the indexed SQL statement for this window.
const TrackingCandidateFirst = "SELECT t.id,t.created FROM tracking_ids t WHERE t.candidate=? AND " + ofCampaign + " AND " + labelled + " ORDER BY t.created DESC,t.id DESC LIMIT ?"

// TrackingCandidateAfter is the indexed SQL statement for this window.
const TrackingCandidateAfter = "SELECT t.id,t.created FROM tracking_ids t WHERE t.candidate=? AND (t.created,t.id)<(?,?) AND " + ofCampaign + " AND " + labelled + " ORDER BY t.created DESC,t.id DESC LIMIT ?"

// TrackingCampaignFirst is the indexed SQL statement for this window.
const TrackingCampaignFirst = "SELECT p.tracking_id,p.created FROM pieces p CROSS JOIN tracking_ids t ON t.id=p.tracking_id WHERE p.campaign=? AND " + labelled + " ORDER BY p.created DESC,p.tracking_id DESC LIMIT ?"

// TrackingCampaignAfter is the indexed SQL statement for this window.
const TrackingCampaignAfter = "SELECT p.tracking_id,p.created FROM pieces p CROSS JOIN tracking_ids t ON t.id=p.tracking_id WHERE p.campaign=? AND (p.created,p.tracking_id)<(?,?) AND " + labelled + " ORDER BY p.created DESC,p.tracking_id DESC LIMIT ?"

type trackingKey struct{ id, created string }

func trackingKeys(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]trackingKey, error) {
	rs, e := tx.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rs.Close() }()
	var out []trackingKey
	for rs.Next() {
		var k trackingKey
		if e = rs.Scan(&k.id, &k.created); e != nil {
			return nil, e
		}
		out = append(out, k)
	}
	return out, rs.Err()
}

func candidateKeys(ctx context.Context, tx *sql.Tx, f TrackingFilter, words, created, id string, n int) ([]trackingKey, error) {
	var out []trackingKey
	seen := map[string]bool{}
	for _, c := range f.Candidates {
		if seen[c] {
			continue
		}
		seen[c] = true
		q, args := TrackingCandidateFirst, []any{c, f.Campaign, f.Campaign, words, n}
		if id != "" {
			q, args = TrackingCandidateAfter, []any{c, created, id, f.Campaign, f.Campaign, words, n}
		}
		ks, e := trackingKeys(ctx, tx, q, args...)
		if e != nil {
			return nil, e
		}
		out = append(out, ks...)
		sort.Slice(out, func(i, j int) bool {
			if out[i].created != out[j].created {
				return out[i].created > out[j].created
			}
			return out[i].id > out[j].id
		})
		out = out[:min(n, len(out))]
	}
	return out, nil
}

// ListTrackingIDs reads a window of the matching ids, newest first.
func (s *Store) ListTrackingIDs(ctx context.Context, f TrackingFilter, created, id string, n int) ([]TrackingRow, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]TrackingRow, error) {
		if n < 1 {
			return nil, ErrUnreachable
		}
		if f.Campaign != "" {
			if _, e := one[Campaign](ctx, tx, "SELECT * FROM campaigns WHERE id=?", f.Campaign); e != nil {
				return nil, e
			}
		}
		b, e := json.Marshal(append([]string{}, f.Words...))
		if e != nil {
			return nil, e
		}
		words := string(b)
		var ks []trackingKey
		switch {
		case len(f.Candidates) > 0:
			ks, e = candidateKeys(ctx, tx, f, words, created, id, n)
		case f.Campaign != "" && id != "":
			ks, e = trackingKeys(ctx, tx, TrackingCampaignAfter, f.Campaign, created, id, words, n)
		case f.Campaign != "":
			ks, e = trackingKeys(ctx, tx, TrackingCampaignFirst, f.Campaign, words, n)
		case id != "":
			ks, e = trackingKeys(ctx, tx, TrackingAfter, created, id, words, n)
		default:
			ks, e = trackingKeys(ctx, tx, TrackingFirst, words, n)
		}
		if e != nil {
			return nil, e
		}
		out := make([]TrackingRow, 0, len(ks))
		for _, k := range ks {
			r, e := trackingRow(ctx, tx, k.id)
			if e != nil {
				return nil, e
			}
			out = append(out, r)
		}
		return out, nil
	})
}

// TrackingVisitsFirst is the indexed SQL statement for this window.
const TrackingVisitsFirst = "SELECT seq FROM visits WHERE tracking_id=? ORDER BY seq DESC LIMIT ?"

// TrackingVisitsAfter is the indexed SQL statement for this window.
const TrackingVisitsAfter = "SELECT seq FROM visits WHERE tracking_id=? AND seq<? ORDER BY seq DESC LIMIT ?"

// ListTrackingVisits reads a tracking id's visits, newest recorded first.
func (s *Store) ListTrackingVisits(ctx context.Context, id string, seq int64, n int) ([]Visit, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]Visit, error) {
		if n < 1 {
			return nil, ErrUnreachable
		}
		if _, e := trackingID(ctx, tx, id); e != nil {
			return nil, e
		}
		if seq > 0 {
			return visits(ctx, tx, TrackingVisitsAfter, id, seq, n)
		}
		return visits(ctx, tx, TrackingVisitsFirst, id, n)
	})
}

// LookupCodes reads the tracking ids of the codes that have one, each once.
func (s *Store) LookupCodes(ctx context.Context, codes []string) ([]TrackingID, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]TrackingID, error) {
		if len(codes) > MaxLookup {
			return nil, ErrInvalid
		}
		out := []TrackingID{}
		seen := map[string]bool{}
		for _, code := range codes {
			if seen[code] {
				continue
			}
			seen[code] = true
			t, e := one[TrackingID](ctx, tx, "SELECT * FROM tracking_ids WHERE code=?", code)
			if errors.Is(e, ErrNotFound) {
				continue
			}
			if e != nil {
				return nil, e
			}
			out = append(out, t)
		}
		return out, nil
	})
}

// MarkTrackingOpened is MarkOpened for the tracking ids no piece points at.
func (s *Store) MarkTrackingOpened(ctx context.Context, after string, n int) (string, []TrackingOpened, error) {
	type page struct {
		last   string
		opened []TrackingOpened
	}
	v, e := result(ctx, s, true, func(tx *sql.Tx) (page, error) {
		if n < 1 {
			return page{}, ErrUnreachable
		}
		ids, e := keys(ctx, tx, "SELECT id FROM tracking_ids WHERE id>? ORDER BY id LIMIT ?", after, n)
		if e != nil {
			return page{}, e
		}
		out := page{opened: []TrackingOpened{}}
		if len(ids) == n {
			out.last = ids[n-1]
		}
		at := s.stamp()
		for _, id := range ids {
			marked, e := wrote(ctx, tx, "UPDATE tracking_ids SET opened_emitted=? WHERE id=? AND candidate<>'' AND "+due+" AND NOT EXISTS(SELECT 1 FROM pieces WHERE tracking_id=tracking_ids.id) AND EXISTS(SELECT 1 FROM visits WHERE tracking_id=tracking_ids.id)", rfc(at), id, rfc(at.Add(-RetellAfter)))
			if e != nil {
				return page{}, e
			}
			if !marked {
				continue
			}
			t, e := trackingID(ctx, tx, id)
			if e != nil {
				return page{}, e
			}
			first, _, e := firstTrackingVisit(ctx, tx, id)
			if e != nil {
				return page{}, e
			}
			out.opened = append(out.opened, TrackingOpened{id, t.Candidate, first})
		}
		return out, nil
	})
	return v.last, v.opened, e
}

// MemberTold records that the bus has taken a member's first visit.
func (s *Store) MemberTold(ctx context.Context, k MemberKey) error {
	return s.run(ctx, true, func(tx *sql.Tx) error {
		return exec(ctx, tx, "UPDATE members SET opened_told=? WHERE campaign=? AND candidate=? AND opened_told=''", rfc(s.stamp()), k.Campaign, k.Candidate)
	})
}

// TrackingTold records that the bus has taken a tracking id's first visit.
func (s *Store) TrackingTold(ctx context.Context, id string) error {
	return s.run(ctx, true, func(tx *sql.Tx) error {
		return exec(ctx, tx, "UPDATE tracking_ids SET opened_told=? WHERE id=? AND opened_told=''", rfc(s.stamp()), id)
	})
}
