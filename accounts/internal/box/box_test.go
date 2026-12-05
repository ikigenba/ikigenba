package box_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/rand/v2"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	accounts "github.com/ikigenba/ikigenba/accounts"
	"github.com/ikigenba/ikigenba/accounts/internal/box"
	"github.com/ikigenba/ikigenba/accounts/internal/cloud"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

const (
	acme    = "acme"
	beta    = "beta"
	daffy   = "daffy"
	bugs    = "bugs"
	elmer   = "elmer"
	baseURL = "https://accounts.test"
)

type idleCloud struct{ cloud.Cloud }

type fixture struct {
	t       *testing.T
	d       *db.DB
	st      *store.Store
	w       *telemetry.Writer
	capture *telemetry.Capture
	now     time.Time
	host    string
	base    func() (string, error)
}

func setup(t *testing.T) *fixture {
	t.Helper()
	return setupWithTelemetryClock(t, nil)
}

func setupWithTelemetryClock(t *testing.T, now func() time.Time) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	f := &fixture{t: t, now: time.Date(2026, 11, 24, 10, 0, 0, 0, time.FixedZone("fixture", -5*60*60)),
		capture: &telemetry.Capture{}, base: func() (string, error) { return baseURL, nil }}
	var err error
	f.d, err = db.Open(t.Context(), db.Config{Path: filepath.Join(t.TempDir(), "accounts.db"), Migrations: accounts.Migrations(), Service: "accounts", Now: func() time.Time { return f.now }, Stderr: io.Discard})
	must(t, err)
	t.Cleanup(func() { must(t, f.d.Close()) })
	f.st = store.New(f.d, store.Config{Now: func() time.Time { return f.now }, Rand: rand.NewChaCha8([32]byte{1})})
	if now == nil {
		now = func() time.Time { return f.now }
	}
	f.w = telemetry.New(telemetry.Config{Service: "accounts", Sink: f.capture, Now: now, Rand: rand.NewChaCha8([32]byte{2}), Sleep: func(context.Context, time.Duration) {}, Stderr: io.Discard})
	t.Cleanup(func() { f.w.Shutdown(context.Background(), "done") })
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func key(i byte) string {
	wire := make([]byte, 4+len("ssh-ed25519")+4+32)
	binary.BigEndian.PutUint32(wire, uint32(len("ssh-ed25519")))
	copy(wire[4:], "ssh-ed25519")
	binary.BigEndian.PutUint32(wire[4+len("ssh-ed25519"):], 32)
	wire[len(wire)-1] = i
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(wire) + " fixture"
}

func (f *fixture) seed() {
	f.t.Helper()
	ctx := f.t.Context()
	creator := identity.Caller{UserID: "central-creator"}
	h, _, err := f.st.CreateHost(ctx, store.HostSpec{Type: valid.DefaultType, RootGB: valid.DefaultRootGB, DataGB: valid.DefaultDataGB}, creator)
	must(f.t, err)
	f.host = h.Name
	for _, slug := range []string{acme, beta} {
		_, _, err := f.st.PlaceAccount(ctx, slug, h.Name, creator)
		must(f.t, err)
	}
	for i, u := range []struct{ account, name string }{{acme, daffy}, {acme, bugs}, {beta, elmer}} {
		k, err := valid.ParseKey(key(byte(i + 1)))
		must(f.t, err)
		_, err = f.st.AddUser(ctx, u.account, u.name, store.Key{Type: k.Type, Body: k.Body, Line: k.Line()}, creator)
		must(f.t, err)
	}
	_, _, err = f.st.SetAdmin(ctx, acme, daffy, true)
	must(f.t, err)
}

func (f *fixture) connect(srv *mcp.Server) *mcp.Client {
	f.t.Helper()
	http := httptest.NewServer(identity.Require(srv))
	f.t.Cleanup(http.Close)
	return mcp.NewClient(mcp.ClientConfig{Endpoint: http.URL + "/mcp", HTTPClient: http.Client()})
}

func (f *fixture) box(admin bool) (*mcp.Client, *mcp.Server) {
	f.t.Helper()
	srv := mcp.NewServer(mcp.ServerConfig{Name: "accounts", Telemetry: f.w})
	cfg := box.Config{Store: f.st, Telemetry: f.w, AccountsURL: f.base}
	if admin {
		box.RegisterAdmin(srv, cfg)
	} else {
		box.RegisterUser(srv, cfg)
	}
	return f.connect(srv), srv
}

func (f *fixture) central() *mcp.Client {
	f.t.Helper()
	srv := mcp.NewServer(mcp.ServerConfig{Name: "accounts", Telemetry: f.w})
	tools.Register(srv, tools.Config{Store: f.st, Configured: true, Cloud: idleCloud{}, Wake: func() { f.t.Error("unexpected engine wake") }, Telemetry: f.w, AccountsURL: f.base})
	return f.connect(srv)
}

func call(t *testing.T, client *mcp.Client, userID, name string, args any) mcp.Result {
	t.Helper()
	raw, err := json.Marshal(args)
	must(t, err)
	r, err := client.CallTool(t.Context(), identity.Caller{UserID: userID, RequestID: "box-test"}, name, raw)
	must(t, err)
	return r
}

func as(t *testing.T, client *mcp.Client, name, tool string, args any) mcp.Result {
	t.Helper()
	return call(t, client, box.ActorPrefix+name, tool, args)
}

type envelope struct {
	Content    []struct{ Type, Text string }
	Structured json.RawMessage `json:"structuredContent"`
}

func wire(t *testing.T, r mcp.Result) envelope {
	t.Helper()
	raw, err := json.Marshal(r)
	must(t, err)
	var out envelope
	must(t, json.Unmarshal(raw, &out))
	return out
}
func answer[T any](t *testing.T, r mcp.Result) T {
	t.Helper()
	e := wire(t, r)
	if r.IsError() || len(e.Content) != 1 || e.Content[0].Type != "text" || !bytes.Equal([]byte(e.Content[0].Text), e.Structured) {
		t.Fatalf("expected a structured success, got %+v", e)
	}
	var out T
	must(t, json.Unmarshal(e.Structured, &out))
	return out
}
func refusal(t *testing.T, r mcp.Result, want string) {
	t.Helper()
	e := wire(t, r)
	if !r.IsError() || len(e.Content) != 1 || e.Content[0].Type != "text" || e.Content[0].Text != want || len(e.Structured) != 0 {
		t.Fatalf("refusal %+v, want %q", e, want)
	}
}

func (f *fixture) events() []telemetry.Event {
	f.t.Helper()
	must(f.t, f.w.Flush(f.t.Context()))
	return f.capture.Events()
}

type toolSpec struct {
	name, description string
	effect            mcp.Effect
	args              map[string]any
	required          []string
}

func catalog() []toolSpec {
	user := map[string]any{"user": bugs}
	userKey := map[string]any{"key": key(1)}
	return []toolSpec{
		{box.ToolKeys, box.DescribeKeys, mcp.Read, nil, nil},
		{tools.ToolAddKey, box.DescribeAddKey, mcp.Additive, userKey, []string{"key"}},
		{tools.ToolRemoveKey, box.DescribeRemoveKey, mcp.Destructive, userKey, []string{"key"}},
		{box.ToolGroups, box.DescribeGroups, mcp.Read, nil, nil},
		{box.ToolPrograms, box.DescribePrograms, mcp.Read, nil, nil},
		{tools.ToolUsers, box.DescribeUsers, mcp.Read, nil, nil},
		{tools.ToolLockUser, box.DescribeLockUser, mcp.Additive, user, []string{"user"}},
		{tools.ToolUnlockUser, box.DescribeUnlockUser, mcp.Additive, user, []string{"user"}},
		{tools.ToolDeleteUser, box.DescribeDeleteUser, mcp.Destructive, user, []string{"user"}},
		{tools.ToolSetAdmin, box.DescribeSetAdmin, mcp.Additive, map[string]any{"user": bugs, "admin": true}, []string{"user", "admin"}},
		{tools.ToolCreateInvite, box.DescribeCreateInvite, mcp.Additive, nil, nil},
		{tools.ToolListInvites, box.DescribeListInvites, mcp.Read, nil, nil},
		{tools.ToolRevokeInvite, box.DescribeRevokeInvite, mcp.Destructive, map[string]any{"invite": "iv_0"}, []string{"invite"}},
		{box.ToolCreateGroup, box.DescribeCreateGroup, mcp.Additive, map[string]any{"name": "acme_books"}, []string{"name"}},
		{box.ToolDeleteGroup, box.DescribeDeleteGroup, mcp.Destructive, map[string]any{"name": "acme_books"}, []string{"name"}},
		{box.ToolAddGroupMember, box.DescribeAddGroupMember, mcp.Additive, map[string]any{"group": "acme_books", "user": bugs}, []string{"group", "user"}},
		{box.ToolRemoveGroupMember, box.DescribeRemoveGroupMember, mcp.Destructive, map[string]any{"group": "acme_books", "user": bugs}, []string{"group", "user"}},
		{box.ToolInstallProgram, box.DescribeInstallProgram, mcp.Additive, map[string]any{"path": "/home/daffy/ledger", "name": "ledger", "data": "ledger"}, []string{"path", "name"}},
		{box.ToolRemoveProgram, box.DescribeRemoveProgram, mcp.Destructive, map[string]any{"name": "ledger", "discard": true}, []string{"name"}},
	}
}

const userToolCount = 5

// R-ZRW5-2YDQ R-ZT41-GQ4F R-ZUBX-UHV4 R-ZVJU-89LT R-ZXZM-ZT37 R-00FF-RCKL R-01NC-54BA R-0434-WNSO R-07QU-1Z0R R-0XCQ-35LC
// R-7WD2-WRWD R-7K63-32HF R-RL7X-TRLQ R-RRBF-QMB7 R-7RHH-DOXL R-7P1O-M5G7 R-RNNQ-LB34 R-ROVM-Z2TT
func TestCatalog(t *testing.T) {
	_ = struct {
		Store       *store.Store
		Telemetry   *telemetry.Writer
		AccountsURL func() (string, error)
	}(box.Config{})
	_ = struct{}(box.NoArgs{})
	_ = struct{ Key string }(box.KeyArgs{})
	_ = struct{ User string }(box.UserArgs{})
	_ = struct {
		User  string
		Admin bool
	}(box.SetAdminArgs{})
	_ = struct{ Name string }(box.GroupArgs{})
	_ = struct{ Group, User string }(box.MemberArgs{})
	_ = struct {
		Path, Name string
		Data       *string
	}(box.InstallArgs{})
	_ = struct {
		Name    string
		Discard *bool
	}(box.RemoveProgramArgs{})
	const actorPrefix = box.ActorPrefix
	const keys = box.ToolKeys
	const userCopy = box.ArgUser
	const _ = box.ArgGroup + box.ArgSourcePath + box.ArgProgram + box.ArgData + box.ArgDiscard
	const _ = box.DescribeGroups + box.DescribePrograms + box.DescribeCreateGroup + box.DescribeDeleteGroup +
		box.DescribeAddGroupMember + box.DescribeRemoveGroupMember + box.DescribeInstallProgram + box.DescribeRemoveProgram
	if actorPrefix != "ssh:" || keys != "keys" || userCopy == "" || bytes.ContainsRune([]byte(userCopy), '\n') {
		t.Fatal(actorPrefix, keys, userCopy)
	}
	for _, text := range []string{box.ArgGroup, box.ArgSourcePath, box.ArgProgram, box.ArgData, box.ArgDiscard} {
		if text == "" || strings.ContainsRune(text, '\n') {
			t.Fatalf("invalid argument description %q", text)
		}
	}
	f := setup(t)
	f.seed()
	before := f.snapshot()
	probe := mcp.NewServer(mcp.ServerConfig{Name: "accounts", Telemetry: f.w})
	addArgumentProbe[box.NoArgs](t, probe, box.ToolGroups)
	addArgumentProbe[box.NoArgs](t, probe, box.ToolPrograms)
	addArgumentProbe[box.GroupArgs](t, probe, box.ToolCreateGroup)
	addArgumentProbe[box.GroupArgs](t, probe, box.ToolDeleteGroup)
	addArgumentProbe[box.MemberArgs](t, probe, box.ToolAddGroupMember)
	addArgumentProbe[box.MemberArgs](t, probe, box.ToolRemoveGroupMember)
	addArgumentProbe[box.InstallArgs](t, probe, box.ToolInstallProgram)
	addArgumentProbe[box.RemoveProgramArgs](t, probe, box.ToolRemoveProgram)
	probeClient := f.connect(probe)
	probeTools, err := probeClient.ListTools(t.Context(), identity.Caller{UserID: box.ActorPrefix + daffy})
	must(t, err)
	probeSchemas := make(map[string]json.RawMessage, len(probeTools))
	for _, tool := range probeTools {
		probeSchemas[tool.Name] = tool.InputSchema
	}
	cfg := catalog()
	for _, tier := range []struct {
		admin bool
		count int
	}{{false, userToolCount}, {true, 19}} {
		client, srv := f.box(tier.admin)
		list, err := client.ListTools(t.Context(), identity.Caller{UserID: box.ActorPrefix + daffy})
		must(t, err)
		registered := srv.Tools()
		if len(list) != tier.count || len(registered) != tier.count {
			t.Fatal(list, registered)
		}
		for i, info := range list {
			want := cfg[i]
			if info.Name != want.name || registered[i].Name != want.name || registered[i].Description != want.description ||
				info.Description != want.description || tools.FirstLine(want.description) == "" || info.Effect() != want.effect {
				t.Fatal(info, registered[i], want)
			}
			checkInput(t, info, want)
			checkOutput(t, info.OutputSchema)
			var expected *mcp.Client
			if schema, exists := probeSchemas[want.name]; exists {
				if !bytes.Equal(info.InputSchema, schema) {
					t.Fatalf("%s input schema = %s, declared argument type has %s", want.name, info.InputSchema, schema)
				}
				expected = probeClient
			}
			testArgumentRefusals(t, client, expected, want)
		}
	}
	f.unchanged(before)
	for _, e := range f.events() {
		if e.Name != "tool.called" {
			t.Fatal(e)
		}
	}
}

// R-7IY6-PAQQ
func TestProtectedToolNames(t *testing.T) {
	type toolName string
	const (
		_ toolName = box.ToolGroups + box.ToolPrograms + box.ToolCreateGroup + box.ToolDeleteGroup
		_ toolName = box.ToolAddGroupMember + box.ToolRemoveGroupMember + box.ToolInstallProgram + box.ToolRemoveProgram
	)
	got := []string{box.ToolGroups, box.ToolPrograms, box.ToolCreateGroup, box.ToolDeleteGroup,
		box.ToolAddGroupMember, box.ToolRemoveGroupMember, box.ToolInstallProgram, box.ToolRemoveProgram}
	want := []string{"groups", "programs", "create_group", "delete_group",
		"add_group_member", "remove_group_member", "install_program", "remove_program"}
	if !slices.Equal(got, want) {
		t.Fatalf("protected names = %v, want %v", got, want)
	}
}

type schema struct {
	Type, Description string
	Properties        map[string]schema
	Required          []string
	Items             *schema
}

func checkInput(t *testing.T, info mcp.ToolInfo, want toolSpec) {
	t.Helper()
	var in schema
	must(t, json.Unmarshal(info.InputSchema, &in))
	if in.Type != "object" || len(in.Properties) != len(want.args) || !slices.Equal(in.Required, want.required) {
		t.Fatalf("input for %s = %s", want.name, info.InputSchema)
	}
	descriptions := map[string]string{
		"key": tools.ArgKey, "user": box.ArgUser, "admin": tools.ArgAdmin, "invite": tools.ArgInvite,
		"group": box.ArgGroup, "path": box.ArgSourcePath, "name": box.ArgProgram, "data": box.ArgData, "discard": box.ArgDiscard,
	}
	if want.name == box.ToolCreateGroup || want.name == box.ToolDeleteGroup {
		descriptions["name"] = box.ArgGroup
	}
	for field := range want.args {
		kind := "string"
		if field == "admin" || field == "discard" {
			kind = "boolean"
		}
		if p := in.Properties[field]; p.Type != kind || p.Description != descriptions[field] {
			t.Fatalf("input for %s.%s = %s", want.name, field, info.InputSchema)
		}
	}
	ordered := slices.Clone(want.required)
	for field := range want.args {
		if !slices.Contains(want.required, field) {
			ordered = append(ordered, field)
		}
	}
	last := -1
	for _, field := range ordered {
		index := strings.Index(string(info.InputSchema), `"`+field+`":`)
		if index <= last {
			t.Fatalf("property order for %s = %s, want %v", want.name, info.InputSchema, ordered)
		}
		last = index
	}
}

func checkOutput(t *testing.T, raw json.RawMessage) {
	t.Helper()
	var out schema
	must(t, json.Unmarshal(raw, &out))
	if _, paged := out.Properties["next"]; paged {
		t.Fatalf("output schema declares next: %s", raw)
	}
	checkRequired(t, out)
}
func checkRequired(t *testing.T, s schema) {
	t.Helper()
	if len(s.Properties) != len(s.Required) {
		t.Fatal(s)
	}
	for name, child := range s.Properties {
		if !slices.Contains(s.Required, name) {
			t.Fatal(name, s)
		}
		checkRequired(t, child)
	}
	if s.Items != nil {
		checkRequired(t, *s.Items)
	}
}

func addArgumentProbe[A any](t *testing.T, srv *mcp.Server, name string) {
	t.Helper()
	mcp.AddTool(srv, mcp.Tool[A, box.NoArgs]{Name: name, Description: "Test argument validation.", Effect: mcp.Read,
		Handler: func(context.Context, identity.Caller, A) (box.NoArgs, error) {
			t.Errorf("argument probe %s reached the handler", name)
			return box.NoArgs{}, nil
		}})
}

func testArgumentRefusals(t *testing.T, c, expected *mcp.Client, want toolSpec) {
	t.Helper()
	test := func(field string, value any, omit bool) {
		t.Helper()
		args := make(map[string]any, len(want.args)+1)
		for n, v := range want.args {
			args[n] = v
		}
		if omit {
			delete(args, field)
		} else {
			args[field] = value
		}
		r := as(t, c, daffy, want.name, args)
		if !r.IsError() {
			t.Fatal(want.name, args)
		}
		if expected != nil {
			refused := as(t, expected, daffy, want.name, args)
			if !refused.IsError() || !reflect.DeepEqual(wire(t, r), wire(t, refused)) {
				t.Fatalf("%s with %v answered %+v, declared argument type answered %+v", want.name, args, wire(t, r), wire(t, refused))
			}
		}
	}
	test("account", acme, false)
	test("page", "next-page", false)
	test("limit", 1, false)
	for field := range want.args {
		test(field, []any{}, false)
		if slices.Contains(want.required, field) {
			test(field, nil, true)
		}
	}
	if want.name == tools.ToolCreateInvite {
		test("admin", true, false)
	}
	if want.name == box.ToolInstallProgram {
		test("group", "acme_ledger", false)
	}
}

// R-ZZ7J-DKTW R-PUXL-QAHR
func TestBoxRefusalConstants(t *testing.T) {
	const (
		_ = box.LastKey
		_ = box.NotSelf
		_ = box.OnlyAdmin
		_ = box.NoGroup + box.ProgramGroup + box.GroupLimit + box.ProgramLimit
		_ = box.NoProgram + box.ProgramRemoving + box.DataChange + box.BackupUnhealthy + box.InvalidSource
	)
	seen := map[string]bool{}
	for _, text := range []string{
		store.Unreachable, tools.NotConfigured, tools.InvalidName, tools.ReservedName, tools.NameTaken,
		tools.NoHost, tools.NoAccount, tools.NoUser, tools.NotInAccount, tools.InvalidKey, tools.KeyNotHeld,
		tools.TypeNotAllowed, tools.SizeOutOfRange, tools.SizeShrinks, tools.NothingToChange,
		tools.HostBusy, tools.HostFailed, tools.HostNotFailed, tools.HostNotRunning, tools.HostNotStopped,
		tools.HostHasAccounts, tools.HostFull, tools.HostGone, tools.HostWithheld, tools.AccountHasUsers, tools.AccountRemoving,
		tools.AccountFull, tools.TooManyKeys, tools.GrowLimit, tools.UserNotLocked, tools.UserRemoving,
		tools.NameHasRecord, tools.CloudFailed, tools.InvalidAddress, tools.PrefixTooWide, tools.TooManyUnbans,
		tools.AllowlistFull, tools.TooManyInvites, tools.NoInvite, tools.NoLink,
		tools.NoKeptVolume, tools.VolumeDeleting, tools.HostNotClosed, tools.NoDataVolume,
		tools.KeepsVolumeSize, tools.BadReplace, tools.InvalidPath, tools.BadTime, tools.AccountNotActive,
		tools.NoDatabase, tools.NotRestorable, tools.NoSnapshot, tools.TooManyRestores, tools.AccountExists,
		tools.NameHasBackups, tools.BackupsDeleting, tools.NoAddress, tools.ProtectedWithUser,
		tools.InvalidURL, tools.InvalidRef,
	} {
		seen[text] = true
	}
	for _, refusal := range []string{
		box.LastKey, box.NotSelf, box.OnlyAdmin, box.NoGroup, box.ProgramGroup, box.GroupLimit, box.ProgramLimit,
		box.NoProgram, box.ProgramRemoving, box.DataChange, box.BackupUnhealthy, box.InvalidSource,
	} {
		if refusal == "" || bytes.ContainsRune([]byte(refusal), '\n') || seen[refusal] {
			t.Fatal(refusal)
		}
		seen[refusal] = true
	}
}

// R-02V8-IW1Z
func TestBoxResultTypesEncodeThroughMCP(t *testing.T) {
	_ = struct {
		User string
		Keys []string
	}(box.KeyList{})
	_ = struct {
		User                           string
		Admin                          bool
		State                          string
		Pending                        bool
		LastSignIn, Created, CreatedBy string
	}(box.User{})
	_ = struct{ Users []box.User }(box.UserList{})
	f := setup(t)
	srv := mcp.NewServer(mcp.ServerConfig{Name: "accounts", Telemetry: f.w})
	addProbe(srv, "keys_empty", box.KeyList{})
	addProbe(srv, "users_empty", box.UserList{})
	addProbe(srv, "users_data", box.UserList{Users: []box.User{{User: daffy, Admin: true, State: store.UserActive, Pending: true}}})
	c := f.connect(srv)
	for _, want := range []struct{ tool, encoded string }{
		{"keys_empty", `{"user":"","keys":[]}`},
		{"users_empty", `{"users":[]}`},
		{"users_data", `{"users":[{"user":"daffy","admin":true,"state":"active","pending":true,"last_sign_in":"","created":"","created_by":""}]}`},
	} {
		if got := wire(t, as(t, c, daffy, want.tool, box.NoArgs{})); string(got.Structured) != want.encoded {
			t.Fatalf("%s result = %s, want %s", want.tool, got.Structured, want.encoded)
		}
	}
}

// R-RQ3J-CUKI
func TestProtectedResultTypesEncodeThroughMCP(t *testing.T) {
	_ = struct{ Groups []tools.Group }(box.GroupList{})
	_ = struct{ Programs []tools.Program }(box.ProgramList{})
	f := setup(t)
	srv := mcp.NewServer(mcp.ServerConfig{Name: "accounts", Telemetry: f.w})
	g := tools.Group{Name: "acme_books", Members: []string{bugs}}
	p := tools.Program{Name: "ledger", Group: "acme_ledger", Data: "ledger"}
	addProbe(srv, "groups_nil", box.GroupList{})
	addProbe(srv, "groups_empty", box.GroupList{Groups: []tools.Group{}})
	addProbe(srv, "groups_data", box.GroupList{Groups: []tools.Group{g}})
	addProbe(srv, "programs_nil", box.ProgramList{})
	addProbe(srv, "programs_empty", box.ProgramList{Programs: []tools.Program{}})
	addProbe(srv, "programs_data", box.ProgramList{Programs: []tools.Program{p}})
	addProbe(srv, "group_item", g)
	addProbe(srv, "program_item", p)
	c := f.connect(srv)
	encode := func(name string) string {
		t.Helper()
		result := as(t, c, daffy, name, box.NoArgs{})
		_ = answer[map[string]any](t, result)
		return string(wire(t, result).Structured)
	}
	for _, test := range []struct{ name, expected string }{
		{"groups_nil", `{"groups":[]}`},
		{"groups_empty", `{"groups":[]}`},
		{"groups_data", `{"groups":[` + encode("group_item") + `]}`},
		{"programs_nil", `{"programs":[]}`},
		{"programs_empty", `{"programs":[]}`},
		{"programs_data", `{"programs":[` + encode("program_item") + `]}`},
	} {
		if got := encode(test.name); got != test.expected {
			t.Fatalf("%s encodes to %s, want %s", test.name, got, test.expected)
		}
	}
}

func addProbe[R any](srv *mcp.Server, name string, out R) {
	mcp.AddTool(srv, mcp.Tool[box.NoArgs, R]{Name: name, Description: "Encode a test result.", Effect: mcp.Read,
		Handler: func(context.Context, identity.Caller, box.NoArgs) (R, error) { return out, nil }})
}
