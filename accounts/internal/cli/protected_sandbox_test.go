package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/box"
	"github.com/ikigenba/ikigenba/accounts/internal/boxmcp"
	"github.com/ikigenba/ikigenba/accounts/internal/cli"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/sim"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
)

// R-IN9X-6S20.
func TestSandboxProtectThroughBox(t *testing.T) {
	const hostName, account, member = "host01", "acme", "alice"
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
	run.call(tools.ToolAddUser, tools.UserKeyArgs{Account: account, User: member, Key: validKey()}, nil)
	readHost()
	wanted := host.Version
	driveUntil(t, clock, func() bool {
		readHost()
		return host.Applied >= wanted
	})

	boxDir := filepath.Join(dir, "state", "box")
	socket := filepath.Join(boxDir, member)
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
		line := strings.TrimSuffix(string(body), "\n")
		return strings.HasPrefix(line, member+"\t") && strings.HasSuffix(line, "\t"+sim.StatusServed+"\t"+socket)
	})

	outcomes := []struct {
		name, text string
		isError    bool
	}{
		{"ledger", box.ProtectDone, false},
		{protocol.ProtectNoFile, box.NoFile, true},
		{protocol.ProtectNotRegular, box.NotRegular, true},
		{protocol.ProtectHardLinked, box.HardLinked, true},
		{protocol.ProtectFailed, box.ProtectFailed, true},
	}
	for _, want := range outcomes {
		clock.advance(2 * time.Second)
		reply := sandboxBoxCall(t, socket, box.ToolProtect, box.ProtectArgs{Name: want.name})
		if reply.IsError != want.isError || len(reply.Text) != 1 ||
			reply.Text[0].Type != "text" || reply.Text[0].Text != want.text {
			t.Fatalf("protect %q answered %s", want.name, reply.body)
		}
	}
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
	if err := json.Unmarshal(output.Bytes(), &wire); err != nil || wire.ID != 1 || wire.Error != nil || len(wire.Result.Text) == 0 {
		t.Fatalf("%s reply = %s (%v)", tool, output.Bytes(), err)
	}
	wire.Result.body = output.Bytes()
	return wire.Result
}
