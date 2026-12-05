package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/box"
	"github.com/ikigenba/ikigenba/accounts/internal/boxmcp"
	"github.com/ikigenba/ikigenba/accounts/internal/cli"
	"github.com/ikigenba/ikigenba/accounts/internal/pages"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/sim"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
)

// R-DUVD-IPH6, R-DW39-WH7V.
func TestSandboxProtectedProgramsThroughBox(t *testing.T) {
	const hostName, account, admin, member = "host01", "acme", "daffy", "alice"
	clock := newDrivenClock()
	dir := integrationSocketDir(t)
	sleep := func(ctx context.Context, delay time.Duration) {
		// The reconcile loop and the box share one signer; a report can
		// consume this second even after the client has advanced the clock.
		if delay == time.Second {
			clock.advance(time.Second)
			return
		}
		clock.sleep(ctx, delay)
	}
	run := startIntegration(t, integrationOptions{dir: dir, now: clock.now, after: clock.after, sleep: sleep})
	hostArgs := tools.HostArgs{Host: hostName}
	var host tools.HostRead
	readHost := func() { run.call(tools.ToolHost, hostArgs, &host) }
	run.call(tools.ToolCreateHost, struct{}{}, nil)
	driveUntil(t, clock, func() bool {
		readHost()
		return host.Health == "sync"
	})
	run.call(tools.ToolCreateAccount, tools.CreateAccountArgs{Host: hostName, Account: account}, nil)
	driveUntil(t, clock, func() bool {
		var held tools.AccountList
		run.call(tools.ToolAccounts, tools.AccountsArgs{}, &held)
		return len(held.Accounts) == 1 && held.Accounts[0].Account == account && held.Accounts[0].State == store.AccountActive
	})
	for _, user := range []string{admin, member} {
		run.call(tools.ToolAddUser, tools.UserKeyArgs{Account: account, User: user, Key: validKey()}, nil)
	}
	run.call(tools.ToolSetAdmin, tools.SetAdminArgs{Account: account, User: admin, Admin: true}, nil)
	waitForReport := func() {
		t.Helper()
		readHost()
		wanted := host.Version
		driveUntil(t, clock, func() bool {
			readHost()
			var report protocol.Report
			if err := json.Unmarshal(host.Report, &report); err != nil {
				t.Fatal(err)
			}
			return report.Applied >= wanted && host.Applied >= wanted
		})
	}
	waitForReport()

	boxDir := filepath.Join(dir, "state", "box")
	socket := filepath.Join(boxDir, admin)
	listing := filepath.Join(boxDir, sim.SocketList)
	driveUntil(t, clock, func() bool {
		readHost()
		body, err := os.ReadFile(filepath.Clean(listing))
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		fields := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
		if len(fields) != 2 {
			return false
		}
		return strings.HasPrefix(fields[0], member+"\t") && strings.HasPrefix(fields[1], admin+"\t") &&
			strings.HasSuffix(fields[1], "\t"+sim.StatusServed+"\t"+socket)
	})

	call := func(name string, args any) boxReply {
		t.Helper()
		clock.advance(2 * time.Second)
		return sandboxBoxCall(t, socket, name, args)
	}
	groups := func() []tools.Group {
		t.Helper()
		return decodeBoxContent[box.GroupList](t, call(box.ToolGroups, box.NoArgs{})).Groups
	}
	programs := func() []tools.Program {
		t.Helper()
		return decodeBoxContent[box.ProgramList](t, call(box.ToolPrograms, box.NoArgs{})).Programs
	}
	const ledger, viewer = "ledger", "ledger-viewer"
	const booksGroup, ledgerGroup, viewerGroup = "acme_books", "acme_ledger", "acme_ledger-viewer"
	decodeBoxContent[tools.Group](t, call(box.ToolCreateGroup, box.GroupArgs{Name: booksGroup}))
	shared := ledger
	for _, args := range []box.InstallArgs{
		{Path: "/home/daffy/ledger", Name: ledger}, {Path: "/home/daffy/ledger", Name: viewer, Data: &shared},
	} {
		answer := decodeBoxContent[tools.Program](t, call(box.ToolInstallProgram, args))
		if answer.Name != args.Name || answer.State != protocol.ProgramInstalling {
			t.Fatalf("install %s answered %+v", args.Name, answer)
		}
	}
	decodeBoxContent[tools.Group](t, call(box.ToolAddGroupMember, box.MemberArgs{Group: ledgerGroup, User: member}))
	waitForReport()

	installed := programs()
	if len(installed) != 2 {
		t.Fatalf("sandbox programs = %+v, want two", installed)
	}
	digest := regexp.MustCompile("^[0-9a-f]{64}$")
	for i, name := range []string{ledger, viewer} {
		got := installed[i]
		if got.Name != name || got.Group != account+"_"+name || got.Data != ledger || got.InstalledBy != admin ||
			got.State != protocol.ProgramInstalled || got.Reason != "" || !digest.MatchString(got.SHA256) ||
			got.SHA256 != installed[0].SHA256 {
			t.Fatalf("sandbox program %q = %+v", name, got)
		}
	}
	books := tools.Group{Name: booksGroup, Members: []string{}}
	ledgerOwn := tools.Group{Name: ledgerGroup, Program: true, Members: []string{member}}
	viewerOwn := tools.Group{Name: viewerGroup, Program: true, Members: []string{}}
	allGroups := []tools.Group{books, ledgerOwn, viewerOwn}
	if got := groups(); !reflect.DeepEqual(got, allGroups) {
		t.Fatalf("sandbox groups = %+v, want %+v", got, allGroups)
	}
	assertSandboxProtectedPage(t, run, hostName, account, allGroups, installed)
	contents, err := os.ReadFile(filepath.Clean(listing))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(contents), "\n") {
		name, _, _ := strings.Cut(line, "\t")
		if strings.HasPrefix(name, "_") {
			t.Errorf("protected user %q appears in socket listing", name)
		}
	}

	if reply := call(box.ToolDeleteGroup, box.GroupArgs{Name: ledgerGroup}); !reply.IsError {
		t.Fatal("delete_group accepted a program's own group")
	}
	remove := func(args box.RemoveProgramArgs) {
		t.Helper()
		answer := decodeBoxContent[tools.Program](t, call(box.ToolRemoveProgram, args))
		if answer.Name != args.Name || answer.State != protocol.ProgramRemoving {
			t.Fatalf("remove %s answered %+v", args.Name, answer)
		}
		waitForReport()
	}
	remove(box.RemoveProgramArgs{Name: viewer})
	if got := programs(); len(got) != 1 || got[0].Name != ledger || got[0].State != protocol.ProgramInstalled {
		t.Fatalf("programs after removing %s = %+v", viewer, got)
	}
	if got := groups(); !reflect.DeepEqual(got, []tools.Group{books, ledgerOwn}) {
		t.Fatalf("groups after removing %s = %+v", viewer, got)
	}
	discard := true
	remove(box.RemoveProgramArgs{Name: ledger, Discard: &discard})
	if got := programs(); len(got) != 0 {
		t.Fatalf("programs after removing %s = %+v", ledger, got)
	}
	if got := groups(); !reflect.DeepEqual(got, []tools.Group{books}) {
		t.Fatalf("groups after removing %s = %+v", ledger, got)
	}
	decodeBoxContent[tools.Group](t, call(box.ToolDeleteGroup, box.GroupArgs{Name: booksGroup}))
	waitForReport()
	if got := groups(); len(got) != 0 {
		t.Fatalf("groups after deleting %s = %+v", booksGroup, got)
	}
	assertSandboxProtectedPage(t, run, hostName, account, nil, nil)
	if run.stop() != cli.ExitSuccess {
		t.Fatal(run.err.String())
	}
}

func sandboxBoxCall(t *testing.T, socket, tool string, args any) boxReply {
	t.Helper()
	var input, output bytes.Buffer
	if err := json.NewEncoder(&input).Encode(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": protocol.MethodToolsCall,
		"params": map[string]any{"name": tool, "arguments": args},
	}); err != nil {
		t.Fatal(err)
	}
	if err := boxmcp.Run(t.Context(), &input, &output, func(name string) string {
		if name == boxmcp.EnvSocket {
			return socket
		}
		return ""
	}); err != nil {
		t.Fatal(err)
	}
	var wire struct {
		ID     int             `json:"id"`
		Result boxReply        `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(output.Bytes(), &wire); err != nil || wire.ID != 1 || wire.Error != nil || wire.Result.Content == nil && !wire.Result.IsError {
		t.Fatalf("%s reply = %s (%v)", tool, output.Bytes(), err)
	}
	wire.Result.body = output.Bytes()
	return wire.Result
}

func assertSandboxProtectedPage(t *testing.T, run *integrationRun, host, account string, groups []tools.Group, programs []tools.Program) {
	t.Helper()
	set, err := pages.Load()
	if err != nil {
		t.Fatal(err)
	}
	row := pages.ProtectedRow{Account: account}
	for _, group := range groups {
		row.Groups = append(row.Groups, pages.GroupRow{Name: group.Name, Program: group.Program, Members: group.Members})
	}
	for _, program := range programs {
		installed, err := time.Parse(time.RFC3339, program.Installed)
		if err != nil {
			t.Fatal(err)
		}
		row.Programs = append(row.Programs, pages.ProgramRow{
			Name: program.Name, Group: program.Group, Data: program.Data, SHA256: program.SHA256, InstalledBy: program.InstalledBy,
			Installed: program.Installed, InstalledText: installed.UTC().Format(pages.SecondLayout), State: program.State, Reason: program.Reason,
		})
	}
	path := "/hosts/" + host
	render := func(data pages.HostData) string {
		t.Helper()
		rec := httptest.NewRecorder()
		set.Write(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil), http.StatusOK, "host", data)
		if rec.Code != http.StatusOK {
			t.Fatalf("render host template: %d", rec.Code)
		}
		return rec.Body.String()
	}
	without := render(pages.HostData{})
	with := render(pages.HostData{Protected: []pages.ProtectedRow{row}})
	prefix := 0
	for prefix < len(without) && prefix < len(with) && without[prefix] == with[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(without)-prefix && suffix < len(with)-prefix && without[len(without)-1-suffix] == with[len(with)-1-suffix] {
		suffix++
	}
	want := with[prefix : len(with)-suffix]
	status, _, body := run.request(http.MethodGet, path, "owner", "")
	if want == "" || status != http.StatusOK || !strings.Contains(body, want) {
		t.Fatalf("sandbox host page status %d does not render the expected protected row %+v", status, row)
	}
}
