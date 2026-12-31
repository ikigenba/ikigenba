package store_test

import (
	"bytes"
	"database/sql"
	"encoding/base32"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	campaigns "github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

var migrationFiles = []string{"0001_campaigns.sql", "0002_prospect_lists.sql", "0003_opened.sql", "0004_tracking_ids.sql", "0005_unsubscribed.sql", "0006_visit_page.sql"}

func migration(t *testing.T, name string) string {
	t.Helper()
	b, e := fs.ReadFile(campaigns.Migrations(), name)
	return string(must(t, b, e))
}

// R-61IC-YDDX
func TestMigrationFiles(t *testing.T) {
	entries, e := fs.ReadDir(campaigns.Migrations(), ".")
	names := []string{}
	for _, entry := range must(t, entries, e) {
		names = append(names, entry.Name())
	}
	eq(t, names, migrationFiles)
	eq(t, migration(t, migrationFiles[0]), `CREATE TABLE campaigns (id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL, channels TEXT NOT NULL, destination TEXT NOT NULL, created TEXT NOT NULL, created_user_id TEXT NOT NULL, created_user_email TEXT NOT NULL, deleted INTEGER NOT NULL DEFAULT 0);
CREATE INDEX campaigns_window ON campaigns(deleted,created,id);
CREATE TABLE members (campaign TEXT NOT NULL, candidate TEXT NOT NULL, cohort TEXT NOT NULL, added TEXT NOT NULL, added_user_id TEXT NOT NULL, added_user_email TEXT NOT NULL, rejected INTEGER NOT NULL DEFAULT 0, rejected_user_id TEXT NOT NULL DEFAULT '', rejected_user_email TEXT NOT NULL DEFAULT '', rejected_at TEXT NOT NULL DEFAULT '', why TEXT NOT NULL DEFAULT '', PRIMARY KEY (campaign,candidate)) WITHOUT ROWID;
CREATE INDEX members_window ON members(campaign,added,candidate);
CREATE TABLE pieces (id TEXT PRIMARY KEY, campaign TEXT NOT NULL, candidate TEXT NOT NULL, channel TEXT NOT NULL, state TEXT NOT NULL, token TEXT NOT NULL, created TEXT NOT NULL, delivered TEXT NOT NULL DEFAULT '', delivered_user_id TEXT NOT NULL DEFAULT '', delivered_user_email TEXT NOT NULL DEFAULT '', how TEXT NOT NULL DEFAULT '', dropped TEXT NOT NULL DEFAULT '', dropped_user_id TEXT NOT NULL DEFAULT '', dropped_user_email TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX pieces_token ON pieces(token);
CREATE UNIQUE INDEX pieces_member ON pieces(campaign,candidate,channel);
CREATE INDEX pieces_merge ON pieces(campaign,channel,created,candidate);
CREATE TABLE materials (seq INTEGER PRIMARY KEY, campaign TEXT NOT NULL, path TEXT NOT NULL, label TEXT NOT NULL, artifact TEXT NOT NULL, added TEXT NOT NULL, added_user_id TEXT NOT NULL, added_user_email TEXT NOT NULL);
CREATE UNIQUE INDEX materials_path ON materials(campaign,path);
CREATE TABLE visits (seq INTEGER PRIMARY KEY, piece TEXT NOT NULL, at TEXT NOT NULL, user_agent TEXT NOT NULL, referrer TEXT NOT NULL, address TEXT NOT NULL);
CREATE INDEX visits_window ON visits(piece,seq);
`)
}

// R-35MC-QPOT
func TestProspectListMigrationBytes(t *testing.T) {
	eq(t, migration(t, migrationFiles[1]), "ALTER TABLE members ADD COLUMN prospect_list TEXT NOT NULL DEFAULT '';\nUPDATE members SET prospect_list = 'pl_'||substr(cohort,5) WHERE substr(cohort,1,4) = 'coh_';\n")
}

// R-0KM1-0FS6
func TestOpenedMigrationBytes(t *testing.T) {
	eq(t, migration(t, migrationFiles[2]), "ALTER TABLE members ADD COLUMN opened_emitted TEXT NOT NULL DEFAULT '';\n")
}

// R-ZE1T-Q530
func TestTrackingMigrationBytes(t *testing.T) {
	letter := "||substr('abcdefghijklmnopqrstuvwxyz234567',1+(random()&31),1)"
	eq(t, migration(t, migrationFiles[3]), `CREATE TABLE tracking_ids (id TEXT PRIMARY KEY, code TEXT NOT NULL, candidate TEXT NOT NULL DEFAULT '', label TEXT NOT NULL DEFAULT '', page TEXT NOT NULL DEFAULT '', created TEXT NOT NULL, created_user_id TEXT NOT NULL, created_user_email TEXT NOT NULL, opened_emitted TEXT NOT NULL DEFAULT '', opened_told TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX tracking_ids_code ON tracking_ids(code);
CREATE INDEX tracking_ids_window ON tracking_ids(created,id);
CREATE INDEX tracking_ids_candidate ON tracking_ids(candidate,created,id);
CREATE INDEX tracking_ids_page ON tracking_ids(page) WHERE page <> '';
ALTER TABLE pieces ADD COLUMN tracking_id TEXT NOT NULL DEFAULT '';
ALTER TABLE visits ADD COLUMN tracking_id TEXT NOT NULL DEFAULT '';
ALTER TABLE members ADD COLUMN opened_told TEXT NOT NULL DEFAULT '';
UPDATE pieces SET token = `+strings.TrimPrefix(strings.Repeat(letter, 26), "||")+`;
INSERT INTO tracking_ids (id,code,candidate,created,created_user_id,created_user_email) SELECT 'trk_'||lower(hex(randomblob(8))),p.token,p.candidate,p.created,m.added_user_id,m.added_user_email FROM pieces p JOIN members m ON m.campaign=p.campaign AND m.candidate=p.candidate;
UPDATE pieces SET tracking_id = (SELECT id FROM tracking_ids WHERE code = pieces.token);
UPDATE visits SET tracking_id = coalesce((SELECT tracking_id FROM pieces WHERE id = visits.piece),'');
CREATE INDEX pieces_campaign_ids ON pieces(campaign,created,tracking_id);
CREATE INDEX pieces_tracking ON pieces(tracking_id);
CREATE INDEX visits_tracking ON visits(tracking_id,seq);
CREATE TABLE calls (call TEXT PRIMARY KEY, tracking_id TEXT NOT NULL, start TEXT NOT NULL, confirmed TEXT NOT NULL, cancelled TEXT NOT NULL DEFAULT '');
CREATE INDEX calls_tracking ON calls(tracking_id,confirmed,call);
CREATE TABLE pages (url TEXT PRIMARY KEY, failures INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '', checked TEXT NOT NULL DEFAULT '', next_check TEXT NOT NULL DEFAULT '');
CREATE INDEX pages_due ON pages(next_check,url);
INSERT INTO pages (url) SELECT DISTINCT destination FROM campaigns WHERE deleted = 0;
CREATE INDEX campaigns_page ON campaigns(destination,deleted);
CREATE TABLE unknown_codes (code TEXT PRIMARY KEY, cut INTEGER NOT NULL DEFAULT 0, first TEXT NOT NULL, last TEXT NOT NULL, count INTEGER NOT NULL DEFAULT 1, user_agent TEXT NOT NULL, referrer TEXT NOT NULL, address TEXT NOT NULL);
CREATE INDEX unknown_codes_window ON unknown_codes(last,code);
CREATE INDEX unknown_codes_evict ON unknown_codes((count > 1),last,code);
`)
}

// R-JOJU-TK3O
func TestUnsubscribedMigrationBytes(t *testing.T) {
	eq(t, migration(t, migrationFiles[4]), "CREATE TABLE unsubscribed (address TEXT PRIMARY KEY, added TEXT NOT NULL);\nCREATE INDEX unsubscribed_window ON unsubscribed(added,address);\n")
}

// R-62Q9-C54M
func TestVisitPageMigrationBytes(t *testing.T) {
	eq(t, migration(t, migrationFiles[5]), "ALTER TABLE visits ADD COLUMN page TEXT NOT NULL DEFAULT '';\n")
}

func tokenOf(b byte) string { return tokenFrom(bytes.Repeat([]byte{b}, 16)) }

func tokenFrom(b []byte) string {
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// past writes records as an earlier release does, with that release's own
// statements, and keeps what a store should answer for them. Its release is
// the number of migrations that release carried.
type past struct {
	t          *testing.T
	tx         *sql.Tx
	release    int
	rolledBack bool
	now        time.Time
	base       int
	made       int
	campaigns  []store.Campaign
	rows       map[string][]*store.MemberRow
	materials  map[string][]store.Material
	visits     map[string][]store.Visit
}

func (p *past) exec(q string, args ...any) sql.Result {
	p.t.Helper()
	r, e := p.tx.ExecContext(ctx, q, args...)
	return must(p.t, r, e)
}

func (p *past) id(prefix string) string {
	p.made++
	return fmt.Sprintf("%s%016x", prefix, p.base+p.made)
}

func (p *past) campaign(destination string, channels ...string) store.Campaign {
	p.t.Helper()
	c := store.Campaign{ID: p.id("camp_"), Name: "earlier", Description: "as it was", Channels: channels, Destination: destination, Created: p.now, CreatedUserID: "creator", CreatedUserEmail: "creator@example.invalid"}
	p.exec("INSERT INTO campaigns(id,name,description,channels,destination,created,created_user_id,created_user_email) VALUES(?,?,?,?,?,?,?,?)", c.ID, c.Name, c.Description, strings.Join(c.Channels, ","), c.Destination, legacyTime(c.Created), c.CreatedUserID, c.CreatedUserEmail)
	p.campaigns = append(p.campaigns, c)
	p.rows[c.ID] = nil
	p.materials[c.ID] = []store.Material{}
	return c
}

// member adds a member from the list whose digits are given, or from none.
func (p *past) member(c store.Campaign, i int, digits string) *store.MemberRow {
	p.t.Helper()
	m := store.Member{Campaign: c.ID, Candidate: fmt.Sprintf("cand_%016x", i), Added: p.now, AddedUserID: "adder", AddedUserEmail: "adder@example.invalid"}
	old := ""
	if digits != "" {
		m.ProspectList, old = "pl_"+digits, "coh_"+digits
	}
	if p.release == 1 {
		p.exec("INSERT INTO members(campaign,candidate,cohort,added,added_user_id,added_user_email)VALUES(?,?,?,?,?,?)", m.Campaign, m.Candidate, old, legacyTime(m.Added), m.AddedUserID, m.AddedUserEmail)
		if p.rolledBack {
			m.ProspectList = ""
		}
	} else {
		p.exec("INSERT INTO members(campaign,candidate,cohort,prospect_list,added,added_user_id,added_user_email)VALUES(?,?,'',?,?,?,?)", m.Campaign, m.Candidate, m.ProspectList, legacyTime(m.Added), m.AddedUserID, m.AddedUserEmail)
	}
	r := &store.MemberRow{Member: m, Pieces: []store.PieceRow{}}
	for _, ch := range c.Channels {
		piece := store.Piece{ID: p.id("piece_"), Campaign: c.ID, Candidate: m.Candidate, Channel: ch, State: store.StatePlanned, Created: p.now}
		piece.Token = tokenFrom([]byte(piece.ID)[6:])
		p.exec("INSERT INTO pieces(id,campaign,candidate,channel,state,token,created)VALUES(?,?,?,?,?,?,?)", piece.ID, c.ID, m.Candidate, ch, store.StatePlanned, piece.Token, legacyTime(m.Added))
		r.Pieces = append(r.Pieces, store.PieceRow{Piece: piece})
		p.visits[piece.ID] = []store.Visit{}
	}
	p.rows[c.ID] = append(p.rows[c.ID], r)
	return r
}

func (p *past) deliver(r *store.MemberRow, i int) {
	p.t.Helper()
	v := &r.Pieces[i].Piece
	v.State, v.Delivered, v.DeliveredUserID, v.DeliveredUserEmail, v.How = store.StateDelivered, p.now, "deliverer", "deliverer@example.invalid", store.HowHand
	p.exec("UPDATE pieces SET state=?,delivered=?,delivered_user_id=?,delivered_user_email=?,how=? WHERE id=?", v.State, legacyTime(v.Delivered), v.DeliveredUserID, v.DeliveredUserEmail, v.How, v.ID)
}

func (p *past) drop(r *store.MemberRow, i int) {
	p.t.Helper()
	v := &r.Pieces[i].Piece
	v.State, v.Dropped, v.DroppedUserID, v.DroppedUserEmail = store.StateDropped, p.now, "dropper", "dropper@example.invalid"
	p.exec("UPDATE pieces SET state=?,dropped=?,dropped_user_id=?,dropped_user_email=? WHERE id=?", v.State, legacyTime(v.Dropped), v.DroppedUserID, v.DroppedUserEmail, v.ID)
}

func (p *past) reject(r *store.MemberRow) {
	p.t.Helper()
	m := &r.Member
	m.Rejected, m.RejectedAt, m.RejectedUserID, m.RejectedUserEmail, m.Why = true, p.now, "rejecter", "rejecter@example.invalid", "old reason"
	p.exec("UPDATE members SET rejected=1,rejected_at=?,rejected_user_id=?,rejected_user_email=?,why=? WHERE campaign=? AND candidate=?", legacyTime(m.RejectedAt), m.RejectedUserID, m.RejectedUserEmail, m.Why, m.Campaign, m.Candidate)
}

func (p *past) material(c store.Campaign, path string) {
	p.t.Helper()
	m := store.Material{Campaign: c.ID, Path: path, Label: "label", Artifact: "artifact", Added: p.now, AddedUserID: "adder", AddedUserEmail: "adder@example.invalid"}
	p.exec("INSERT INTO materials(campaign,path,label,artifact,added,added_user_id,added_user_email)VALUES(?,?,?,?,?,?,?)", m.Campaign, m.Path, m.Label, m.Artifact, legacyTime(m.Added), m.AddedUserID, m.AddedUserEmail)
	p.materials[c.ID] = append(p.materials[c.ID], m)
}

func (p *past) visit(piece store.Piece, at time.Time) store.Visit {
	p.t.Helper()
	v := store.Visit{Piece: piece.ID, At: at, UserAgent: "old agent", Referrer: "old referrer", Address: "198.51.100.7"}
	r := p.exec("INSERT INTO visits(piece,at,user_agent,referrer,address)VALUES(?,?,?,?,?)", v.Piece, legacyTime(v.At), v.UserAgent, v.Referrer, v.Address)
	seq, e := r.LastInsertId()
	v.Seq = must(p.t, seq, e)
	if p.release >= 3 {
		p.exec("UPDATE members SET opened_emitted=? WHERE campaign=? AND candidate=? AND opened_emitted=''", legacyTime(at), piece.Campaign, piece.Candidate)
	}
	p.visits[piece.ID] = append([]store.Visit{v}, p.visits[piece.ID]...)
	return v
}

func (p *past) remove(c store.Campaign) {
	p.t.Helper()
	p.exec("UPDATE campaigns SET deleted=1 WHERE id=?", c.ID)
	for i := range p.campaigns {
		if p.campaigns[i].ID == c.ID {
			p.campaigns[i].Deleted = true
		}
	}
}

func opens(vs []store.Visit) store.PieceEngagement {
	g := store.PieceEngagement{Opens: len(vs)}
	for i, v := range vs {
		if i == 0 || v.At.Before(g.First) {
			g.First = v.At
		}
		if i == 0 || v.At.After(g.Last) {
			g.Last = v.At
		}
	}
	return g
}

// engage works out a member's engagement and its pieces' from the visits.
func (p *past) engage(r *store.MemberRow) {
	all := []store.Visit{}
	for i := range r.Pieces {
		vs := p.visits[r.Pieces[i].Piece.ID]
		r.Pieces[i].Engagement = opens(vs)
		all = append(all, vs...)
	}
	g := opens(all)
	r.Engagement = store.MemberEngagement{Opened: g.Opens > 0, Opens: g.Opens, First: g.First, Last: g.Last}
}

// opened is what a walk answers once every visited member is due.
func (p *past) opened() []store.Opened {
	out := []store.Opened{}
	for _, c := range p.campaigns {
		for _, r := range p.rows[c.ID] {
			p.engage(r)
			if r.Engagement.Opened {
				out = append(out, store.Opened{Campaign: c.ID, Candidate: r.Member.Candidate, First: r.Engagement.First})
			}
		}
	}
	return out
}

// write runs one write of the earlier release over the fixture's database.
func (p *past) write(f *fixture, fn func()) {
	p.t.Helper()
	if e := f.d.Write(ctx, func(tx *sql.Tx) error { p.tx = tx; fn(); return nil }); e != nil {
		p.t.Fatal(e)
	}
}

func newPast(t *testing.T, release, base int, now time.Time) *past {
	return &past{t: t, release: release, base: base, now: now, rows: map[string][]*store.MemberRow{}, materials: map[string][]store.Material{}, visits: map[string][]store.Visit{}}
}

// upgrade has an earlier release make a database, then opens it with every migration.
func upgrade(t *testing.T, release int, fn func(*past)) (*fixture, *past) {
	t.Helper()
	f := newFixture(t)
	if e := f.d.Close(); e != nil {
		t.Fatal(e)
	}
	f.path = filepath.Join(t.TempDir(), "earlier.db")
	files := fstest.MapFS{}
	for _, name := range migrationFiles[:release] {
		files[name] = &fstest.MapFile{Data: []byte(migration(t, name))}
	}
	d, e := db.Open(ctx, db.Config{Path: f.path, Migrations: files, Now: func() time.Time { return f.now }, Service: "campaigns", Stderr: io.Discard})
	f.d = must(t, d, e)
	p := newPast(t, release, 0, stamp(f))
	p.write(f, func() { fn(p) })
	f.reopen()
	return f, p
}

// like fills a database shaped as the live one is: a campaign of 30 members on
// two channels, 12 of them visited, a smaller one, and a deleted one.
func (p *past) like() {
	both := p.campaign("https://earlier.invalid/both", "mail", "email")
	single := p.campaign("https://earlier.invalid/single", "email")
	deleted := p.campaign("https://earlier.invalid/deleted", "mail", "email")
	p.material(both, "letters/first")
	p.material(both, "letters/second")
	for i := range 30 {
		r := p.member(both, i, "5a5a5a5a5a5a5a5a")
		if i%3 == 0 {
			p.deliver(r, 0)
		}
		if i%5 == 1 {
			p.drop(r, 1)
		}
		if i < 12 {
			p.visit(r.Pieces[0].Piece, p.now.Add(-time.Duration(i+2)*time.Hour))
			if i%2 == 0 {
				p.visit(r.Pieces[1].Piece, p.now.Add(-time.Duration(40-i)*time.Hour))
				p.visit(r.Pieces[1].Piece, p.now.Add(-time.Hour))
			}
		}
		if i == 5 || i == 20 {
			p.reject(r)
		}
	}
	p.deliver(p.member(single, 1, ""), 0)
	p.member(single, 2, "6b6b6b6b6b6b6b6b")
	p.visit(p.member(deleted, 1, "5a5a5a5a5a5a5a5a").Pieces[0].Piece, p.now.Add(-5*time.Hour))
	p.remove(deleted)
}

// matches checks that the store answers every live record as the earlier release
// wrote it, taking the pieces' and visits' tracking ids and tokens from the model.
func (p *past) matches(f *fixture) {
	t := p.t
	t.Helper()
	for _, c := range p.campaigns {
		if c.Deleted {
			_, e := f.s.GetCampaign(ctx, c.ID)
			errIs(t, e, store.ErrNotFound)
			continue
		}
		got, e := f.s.GetCampaign(ctx, c.ID)
		eq(t, must(t, got, e), c)
		materials, e := f.s.Materials(ctx, c.ID)
		eq(t, must(t, materials, e), p.materials[c.ID])
		want, reversed := []store.MemberRow{}, []store.MemberRow{}
		counts := store.Counts{Members: len(p.rows[c.ID])}
		merge := map[string][]store.MergeRow{}
		for _, r := range p.rows[c.ID] {
			p.engage(r)
			want = append(want, *r)
			reversed = append([]store.MemberRow{*r}, reversed...)
			if r.Engagement.Opened {
				counts.Opened++
			}
			row, e := f.s.GetMember(ctx, c.ID, r.Member.Candidate)
			eq(t, must(t, row, e), *r)
			for _, v := range r.Pieces {
				if v.Piece.State == store.StateDelivered {
					counts.Delivered++
				}
				merge[v.Piece.Channel] = append(merge[v.Piece.Channel], store.MergeRow{Piece: v.Piece, Rejected: r.Member.Rejected})
				piece, e := f.s.GetPiece(ctx, v.Piece.ID)
				eq(t, must(t, piece, e), v)
				visits, e := f.s.ListVisits(ctx, v.Piece.ID, 0, 100)
				eq(t, must(t, visits, e), p.visits[v.Piece.ID])
			}
		}
		n, e := f.s.Counts(ctx, c.ID)
		eq(t, must(t, n, e), counts)
		rows, e := f.s.ListMembers(ctx, c.ID, "", "", 1000)
		eq(t, must(t, rows, e), want)
		rows, e = f.s.ListMembersReversed(ctx, c.ID, "", "", 1000)
		eq(t, must(t, rows, e), reversed)
		for _, ch := range c.Channels {
			list, e := f.s.MergeList(ctx, c.ID, ch, true, "", "", 1000)
			eq(t, must(t, list, e), merge[ch])
		}
	}
}

// identified checks that every piece has a tracking id of its own holding what
// it should, and puts the ids and tokens in the model; token checks the change.
func (p *past) identified(f *fixture, token func(old, now string)) []string {
	t := p.t
	t.Helper()
	codes := []string{}
	seen := map[string]bool{}
	for _, c := range p.campaigns {
		rows, e := f.s.ListTrackingIDs(ctx, store.TrackingFilter{Campaign: c.ID}, "", "", 1000)
		byPiece := map[string]store.TrackingRow{}
		for _, r := range must(t, rows, e) {
			byPiece[r.Piece] = r
		}
		eq(t, len(byPiece), len(rows))
		eq(t, len(rows), len(p.rows[c.ID])*len(c.Channels))
		for _, r := range p.rows[c.ID] {
			for i := range r.Pieces {
				v := &r.Pieces[i].Piece
				got := byPiece[v.ID]
				id := got.TrackingID
				if !store.ValidTrackingID(id.ID) || !store.ValidToken(id.Code) || seen[id.ID] || seen[id.Code] {
					t.Fatalf("tracking id %+v", id)
				}
				seen[id.ID], seen[id.Code] = true, true
				token(v.Token, id.Code)
				codes = append(codes, id.Code)
				v.Token, v.TrackingID = id.Code, id.ID
				g := opens(p.visits[v.ID])
				want := store.TrackingRow{
					TrackingID: store.TrackingID{ID: id.ID, Code: id.Code, Candidate: r.Member.Candidate, Created: v.Created, CreatedUserID: r.Member.AddedUserID, CreatedUserEmail: r.Member.AddedUserEmail},
					Campaign:   c.ID, Piece: v.ID, Channel: v.Channel, CampaignDeleted: c.Deleted,
					Visits: g.Opens, First: g.First, Last: g.Last,
				}
				if !c.Deleted {
					want.Page.URL = c.Destination
				}
				eq(t, got, want)
				for j := range p.visits[v.ID] {
					p.visits[v.ID][j].TrackingID = id.ID
				}
				visits, e := f.s.ListTrackingVisits(ctx, id.ID, 0, 100)
				eq(t, must(t, visits, e), p.visits[v.ID])
			}
		}
	}
	return codes
}

// renewed checks a token the migration replaced.
func (p *past) renewed(f *fixture) func(old, now string) {
	return func(old, now string) {
		p.t.Helper()
		if old == now {
			p.t.Fatal("token kept")
		}
		v, e := f.s.Visit(ctx, old, store.VisitInput{})
		errIs(p.t, e, store.ErrNotFound)
		eq(p.t, v, store.Visited{})
	}
}

// R-VLH2-VU18 R-VMOZ-9LRX R-ZF9Q-3WTP
func TestUpgradeFromEachRelease(t *testing.T) {
	for release := 1; release <= 3; release++ {
		t.Run(migrationFiles[release-1], func(t *testing.T) {
			f, p := upgrade(t, release, (*past).like)
			eq(t, len(p.identified(f, p.renewed(f))), 64)
			p.matches(f)
			counts, e := f.s.Counts(ctx, p.campaigns[0].ID)
			eq(t, must(t, counts, e), store.Counts{Members: 30, Delivered: 10, Opened: 12})
			// The third release marked its members; its marks are not carried over as told.
			f.now = f.now.Add(store.RetellAfter)
			want := p.opened()
			eq(t, len(want), 13)
			eq(t, walkOpened(t, f.s, 7), want)
			eq(t, walkOpened(t, f.s, 7), []store.Opened{})
			for _, c := range p.campaigns {
				for _, r := range p.rows[c.ID] {
					for _, v := range r.Pieces {
						marked := r.Engagement.Opened || v.Piece.ID != r.Pieces[0].Piece.ID
						got, e := f.s.Visit(ctx, v.Piece.Token, store.VisitInput{})
						eq(t, must(t, got, e).Opened, !marked)
						eq(t, []string{got.TrackingID, got.Campaign, got.Candidate, got.Piece}, []string{v.Piece.TrackingID, c.ID, r.Member.Candidate, v.Piece.ID})
					}
				}
			}
		})
	}
}

// R-VMOZ-9LRX
func TestUpgradeLeavesMembersUnmarked(t *testing.T) {
	f, p := upgrade(t, 2, (*past).like)
	want := p.opened()
	eq(t, len(want), 13)
	eq(t, walkOpened(t, f.s, 4), want)
}

// R-ZF9Q-3WTP
func TestUpgradeDrawsEveryCodeApart(t *testing.T) {
	f, p := upgrade(t, 3, func(p *past) {
		c := p.campaign("https://earlier.invalid/many", "mail", "email")
		for i := range 300 {
			r := p.member(c, i, "")
			if i%2 == 0 {
				p.deliver(r, i%4/2)
			}
			if i%7 == 0 {
				p.visit(r.Pieces[0].Piece, p.now)
			}
		}
	})
	codes := p.identified(f, p.renewed(f))
	eq(t, len(codes), 600)
	places := map[string]bool{}
	for _, code := range codes {
		for i, c := range code {
			places[fmt.Sprint(i, " ", string(c))] = true
		}
	}
	eq(t, len(places), 26*32)
}

// R-ZF9Q-3WTP
func TestUpgradeOfAnEmptyDatabase(t *testing.T) {
	f, _ := upgrade(t, 3, func(*past) {})
	rows, e := f.s.ListCampaigns(ctx, "", "", 10)
	eq(t, must(t, rows, e), []store.CampaignRow{})
	eq(t, f.trackingIDs(), []store.TrackingRow{})
	c := f.campaign()
	eq(t, len(f.member(c, 1, "mail", "email").Pieces), 2)
}

// R-3825-I967 R-VNWV-NDIM R-ZGHM-HOKE
func TestEarlierReleaseWritesOnThisSchema(t *testing.T) {
	for release := 1; release <= 3; release++ {
		t.Run(migrationFiles[release-1], func(t *testing.T) {
			f := newFixture(t)
			c := f.campaign()
			told, untouched := f.member(c, 1, "mail"), f.member(c, 2, "mail")
			v, e := f.s.Visit(ctx, told.Pieces[0].Piece.Token, store.VisitInput{})
			eq(t, must(t, v, e).Opened, true)
			if e := f.s.MemberTold(ctx, store.MemberKey{Campaign: c.ID, Candidate: told.Member.Candidate}); e != nil {
				t.Fatal(e)
			}
			p := newPast(t, release, 0x7000, stamp(f))
			p.rolledBack = true
			p.write(f, func() {
				p.like()
				p.visit(told.Pieces[0].Piece, p.now)
			})
			p.matches(f)
			row, e := f.s.GetMember(ctx, c.ID, untouched.Member.Candidate)
			eq(t, must(t, row, e), untouched)
			// The third release marks for itself, so its members are due only later.
			if release == 3 {
				f.now = f.now.Add(store.RetellAfter)
			}
			got := walkOpened(t, f.s, 5)
			byCampaign := map[string][]store.Opened{}
			for _, o := range got {
				byCampaign[o.Campaign] = append(byCampaign[o.Campaign], o)
			}
			want := map[string][]store.Opened{}
			for _, o := range p.opened() {
				want[o.Campaign] = append(want[o.Campaign], o)
			}
			eq(t, byCampaign, want)
		})
	}
}

// R-ZGHM-HOKE
func TestPreviousReleaseStatementsRun(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 1, "mail", "email")
	piece := m.Pieces[0].Piece
	material := store.Material{Campaign: c.ID, Path: "path", Label: "label", Artifact: "artifact", AddedUserID: "owner"}
	if _, _, e := f.s.AddMaterial(ctx, material); e != nil {
		t.Fatal(e)
	}
	if _, e := f.s.Visit(ctx, piece.Token, store.VisitInput{}); e != nil {
		t.Fatal(e)
	}
	at := legacyTime(stamp(f))
	p := newPast(t, 3, 0x7000, stamp(f))
	p.write(f, func() {
		p.like()
		changes := []struct {
			q    string
			args []any
		}{
			{"UPDATE campaigns SET name=?,description=?,destination=? WHERE id=?", []any{"new", "", "https://changed.invalid/", c.ID}},
			{"UPDATE materials SET label=?,artifact=? WHERE campaign=? AND path=?", []any{"new", "other", c.ID, "path"}},
			{"UPDATE members SET opened_emitted=? WHERE campaign=? AND candidate=? AND opened_emitted<>'' AND EXISTS(SELECT 1 FROM campaigns WHERE id=? AND deleted=0)", []any{at, c.ID, m.Member.Candidate, c.ID}},
		}
		for _, v := range changes {
			n, e := p.exec(v.q, v.args...).RowsAffected()
			eq(t, must(t, n, e), 1)
		}
		one := "SELECT campaign,candidate,prospect_list,added,added_user_id,added_user_email,rejected,rejected_user_id,rejected_user_email,rejected_at,why FROM members WHERE campaign=? AND candidate=?"
		reads := []struct {
			q    string
			args []any
			rows int
		}{
			{"SELECT * FROM campaigns WHERE id=? AND deleted=0", []any{c.ID}, 1},
			{"SELECT id FROM campaigns WHERE deleted=0 ORDER BY created DESC,id DESC LIMIT ?", []any{10}, 3},
			{one, []any{c.ID, m.Member.Candidate}, 1},
			{"SELECT candidate FROM members WHERE campaign=? ORDER BY added,candidate LIMIT ?", []any{c.ID, 10}, 1},
			{"SELECT campaign,candidate FROM members WHERE (campaign,candidate)>(?,?) ORDER BY campaign,candidate LIMIT ?", []any{"", "", 5}, 5},
			{"SELECT p.* FROM pieces p JOIN campaigns c ON c.id=p.campaign WHERE p.id=? AND c.deleted=0", []any{piece.ID}, 1},
			{"SELECT p.* FROM pieces p JOIN campaigns c ON c.id=p.campaign WHERE p.token=? AND c.deleted=0", []any{piece.Token}, 1},
			{"SELECT * FROM pieces WHERE campaign=? AND candidate=? ORDER BY CASE channel WHEN 'mail' THEN 0 ELSE 1 END", []any{c.ID, m.Member.Candidate}, 2},
			{"SELECT p.* FROM pieces p JOIN members m ON m.campaign=p.campaign AND m.candidate=p.candidate WHERE p.campaign=? AND p.channel=? AND p.state='planned' AND m.rejected=0 ORDER BY p.created,p.candidate", []any{c.ID, "mail"}, 1},
			{"SELECT p.id FROM pieces p CROSS JOIN members m ON m.campaign=p.campaign AND m.candidate=p.candidate WHERE p.campaign=? AND p.channel=? AND (?=1 OR (p.state='planned' AND m.rejected=0)) ORDER BY p.created,p.candidate LIMIT ?", []any{c.ID, "mail", 1, 10}, 1},
			{"SELECT * FROM materials WHERE campaign=? ORDER BY seq", []any{c.ID}, 1},
			{"SELECT seq FROM visits WHERE piece=? ORDER BY seq DESC LIMIT ?", []any{piece.ID, 10}, 1},
			{"SELECT v.* FROM visits v WHERE seq=(SELECT min(seq) FROM visits WHERE piece=?)", []any{piece.ID}, 1},
			{"SELECT min(v.at) FROM pieces p JOIN visits v ON v.piece=p.id WHERE p.campaign=? AND p.candidate=?", []any{c.ID, m.Member.Candidate}, 1},
			{"SELECT count(*), min(at), max(at) FROM visits WHERE piece=?", []any{piece.ID}, 1},
			{"SELECT (SELECT count(*) FROM members WHERE campaign=?),(SELECT count(*) FROM pieces WHERE campaign=? AND state='delivered'),(SELECT count(*) FROM members m WHERE campaign=? AND EXISTS(SELECT 1 FROM pieces p JOIN visits v ON v.piece=p.id WHERE p.campaign=m.campaign AND p.candidate=m.candidate))", []any{c.ID, c.ID, c.ID}, 1},
		}
		for _, v := range reads {
			eq(t, countRows(t, p.tx, v.q, v.args...), v.rows)
		}
		n, e := p.exec("DELETE FROM materials WHERE campaign=? AND path=?", c.ID, "path").RowsAffected()
		eq(t, must(t, n, e), 1)
	})
	p.matches(f)
}

func countRows(t *testing.T, tx *sql.Tx, q string, args ...any) int {
	t.Helper()
	rows, e := tx.QueryContext(ctx, q, args...)
	if e != nil {
		t.Fatal(q, e)
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		n++
	}
	if e := rows.Err(); e != nil {
		t.Fatal(q, e)
	}
	return n
}

// R-ZBM0-YLLM
func TestReconcileRepairsWhatARollbackLeft(t *testing.T) {
	const n = 3
	f := newFixture(t)
	c := f.campaign("mail")
	if e := f.s.PageChecked(ctx, c.Destination, ""); e != nil {
		t.Fatal(e)
	}
	ours := f.member(c, 1, "mail")
	oursBefore, e := f.s.GetTrackingID(ctx, ours.Pieces[0].Piece.TrackingID)
	if e != nil {
		t.Fatal(e)
	}
	p := newPast(t, 3, 0x7000, stamp(f))
	var late store.Visit
	p.write(f, func() {
		live := p.campaign("https://earlier.invalid/live", "mail")
		gone := p.campaign("https://earlier.invalid/gone", "mail")
		for i := range 2*n + 1 {
			in := live
			if i == 2*n {
				in = gone
			}
			p.visit(p.member(in, i, "").Pieces[0].Piece, p.now)
		}
		p.remove(gone)
		late = p.visit(ours.Pieces[0].Piece, p.now)
	})
	// repaired counts the pieces and visits with a tracking id and the pages with a row.
	repaired := func() int {
		t.Helper()
		due, e := f.s.DuePages(ctx, 100)
		total := len(must(t, due, e))
		for _, id := range f.trackingIDs() {
			if id.Piece != ours.Pieces[0].Piece.ID {
				total++
			}
			total += id.Visits
		}
		return total
	}
	eq(t, repaired(), 0)

	// A call that fails part way repairs nothing.
	f.draw(bytes.NewReader(entropy(run{0x51, 8})))
	wrote, e := f.s.Reconcile(ctx, n)
	errIs(t, e, store.ErrUnreachable)
	eq(t, wrote, false)
	eq(t, repaired(), 0)

	f.draw(f.rand)
	all := 2*(2*n+1) + 2 // Each piece and its visit, the late visit and the live destination.
	for done := 0; done < all; {
		wrote, e := f.s.Reconcile(ctx, n)
		eq(t, must(t, wrote, e), true)
		done = min(done+n, all)
		eq(t, repaired(), done)
	}
	r := &failedReader{}
	f.draw(r)
	before := f.trackingIDs()
	wrote, e = f.s.Reconcile(ctx, n)
	eq(t, must(t, wrote, e), false)
	eq(t, r.reads, 0)
	eq(t, f.trackingIDs(), before)
	eq(t, repaired(), all)

	due, e := f.s.DuePages(ctx, 100)
	eq(t, must(t, due, e), []string{"https://earlier.invalid/live"})
	eq(t, len(p.identified(f, func(old, now string) { t.Helper(); eq(t, now, old) })), 2*n+1)
	p.matches(f)
	late.TrackingID = ours.Pieces[0].Piece.TrackingID
	visits, e := f.s.ListTrackingVisits(ctx, late.TrackingID, 0, 10)
	eq(t, must(t, visits, e), []store.Visit{late})
	// What this release wrote is left as it was, its checked page included.
	oursBefore.Visits, oursBefore.First, oursBefore.Last = 1, late.At, late.At
	oursAfter, e := f.s.GetTrackingID(ctx, late.TrackingID)
	eq(t, must(t, oursAfter, e), oursBefore)
}
