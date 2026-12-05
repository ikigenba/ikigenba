package tools_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
)

// R-S9LX-H6FM
func TestProtectedAnswerEncoding(t *testing.T) {
	_ = struct {
		Name    string
		Program bool
		Members []string
	}(tools.Group{})
	_ = struct {
		Name, Group, Data, SHA256, InstalledBy, Installed, State, Reason string
	}(tools.Program{})
	for _, members := range [][]string{nil, {}, {"daffy", "elmer"}} {
		value := tools.Group{Name: "acme_ledger", Program: len(members) != 0, Members: members}
		raw := testEncoding(t, value)
		wireMembers(t, raw, "name", "program", "members")
		if value.Members == nil {
			value.Members = []string{}
		}
		assertProtectedEncoding(t, raw, value)
	}
	program := tools.Program{
		Name: "ledger", Group: "acme_ledger", Data: "books", SHA256: strings.Repeat("ab", 32), InstalledBy: "daffy",
		Installed: "2026-12-03T10:00:05Z", State: protocol.ProgramInstalled, Reason: protocol.ReasonNoSource,
	}
	for _, value := range []tools.Program{{}, program} {
		raw := testEncoding(t, value)
		wireMembers(t, raw, "name", "group", "data", "sha256", "installed_by", "installed", "state", "reason")
		assertProtectedEncoding(t, raw, value)
	}
}

func assertProtectedEncoding(t *testing.T, raw json.RawMessage, value any) {
	t.Helper()
	want, err := json.Marshal(value)
	if err != nil || string(raw) != string(want) {
		t.Fatalf("encoded = %s, want %s, error = %v", raw, want, err)
	}
}

// R-GCMD-8FAV R-GDU9-M71K R-GF25-ZYS9
func TestAccountShowsOnlyItsGroupsAndPrograms(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	host, _ := f.seedHost(true)
	betaHost, _ := f.seedHost(true)
	acme, place := f.seedAccount("acme", host.Name)
	f.finish(place.ID, store.Update{})
	createActiveAccount(f, "beta", betaHost.Name)
	check := func(groups []tools.Group, programs []tools.Program) {
		t.Helper()
		got := readAccount(t, f, acme.Slug)
		if !reflect.DeepEqual(got.Groups, groups) || !reflect.DeepEqual(got.Programs, programs) {
			t.Fatalf("account group and program answers = %+v and %+v, want %+v and %+v", got.Groups, got.Programs, groups, programs)
		}
	}
	check([]tools.Group{}, []tools.Program{})
	for _, person := range []struct {
		account string
		user    string
		admin   bool
	}{{"acme", "daffy", true}, {"acme", "bugs", false}, {"beta", "elmer", true}} {
		answer[tools.UserChange](t, f.call(tools.ToolAddUser, tools.UserKeyArgs{
			Account: person.account, User: person.user, Key: key(1),
		}))
		if person.admin {
			answer[tools.UserChange](t, f.call(tools.ToolSetAdmin, tools.SetAdminArgs{
				Account: person.account, User: person.user, Admin: true,
			}))
		}
	}
	if _, err := f.st.CreateGroupAs(ctx, "elmer", "ops"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.InstallProgramAs(ctx, "elmer", "other", "", "/home/elmer/other"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateGroupAs(ctx, "daffy", "books"); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"daffy", "bugs"} {
		if _, err := f.st.AddGroupMemberAs(ctx, "daffy", "acme_books", user); err != nil {
			t.Fatal(err)
		}
	}
	viewer, err := f.st.InstallProgramAs(ctx, "daffy", "viewer", "", "/home/daffy/build/viewer")
	if err != nil {
		t.Fatal(err)
	}
	program, err := f.st.InstallProgramAs(ctx, "daffy", "ledger", "books", "/home/daffy/build/ledger")
	if err != nil {
		t.Fatal(err)
	}
	groups := []tools.Group{
		{Name: "acme_books", Members: []string{"bugs", "daffy"}},
		{Name: "acme_ledger", Program: true, Members: []string{}},
		{Name: "acme_viewer", Program: true, Members: []string{}},
	}
	programs := []tools.Program{
		{
			Name: "ledger", Group: "acme_ledger", Data: "books", InstalledBy: "daffy",
			Installed: program.Installed.UTC().Format(time.RFC3339), State: protocol.ProgramInstalling,
		},
		{
			Name: "viewer", Group: "acme_viewer", Data: "viewer", InstalledBy: "daffy",
			Installed: viewer.Installed.UTC().Format(time.RFC3339), State: protocol.ProgramInstalling,
		},
	}
	check(groups, programs)

	for _, reserved := range []string{"acme_books", "acme_ledger"} {
		refusal(t, f.call(tools.ToolAddUser, tools.UserKeyArgs{Account: "beta", User: reserved, Key: key(1)}), tools.NameTaken)
	}
	digest := strings.Repeat("c1", 32)
	_, err = f.st.RecordReport(ctx, host.Name, protocol.Report{
		Protocol: protocol.Version, Protected: []protocol.Protected{{GID: acme.GID, Programs: []protocol.ProgramReport{
			{Name: "ledger", SHA256: digest, Generation: program.Generation, Reason: protocol.ReasonNoSource},
		}}},
	}, f.now)
	if err != nil {
		t.Fatal(err)
	}
	programs[0].SHA256, programs[0].State, programs[0].Reason = digest, protocol.ProgramInstalled, protocol.ReasonNoSource
	check(groups, programs)
	if _, err := f.st.RemoveProgramAs(ctx, "daffy", "ledger", true); err != nil {
		t.Fatal(err)
	}
	programs[0].State, programs[0].Reason = protocol.ProgramRemoving, ""
	check(groups, programs)
}
