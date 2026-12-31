package store

import (
	"context"
	"database/sql"
	"time"
)

// Materials reads material references in their original addition order.
func (s *Store) Materials(ctx context.Context, c string) ([]Material, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]Material, error) {
		if _, e := campaign(ctx, tx, c); e != nil {
			return nil, e
		}
		return query[Material](ctx, tx, "SELECT * FROM materials WHERE campaign=? ORDER BY seq", c)
	})
}

// AddMaterial adds a material reference or updates its label and artifact in place.
func (s *Store) AddMaterial(ctx context.Context, m Material) (Material, bool, error) {
	return change(ctx, s, func(tx *sql.Tx) (Material, bool, error) {
		if m.AddedUserID == "" || m.Artifact == "" {
			return Material{}, false, ErrUnreachable
		}
		if m.Path == "" || !ValidText(m.Label) {
			return Material{}, false, ErrInvalid
		}
		if _, e := campaign(ctx, tx, m.Campaign); e != nil {
			return Material{}, false, e
		}
		rs, e := query[Material](ctx, tx, "SELECT * FROM materials WHERE campaign=? AND path=?", m.Campaign, m.Path)
		if e != nil {
			return Material{}, false, e
		}
		if len(rs) > 0 {
			old := rs[0]
			if old.Label == m.Label && old.Artifact == m.Artifact {
				return old, false, nil
			}
			old.Label = m.Label
			old.Artifact = m.Artifact
			e = exec(ctx, tx, "UPDATE materials SET label=?,artifact=? WHERE campaign=? AND path=?", m.Label, m.Artifact, m.Campaign, m.Path)
			return old, true, e
		}
		m.Added = s.stamp()
		e = exec(ctx, tx, "INSERT INTO materials(campaign,path,label,artifact,added,added_user_id,added_user_email)VALUES(?,?,?,?,?,?,?)", m.Campaign, m.Path, m.Label, m.Artifact, text(m.Added), m.AddedUserID, m.AddedUserEmail)
		return m, true, e
	})
}

// RemoveMaterial removes a material reference if present.
func (s *Store) RemoveMaterial(ctx context.Context, c, path string) (Material, bool, error) {
	return change(ctx, s, func(tx *sql.Tx) (Material, bool, error) {
		if _, e := campaign(ctx, tx, c); e != nil {
			return Material{}, false, e
		}
		rs, e := query[Material](ctx, tx, "SELECT * FROM materials WHERE campaign=? AND path=?", c, path)
		if e != nil {
			return Material{}, false, e
		}
		if len(rs) == 0 {
			return Material{}, false, nil
		}
		e = exec(ctx, tx, "DELETE FROM materials WHERE campaign=? AND path=?", c, path)
		return rs[0], true, e
	})
}

// Visit records a visit of the tracking id whose code is given and reads its page in use.
func (s *Store) Visit(ctx context.Context, token string, in VisitInput) (Visited, error) {
	// A code never changes, so an unknown one is answered without taking the writer.
	if e := s.run(ctx, false, func(tx *sql.Tx) error {
		_, e := one[TrackingID](ctx, tx, "SELECT * FROM tracking_ids WHERE code=?", token)
		return e
	}); e != nil {
		return Visited{}, e
	}
	return result(ctx, s, true, func(tx *sql.Tx) (Visited, error) {
		t, e := one[TrackingID](ctx, tx, "SELECT * FROM tracking_ids WHERE code=?", token)
		if e != nil {
			return Visited{}, e
		}
		p, e := pointing(ctx, tx, t.ID)
		if e != nil {
			return Visited{}, e
		}
		at := rfc(s.stamp())
		if e = exec(ctx, tx, "INSERT INTO visits(piece,tracking_id,at,user_agent,referrer,address,page)VALUES(?,?,?,?,?,?,?)", p.Piece, t.ID, at, in.UserAgent, in.Referrer, in.Address, in.Page); e != nil {
			return Visited{}, e
		}
		// The earliest visit is read only by the one that sets the mark, so that a
		// visit costs the same however many came before it.
		v := Visited{TrackingID: t.ID, Campaign: p.Campaign, Candidate: t.Candidate, Piece: p.Piece}
		if p.Piece != "" {
			v.Opened, e = wrote(ctx, tx, "UPDATE members SET opened_emitted=? WHERE campaign=? AND candidate=? AND opened_emitted=''", at, p.Campaign, p.Candidate)
			if e == nil && v.Opened {
				v.First, _, e = firstVisit(ctx, tx, MemberKey{p.Campaign, p.Candidate})
			}
		} else {
			v.Opened, e = wrote(ctx, tx, "UPDATE tracking_ids SET opened_emitted=? WHERE id=? AND candidate<>'' AND opened_emitted=''", at, t.ID)
			if e == nil && v.Opened {
				v.First, _, e = firstTrackingVisit(ctx, tx, t.ID)
			}
		}
		if e != nil {
			return Visited{}, e
		}
		v.Page, e = pageState(ctx, tx, pageInUse(t, p))
		return v, e
	})
}

func firstVisit(ctx context.Context, tx *sql.Tx, key MemberKey) (time.Time, bool, error) {
	return earliest(ctx, tx, "SELECT min(v.at) FROM pieces p JOIN visits v ON v.piece=p.id WHERE p.campaign=? AND p.candidate=?", key.Campaign, key.Candidate)
}

func firstTrackingVisit(ctx context.Context, tx *sql.Tx, id string) (time.Time, bool, error) {
	return earliest(ctx, tx, "SELECT min(at) FROM visits WHERE tracking_id=?", id)
}

func earliest(ctx context.Context, tx *sql.Tx, q string, args ...any) (time.Time, bool, error) {
	var first sql.NullString
	e := tx.QueryRowContext(ctx, q, args...).Scan(&first)
	if e != nil || !first.Valid {
		return time.Time{}, false, e
	}
	// Earlier releases encoded a visit at the zero clock as empty text.
	if first.String == "" {
		return time.Time{}, true, nil
	}
	at, e := time.Parse(time.RFC3339, first.String)
	return at, true, e
}

// due selects the marks a sweep acts on: untold, and never sent or sent long enough ago.
const due = "(opened_told='' AND (opened_emitted='' OR opened_emitted<=?))"

// MarkOpened examines a page of members and marks those whose open the bus was not told of.
func (s *Store) MarkOpened(ctx context.Context, after MemberKey, n int) (MemberKey, []Opened, error) {
	type page struct {
		last   MemberKey
		opened []Opened
	}
	v, e := result(ctx, s, true, func(tx *sql.Tx) (page, error) {
		if n < 1 {
			return page{}, ErrUnreachable
		}
		members, e := query[MemberKey](ctx, tx, "SELECT campaign,candidate FROM members WHERE (campaign,candidate)>(?,?) ORDER BY campaign,candidate LIMIT ?", after.Campaign, after.Candidate, n)
		if e != nil {
			return page{}, e
		}
		out := page{opened: []Opened{}}
		if len(members) == n {
			out.last = members[len(members)-1]
		}
		at := s.stamp()
		for _, key := range members {
			marked, e := wrote(ctx, tx, "UPDATE members SET opened_emitted=? WHERE campaign=? AND candidate=? AND "+due+" AND EXISTS(SELECT 1 FROM pieces p JOIN visits v ON v.piece=p.id WHERE p.campaign=members.campaign AND p.candidate=members.candidate)", rfc(at), key.Campaign, key.Candidate, rfc(at.Add(-RetellAfter)))
			if e != nil {
				return page{}, e
			}
			if !marked {
				continue
			}
			first, _, e := firstVisit(ctx, tx, key)
			if e != nil {
				return page{}, e
			}
			out.opened = append(out.opened, Opened{key.Campaign, key.Candidate, first})
		}
		return out, nil
	})
	return v.last, v.opened, e
}

// VisitsFirst is the indexed SQL statement for this window.
const VisitsFirst = "SELECT seq FROM visits WHERE piece=? ORDER BY seq DESC LIMIT ?"

// VisitsAfter is the indexed SQL statement for this window.
const VisitsAfter = "SELECT seq FROM visits WHERE piece=? AND seq<? ORDER BY seq DESC LIMIT ?"

// ListVisits reads visits newest recorded first.
func (s *Store) ListVisits(ctx context.Context, id string, seq int64, n int) ([]Visit, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]Visit, error) {
		if n < 1 {
			return nil, ErrUnreachable
		}
		if _, e := piece(ctx, tx, id); e != nil {
			return nil, e
		}
		if seq > 0 {
			return visits(ctx, tx, VisitsAfter, id, seq, n)
		}
		return visits(ctx, tx, VisitsFirst, id, n)
	})
}

// visits reads the visits whose sequence numbers a window statement answers.
func visits(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]Visit, error) {
	return each(ctx, tx, func(key string) (Visit, error) {
		return one[Visit](ctx, tx, "SELECT * FROM visits WHERE seq=?", key)
	}, q, args...)
}
