package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/sandbox/internal/seam"
)

// R-08X2-BFBI
func TestCommandExecRunsUseNoCaptureLimit(t *testing.T) {
	t.Run("up", func(t *testing.T) {
		f := newUpFixture(t, "auth", "dummy")
		code, out, diagnostic := f.run("up")
		if code != 0 {
			t.Fatalf("up failed: %d %q %q", code, out, diagnostic)
		}
		assertUnboundedRuns(t, f.calls)
	})
	t.Run("up redeploy", func(t *testing.T) {
		f := newUpFixture(t, "dummy")
		f.registry(registryApp{Name: "removed"})
		f.active = true
		f.put(filepath.Join(f.units, "sandbox-wip-removed.socket"), "unit", 0600)
		f.put(filepath.Join(f.units, "sandbox-wip-removed.service"), "unit", 0600)
		code, out, diagnostic := f.run("up")
		if code != 0 {
			t.Fatalf("up redeploy failed: %d %q %q", code, out, diagnostic)
		}
		assertUnboundedRuns(t, f.calls)
	})
	for _, args := range [][]string{{"url"}, {"down"}, {"wipe"}, {"ls"}, {"status"}, {"logs"}, {"token"}, {"token", "set"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newCoreFixture(t)
			coreReadyForCommand(f, args)
			var calls []seam.Cmd
			exec := f.deps.Exec
			f.deps.Exec = func(ctx context.Context, cmd seam.Cmd) (seam.Result, error) {
				calls = append(calls, cmd)
				if (args[0] == "down" || args[0] == "wipe") && cmd.Path == "systemctl" && cmd.Args[1] == "show" && cmd.Args[len(cmd.Args)-1] != "sandbox-wip-nginx.service" {
					// Cover the stop and reset-failed runs as well as state checks.
					return seam.Result{Stdout: []byte("failed\n")}, nil
				}
				return exec(ctx, cmd)
			}
			code, out, diagnostic := coreCall(t, args, f.deps)
			if code != 0 {
				t.Fatalf("%v failed: %d %q %q", args, code, out, diagnostic)
			}
			assertUnboundedRuns(t, calls)
		})
	}
}

func assertUnboundedRuns(t *testing.T, calls []seam.Cmd) {
	t.Helper()
	if len(calls) == 0 {
		t.Fatal("no runs reached the Exec fake")
	}
	for _, call := range calls {
		if call.Limit != 0 {
			t.Errorf("%s %q: Limit = %d, want 0", call.Path, call.Args, call.Limit)
		}
	}
}
