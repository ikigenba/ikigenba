package pages_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/pages"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
)

// R-KD7M-70L2 R-DL46-GJJM R-KFNE-YK2G
func TestProtectedPageDataShapes(t *testing.T) {
	t.Helper()
	_ = struct {
		Account, Reason string
		Groups          []pages.GroupRow
		Programs        []pages.ProgramRow
	}(pages.ProtectedRow{})
	_ = struct {
		Name    string
		Program bool
		Members []string
	}(pages.GroupRow{})
	_ = struct {
		Name, Group, Data, SHA256, InstalledBy, Installed, InstalledText, State, Reason string
	}(pages.ProgramRow{})
}

// R-KI37-Q3JU R-DNJZ-8310 R-DORV-LURP
func TestHostProtectedPrograms(t *testing.T) {
	f := setup(t)
	st, ctx := f.cfg.Store, t.Context()
	host := backupPageHost(t, f, "")
	target := "/hosts/" + host.Name
	check := func(want []pages.ProtectedRow) {
		t.Helper()
		data := pages.CapturePageData[pages.HostData](t, f.cfg, request(http.MethodGet, target, "viewer"), "host")
		if !reflect.DeepEqual(data.Protected, want) {
			t.Fatalf("host protected rows = %+v, want %+v", data.Protected, want)
		}
		data.Protected = want
		same(t, answer(f, http.MethodGet, target, "viewer"), expected(f, http.MethodGet, target, "host", http.StatusOK, data))
	}
	check([]pages.ProtectedRow{})

	place := func(slug string) store.Account {
		t.Helper()
		account, op, err := st.PlaceAccount(ctx, slug, host.Name, caller)
		checkPageStore(t, err)
		checkPageStore(t, st.Finish(ctx, op.ID, store.Update{}))
		return account
	}
	zulu, acme := place("zulu"), place("acme")
	rows := []pages.ProtectedRow{
		{Account: acme.Slug, Groups: []pages.GroupRow{}, Programs: []pages.ProgramRow{}},
		{Account: zulu.Slug, Groups: []pages.GroupRow{}, Programs: []pages.ProgramRow{}},
	}
	check(rows)
	_, err := st.AddUser(ctx, acme.Slug, "daffy", key, caller)
	checkPageStore(t, err)
	_, _, err = st.SetAdmin(ctx, acme.Slug, "daffy", true)
	checkPageStore(t, err)
	for _, user := range []string{"betty", "alice"} {
		_, err := st.AddUser(ctx, acme.Slug, user, key, caller)
		checkPageStore(t, err)
	}
	_, err = st.CreateGroupAs(ctx, "daffy", "zebra")
	checkPageStore(t, err)
	_, err = st.CreateGroupAs(ctx, "daffy", "books")
	checkPageStore(t, err)
	program, err := st.InstallProgramAs(ctx, "daffy", "ledger", "", "/home/daffy/build/ledger")
	checkPageStore(t, err)
	for _, user := range []string{"betty", "alice"} {
		_, err = st.AddGroupMemberAs(ctx, "daffy", "acme_ledger", user)
		checkPageStore(t, err)
	}
	rows[0].Groups = []pages.GroupRow{
		{Name: "acme_books", Members: []string{}}, {Name: "acme_ledger", Program: true, Members: []string{"alice", "betty"}},
		{Name: "acme_zebra", Members: []string{}},
	}
	rows[0].Programs = []pages.ProgramRow{{
		Name: "ledger", Group: "acme_ledger", Data: "ledger", InstalledBy: "daffy",
		Installed: program.Installed.UTC().Format(time.RFC3339), InstalledText: program.Installed.UTC().Format(pages.SecondLayout),
		State: protocol.ProgramInstalling,
	}}
	check(rows)

	now := f.cfg.Now()
	report := func(entries ...protocol.Protected) {
		t.Helper()
		fresh, err := st.Host(ctx, host.Name)
		checkPageStore(t, err)
		_, err = st.RecordReport(ctx, host.Name, protocol.Report{
			Protocol: protocol.Version, Attempted: fresh.Version, Applied: fresh.Version, Protected: entries,
		}, now)
		checkPageStore(t, err)
	}
	digest := strings.Repeat("ab", 32)
	wrote := false
	f.cfg.Now = func() time.Time {
		if !wrote {
			wrote = true
			_, err = st.AddGroupMemberAs(ctx, "daffy", "acme_books", "betty")
			checkPageStore(t, err)
			report(protocol.Protected{GID: acme.GID, Reason: protocol.ReasonFailed, Programs: []protocol.ProgramReport{
				{Name: "ledger", SHA256: digest, Generation: program.Generation},
			}})
		}
		return now
	}
	during := pages.CapturePageData[pages.HostData](t, f.cfg, request(http.MethodGet, target, "viewer"), "host")
	if !wrote {
		t.Fatal("the write during the page's read did not happen")
	}
	before := reflect.DeepEqual(during.Protected, rows)
	rows[0].Programs[0].SHA256, rows[0].Programs[0].State = digest, protocol.ProgramInstalled
	rows[0].Reason = protocol.ReasonFailed
	rows[0].Groups[0].Members = []string{"betty"}
	if !before && !reflect.DeepEqual(during.Protected, rows) {
		t.Fatalf("protected rows combine data from before and after the write: %+v", during.Protected)
	}
	check(rows)

	report()
	rows[0].Reason = ""
	check(rows)

	program, err = st.InstallProgramAs(ctx, "daffy", "ledger", "", "/home/daffy/build/ledger")
	checkPageStore(t, err)
	report(protocol.Protected{GID: acme.GID, Programs: []protocol.ProgramReport{
		{Name: "ledger", SHA256: digest, Generation: program.Generation, Reason: protocol.ReasonNoSource},
	}})
	rows[0].Programs[0].Reason = protocol.ReasonNoSource
	check(rows)

	_, err = st.Lock(ctx, acme.Slug, "alice")
	checkPageStore(t, err)
	_, err = st.Delete(ctx, acme.Slug, "alice")
	checkPageStore(t, err)
	report()
	rows[0].Groups[1].Members = []string{"betty"}
	check(rows)

	program, err = st.RemoveProgramAs(ctx, "daffy", "ledger", true)
	checkPageStore(t, err)
	rows[0].Programs[0].State, rows[0].Programs[0].Reason = protocol.ProgramRemoving, ""
	check(rows)
	report(protocol.Protected{GID: acme.GID, Programs: []protocol.ProgramReport{{Name: "ledger", Generation: program.Generation}}})
	rows[0].Groups = []pages.GroupRow{rows[0].Groups[0], rows[0].Groups[2]}
	rows[0].Programs = []pages.ProgramRow{}
	check(rows)

	for _, name := range []string{"video", "audio"} {
		program, err := st.InstallProgramAs(ctx, "daffy", name, "", "/home/daffy/build/"+name)
		checkPageStore(t, err)
		rows[0].Programs = append([]pages.ProgramRow{{
			Name: name, Group: "acme_" + name, Data: name, InstalledBy: "daffy",
			Installed: program.Installed.UTC().Format(time.RFC3339), InstalledText: program.Installed.UTC().Format(pages.SecondLayout),
			State: protocol.ProgramInstalling,
		}}, rows[0].Programs...)
	}
	rows[0].Groups = []pages.GroupRow{
		{Name: "acme_audio", Program: true, Members: []string{}},
		rows[0].Groups[0],
		{Name: "acme_video", Program: true, Members: []string{}},
		rows[0].Groups[1],
	}
	check(rows)
}
