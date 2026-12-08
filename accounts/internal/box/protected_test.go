package box_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/box"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
	"github.com/ikigenba/ikigenba/accounts/internal/trail"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

func resultJSON(t *testing.T, result mcp.Result) []byte {
	t.Helper()
	b, err := json.Marshal(result)
	must(t, err)
	return b
}

func protectMetadata(t *testing.T, result mcp.Result) map[string]json.RawMessage {
	t.Helper()
	var wire struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	must(t, json.Unmarshal(resultJSON(t, result), &wire))
	return wire.Meta
}

// R-BD5E-R6TC R-BEDB-4YK1 R-BFL7-IQAQ.
func TestProtectInstructsTheHostAndRecordsTheAsk(t *testing.T) {
	f := setup(t)
	f.seed()
	c, _ := f.box(false)
	before := f.snapshot()
	const file = "ledger"
	for range 2 {
		r := as(t, c, bugs, box.ToolProtect, box.ProtectArgs{Name: file})
		refusal(t, r, box.HostCannotProtect)
		meta := protectMetadata(t, r)
		for member := range meta {
			if member != protocol.ProtectKey && member != "io.modelcontextprotocol/serverInfo" {
				t.Fatalf("unexpected metadata member %q", member)
			}
		}
		var instruction protocol.Protect
		must(t, json.Unmarshal(meta[protocol.ProtectKey], &instruction))
		account := before.Desired.Accounts[0]
		if account.Slug != acme || instruction.Account != account.Slug || instruction.GID != account.GID ||
			instruction.UID != account.ProtectedUID || instruction.Name != file {
			t.Fatalf("instruction = %+v for account %+v and file %q", instruction, account, file)
		}
		for _, check := range []struct {
			wire json.RawMessage
			want mcp.Result
		}{
			{instruction.Answers.Done, mcp.TextResult(box.ProtectDone)},
			{instruction.Answers.NoFile, mcp.ErrorResult(box.NoFile)},
			{instruction.Answers.NotRegular, mcp.ErrorResult(box.NotRegular)},
			{instruction.Answers.HardLinked, mcp.ErrorResult(box.HardLinked)},
			{instruction.Answers.Failed, mcp.ErrorResult(box.ProtectFailed)},
		} {
			if want := resultJSON(t, check.want); !bytes.Equal(check.wire, want) {
				t.Errorf("instruction answer = %s, want %s", check.wire, want)
			}
		}
		f.unchanged(before)
	}
	events := f.events()
	var names []string
	for _, event := range events {
		names = append(names, event.Name)
		if event.User != box.ActorPrefix+bugs || event.RequestID != "box-test" {
			t.Errorf("protect event = %+v", event)
		}
		if event.Name == trail.EventProgramProtectAsked &&
			!reflect.DeepEqual(event.Attrs, telemetry.Attrs{"account": acme, "host": f.host, "name": file}) {
			t.Errorf("protect event attributes = %+v", event.Attrs)
		}
	}
	if !slices.Equal(names, []string{trail.EventProgramProtectAsked, "tool.called", trail.EventProgramProtectAsked, "tool.called"}) {
		t.Fatalf("protect events = %v", names)
	}
}

// R-BBXI-DF2N R-BD5E-R6TC R-BFL7-IQAQ.
func TestProtectRefusalPrecedence(t *testing.T) {
	f := setup(t)
	f.seed()
	c, _ := f.box(true)
	count := 0
	refused := func(who, file, want string) {
		t.Helper()
		count++
		result := call(t, c, who, box.ToolProtect, box.ProtectArgs{Name: file})
		refusal(t, result, want)
		if _, ok := protectMetadata(t, result)[protocol.ProtectKey]; ok {
			t.Fatalf("refused protect carried an instruction")
		}
	}

	before := f.snapshot()
	f.d.SetFailing(true)
	refused(box.ActorPrefix, "../x", tools.NoUser)
	for _, file := range []string{"", ".", "..", "a/b", "../x", strings.Repeat("x", valid.MaxFileName+1), "x\x00"} {
		refused(box.ActorPrefix+bugs, file, box.InvalidFile)
	}
	refused(box.ActorPrefix+bugs, "ledger", store.Unreachable)
	f.d.SetFailing(false)
	f.unchanged(before)

	refused(box.ActorPrefix+"unknown", "ledger", tools.NoUser)
	f.unchanged(before)
	_, err := f.st.Lock(t.Context(), acme, bugs)
	must(t, err)
	before = f.snapshot()
	refused(box.ActorPrefix+bugs, "ledger", tools.NoUser)
	f.unchanged(before)

	ctx := t.Context()
	must(t, f.d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE accounts SET state = ? WHERE slug = ?", store.AccountRemoving, acme)
		return err
	}))
	before = f.snapshot()
	refused(box.ActorPrefix+daffy, "ledger", tools.NoUser)
	f.unchanged(before)

	// A previous release could place this 32-byte account slug.
	legacy := strings.Repeat("b", valid.MaxNewSlug+1)
	must(t, f.d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO names(name) VALUES (?)", legacy); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE accounts SET slug = ? WHERE slug = ?", legacy, beta); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE ssh_users SET account = ? WHERE account = ?", legacy, beta)
		return err
	}))
	before = f.snapshot()
	refused(box.ActorPrefix+elmer, "ledger", box.NoProtectedUser)
	f.unchanged(before)

	events := f.events()
	if len(events) != count {
		t.Fatalf("refused calls = %d, events = %+v", count, events)
	}
	for _, event := range events {
		if event.Name != "tool.called" {
			t.Errorf("unexpected event for a refused protect call: %+v", event)
		}
	}
}

// R-B71W-UC3V.
func TestProtectInstructionFitsWireBudget(t *testing.T) {
	for _, text := range []string{box.HostCannotProtect, box.ProtectDone, box.NoFile, box.NotRegular, box.HardLinked, box.ProtectFailed} {
		if len(text) > 1024 {
			t.Fatalf("protect answer has %d bytes, maximum 1024", len(text))
		}
	}

	f := setup(t)
	f.seed()
	ctx := t.Context()
	slug := strings.Repeat("a", valid.MaxNewSlug)
	must(t, f.d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO names(name) VALUES (?)", slug); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE accounts SET slug = ?, gid = ?, protected_uid = ? WHERE slug = ?", slug, int64(math.MaxInt64), int64(math.MaxInt64), beta); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE ssh_users SET account = ? WHERE account = ?", slug, beta)
		return err
	}))
	_, srv := f.box(false)
	// One byte per character with six encoded bytes; unlike NUL, the
	// control character here is valid in a bare name.
	name := strings.Repeat("\x01", valid.MaxFileName)
	quoted, err := json.Marshal(name)
	must(t, err)
	makeBody := func(id string) string {
		return `{"jsonrpc":"2.0","id":"` + id + `","method":"tools/call","params":{"name":"` + box.ToolProtect +
			`","arguments":{"name":` + string(quoted) + `}}}`
	}
	id := strings.Repeat("x", protocol.MaxBoxRequest-len(makeBody("")))
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", strings.NewReader(makeBody(id)))
	req.Header.Set("Content-Type", protocol.ContentJSON)
	req.Header.Set("X-User-Id", box.ActorPrefix+elmer)
	rec := httptest.NewRecorder()
	identity.Require(srv).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() > protocol.MaxBoxAnswer || rec.Body.Len()-len(id) > 38954 {
		t.Fatalf("protect answer status = %d, size = %d", rec.Code, rec.Body.Len())
	}
	var response struct {
		ID     string
		Result mcp.Result
	}
	must(t, json.Unmarshal(rec.Body.Bytes(), &response))
	refusal(t, response.Result, box.HostCannotProtect)
	var protect protocol.Protect
	must(t, json.Unmarshal(protectMetadata(t, response.Result)[protocol.ProtectKey], &protect))
	if response.ID != id || protect.Account != slug || protect.GID != math.MaxInt64 ||
		protect.UID != math.MaxInt64 || protect.Name != name {
		t.Fatal("protect instruction did not carry the boundary-sized fixture")
	}
}
