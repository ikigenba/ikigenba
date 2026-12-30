package cli_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/cli"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/tools"
)

func integrationDatabase(t *testing.T, dir string) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), db.Config{Path: filepath.Join(dir, "state", "campaigns.db"), Migrations: campaigns.Migrations(), Now: func() time.Time { return integrationTime }})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func previousToken(i int) string {
	return strings.Repeat("q", 22) + strings.NewReplacer("0", "a", "1", "b", "8", "c", "9", "d").Replace(fmt.Sprintf("%04d", i))
}

// seedPrevious writes what the release before tracking ids writes on this
// release's schema: one campaign, count members with a piece each, and a visit
// of the first.
func seedPrevious(t *testing.T, dir string, count int, more ...string) {
	t.Helper()
	d := integrationDatabase(t, dir)
	at := integrationTime.UTC().Format(time.RFC3339)
	err := d.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO campaigns(id,name,description,channels,destination,created,created_user_id,created_user_email) VALUES('camp_0000000000000001','before','','mail',?,?,'owner','')", integrationPage, at); err != nil {
			return err
		}
		for i := range count {
			candidate, piece := fmt.Sprintf("cand_%016x", i), fmt.Sprintf("piece_%016x", i)
			if _, err := tx.Exec("INSERT INTO members(campaign,candidate,cohort,prospect_list,added,added_user_id,added_user_email) VALUES('camp_0000000000000001',?,'','',?,'owner','')", candidate, at); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO pieces(id,campaign,candidate,channel,state,token,created) VALUES(?,'camp_0000000000000001',?,'mail','planned',?,?)", piece, candidate, previousToken(i), at); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("INSERT INTO visits(piece,at,user_agent,referrer,address) VALUES('piece_0000000000000000',?,'before','','')", at); err != nil {
			return err
		}
		for _, statement := range more {
			if _, err := tx.Exec(statement); err != nil {
				return err
			}
		}
		return nil
	})
	if err = errors.Join(err, d.Close()); err != nil {
		t.Fatal(err)
	}
}

// R-Y8L8-PXVE
func TestRunReconcilesBeforeServing(t *testing.T) {
	const count = 1201
	dir := t.TempDir()
	seedPrevious(t, dir, count)
	r := startIntegration(t, integrationOptions{dir: dir})
	for i := 0; i < count; i += 60 {
		status, header := r.request("GET", "/t/"+previousToken(i), "", fmt.Sprintf("open-%d", i), nil)
		if status != 302 || header.Get("Location") != integrationPage {
			t.Fatalf("piece %d: %d %v", i, status, header)
		}
		var kept tools.Engagement
		r.call("engagement", map[string]any{"piece": fmt.Sprintf("piece_%016x", i)}, &kept)
		want := 1
		if i == 0 {
			want = 2
		}
		if kept.Visits == nil || len(*kept.Visits) != want {
			t.Fatalf("piece %d visits %+v", i, kept)
		}
	}
	var list tools.TrackingIDList
	r.call("tracking_ids", map[string]any{"campaign": "camp_0000000000000001", "limit": 1}, &list)
	if len(list.TrackingIDs) != 1 {
		t.Fatalf("tracking ids %+v", list)
	}
	var visits tools.TrackingVisits
	r.call("tracking_visits", map[string]any{"tracking_id": list.TrackingIDs[0].ID}, &visits)
	if len(visits.Visits) != list.TrackingIDs[0].Visits {
		t.Errorf("visits %+v of %+v", visits, list)
	}
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
	d := integrationDatabase(t, dir)
	defer func() { _ = d.Close() }()
	var left int
	if err := d.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT (SELECT count(*) FROM pieces WHERE tracking_id='')+(SELECT count(*) FROM visits WHERE tracking_id='')").Scan(&left)
	}); err != nil || left != 0 {
		t.Fatal(left, err)
	}
}

type refusedListener struct {
	net.Listener
	t *testing.T
}

func (l refusedListener) Accept() (net.Conn, error) {
	l.t.Error("connection accepted")
	return nil, net.ErrClosed
}

// R-Y8L8-PXVE
func TestRunStopsWhenReconcileFails(t *testing.T) {
	// Refused at the thousandth, only batches of 500 leave exactly 500 kept.
	for _, tc := range []struct{ pieces, kept int }{{1, 0}, {1000, 500}} {
		t.Run(fmt.Sprint(tc.pieces), func(t *testing.T) { reconcileRefused(t, tc.pieces, tc.kept) })
	}
}

// reconcileRefused starts a run whose database refuses the last of the tracking
// ids the given pieces need, and requires it to stop with the first ones kept.
func reconcileRefused(t *testing.T, pieces, kept int) {
	t.Helper()
	const trigger = "CREATE TRIGGER refused BEFORE INSERT ON tracking_ids WHEN (SELECT count(*) FROM tracking_ids)>=%d BEGIN SELECT RAISE(ABORT, 'refused by the test'); END"
	p, out, errout := inert(t, nil)
	seedPrevious(t, p.Dir, pieces, fmt.Sprintf(trigger, pieces-1))
	other := t.TempDir()
	seedPrevious(t, other, 1, fmt.Sprintf(trigger, 0))
	d := integrationDatabase(t, other)
	_, refused := store.New(d, store.Config{Now: func() time.Time { return integrationTime }, Rand: &integrationRandom{}}).Reconcile(context.Background(), 500)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if refused == nil {
		t.Fatal("the trigger refused nothing")
	}
	sockets := integrationSocketDir(t)
	notice, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(sockets, "n"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notice.Close() }()
	ln, err := net.Listen("unix", filepath.Join(sockets, "app"))
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"LISTEN_PID": "73", "LISTEN_FDS": "1", "NOTIFY_SOCKET": notice.LocalAddr().String()}
	p.Pid = 73
	p.LookupEnv = func(key string) (string, bool) { v, ok := env[key]; return v, ok }
	p.Unsetenv = nil
	p.Inherit = func(uintptr) (net.Listener, error) { return refusedListener{ln, t}, nil }
	p.Now = func() time.Time { return integrationTime }
	p.Rand = &integrationRandom{}
	want := "campaigns: cannot bring database state/campaigns.db up to date: " + strings.ReplaceAll(refused.Error(), "\n", " ") + "\n"
	if code := cli.Run(context.Background(), p); code != cli.ExitServerFailed || out.Len() != 0 || errout.String() != want || errout.n != 1 {
		t.Fatalf("%d %q %q in %d writes, want %q", code, out.String(), errout.String(), errout.n, want)
	}
	if datagrams, err := integrationDatagrams(notice); err != nil || len(datagrams) != 0 {
		t.Fatalf("notified %q %v", datagrams, err)
	}
	d = integrationDatabase(t, p.Dir)
	defer func() { _ = d.Close() }()
	var got int
	if err := d.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM tracking_ids").Scan(&got)
	}); err != nil || got != kept {
		t.Fatalf("kept %d, want %d: %v", got, kept, err)
	}
}
