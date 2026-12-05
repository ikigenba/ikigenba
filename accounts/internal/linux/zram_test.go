package linux_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	zramUnitPath = "/etc/systemd/system/" + linux.ZramUnit
	zramReload   = "systemctl daemon-reload"
	zramEnabled  = "systemctl is-enabled " + linux.ZramUnit
	zramEnable   = "systemctl enable " + linux.ZramUnit
	zramRestart  = "systemctl restart " + linux.ZramUnit
	swapsPath    = "/proc/swaps"
	zramActive   = "Filename Type Size Used Priority\n/dev/zram0    partition 8192 0 100\n"
)

const wantZramScript = "#!/bin/sh\nset -e\nif grep -q '^/dev/zram0 ' /proc/swaps; then exit 0; fi\n" +
	"modprobe zram\nif [ \"$(cat /sys/block/zram0/disksize)\" = 0 ]; then\n" +
	"\tkb=$(sed -n 's/^MemTotal: *\\([0-9]*\\) kB$/\\1/p' /proc/meminfo)\n" +
	"\tsize=$((kb * 256))\n\tif [ \"$size\" -gt 4294967296 ]; then size=4294967296; fi\n" +
	"\techo \"$size\" > /sys/block/zram0/disksize\nfi\nmkswap /dev/zram0\nswapon -p 100 /dev/zram0\n"

const wantZramUnit = "[Unit]\nBefore=sshd.service\n\n[Service]\nType=oneshot\nRemainAfterExit=yes\n" +
	"ExecStart=/usr/local/libexec/ikigenba-zram\n\n[Install]\nWantedBy=multi-user.target\n"

func TestZramConstants(t *testing.T) {
	// R-I4ZB-2GYE
	const (
		script string        = linux.ZramScript
		unit   string        = linux.ZramUnit
		retry  time.Duration = linux.ZramRetry
		diag   string        = linux.DiagZram
	)
	if script != "/usr/local/libexec/ikigenba-zram" || unit != "ikigenba-zram.service" || retry != time.Hour {
		t.Errorf("zram constants = %q, %q, %v", script, unit, retry)
	}
	if diag == "" || strings.ContainsAny(diag, "\r\n") || diag == linux.DiagClaudeCode || diag == linux.DiagNode || diag == linux.DiagBrowser {
		t.Errorf("invalid diagnostic %q", diag)
	}
}

func TestApplyReconcilesZram(t *testing.T) {
	// R-I1BL-X5QB R-I2JI-AXH0
	f := newHardeningFixture(t)
	f.putPackageStamps(f.env.Now())
	state := protocol.DesiredState{DataVolume: "vol-12345678"}
	f.apply(state)
	f.expectFile(linux.ZramScript, wantZramScript, 0o755)
	f.expectFile(zramUnitPath, wantZramUnit, 0o644)

	f.put(swapsPath, zramActive, 0o644)
	stable := recordStableZramFixture(f, state)
	unitBefore := f.stat(zramUnitPath)
	scriptBefore := f.stat(linux.ZramScript)

	f.setMode(zramUnitPath, 0o600)
	f.setMode(linux.ZramScript, 0o600)
	f.commands = nil
	f.apply(state)
	f.expectMode(zramUnitPath, 0o644)
	f.expectMode(linux.ZramScript, 0o755)
	assertUnchanged(t, f.path(linux.ZramScript), scriptBefore)
	assertUnchanged(t, f.path(zramUnitPath), unitBefore)
	expectZramTrace(t, f.commands, stable, zramEnabled)

	f.put(linux.ZramScript, "old script", 0o755)
	f.commands = nil
	f.apply(state)
	f.expectFile(linux.ZramScript, wantZramScript, 0o755)
	expectZramTrace(t, f.commands, stable, zramEnabled)

	f.put(zramUnitPath, "old unit", 0o644)
	f.put(swapsPath, " /dev/zram0    partition 8192 0 100\n/dev/zram01    partition 8192 0 100\n"+
		strings.Repeat("\n", linux.MaxCapture)+zramActive, 0o644)
	f.answer = func(call string) (linux.Result, bool) {
		if call == zramReload {
			f.expectFile(linux.ZramScript, wantZramScript, 0o755)
			f.expectFile(zramUnitPath, wantZramUnit, 0o644)
		}
		return linux.Result{ExitCode: 31}, call == zramEnabled
	}
	f.commands = nil
	before := snapshotApplyHost(t, f.root)
	f.apply(state)
	expectZramTrace(t, f.commands, stable, zramReload, zramEnabled, zramEnable, zramRestart)
	assertHostChanges(t, before, snapshotApplyHost(t, f.root), []string{zramUnitPath})
}

func TestApplySecuresExistingZramFilesBeforeZramCommands(t *testing.T) {
	// R-KWQG-UW9Z R-I1BL-X5QB R-I2JI-AXH0 R-YRZI-BXSR
	f := newHardeningFixture(t)
	f.put(linux.ZramScript, wantZramScript, 0o755)
	f.put(zramUnitPath, wantZramUnit, 0o644)
	f.put(swapsPath, zramActive, 0o644)
	before := snapshotApplyHost(t, f.root)
	script := f.stat(linux.ZramScript)
	unit := f.stat(zramUnitPath)
	f.apply(protocol.DesiredState{DataVolume: "vol-12345678"})
	probe := slices.Index(f.commands, zramEnabled)
	if probe < 0 {
		t.Fatalf("missing %q: %v", zramEnabled, f.commands)
	}
	for _, path := range []string{linux.ZramScript, zramUnitPath} {
		chown := "chown --no-dereference root:root " + f.path(path)
		first := slices.Index(f.commands, chown)
		info := before[path]
		if info.uid == 0 && info.gid == 0 {
			if first >= 0 {
				t.Fatalf("ran %q on a root-owned file", chown)
			}
		} else if first < 0 || first >= probe || slices.Contains(f.commands[first+1:], chown) {
			t.Fatalf("expected exactly one %q before the zram commands: %v", chown, f.commands)
		}
	}
	assertUnchanged(t, f.path(linux.ZramScript), script)
	assertUnchanged(t, f.path(zramUnitPath), unit)
}

func TestApplyPacesZramFailures(t *testing.T) {
	// R-I2JI-AXH0 R-I3RE-OP7P
	cases := []struct {
		verb string
		want []string
	}{
		{"daemon-reload", []string{zramReload}},
		{"enable", []string{zramEnabled, zramEnable}},
		{"restart", []string{zramEnabled, zramRestart}},
	}
	for _, tc := range cases {
		t.Run(tc.verb, func(t *testing.T) {
			f := newHardeningFixture(t)
			var diagnostic bytes.Buffer
			now := f.env.Now()
			f.env.Now = func() time.Time { return now }
			f.env.Stderr = &diagnostic
			f.host = linux.New(f.env)
			f.putPackageStamps(now)
			f.put(swapsPath, zramActive, 0o644)
			state := protocol.DesiredState{DataVolume: "vol-12345678"}
			f.apply(state)
			stable := recordStableZramFixture(f, state)

			if tc.verb == "daemon-reload" {
				f.put(zramUnitPath, "obsolete", 0o644)
			}
			f.put(swapsPath, "Filename Type Size Used Priority\n", 0o644)
			result := linux.Result{ExitCode: 17, Stderr: []byte("failed\r\n")}
			f.answer = func(call string) (linux.Result, bool) {
				if tc.verb == "enable" && call == zramEnabled {
					return linux.Result{ExitCode: 11}, true
				}
				if call == tc.want[len(tc.want)-1] {
					now = now.Add(5 * time.Second)
					return result, true
				}
				return linux.Result{}, false
			}
			f.commands = nil
			f.apply(state)
			expectZramTrace(t, f.commands, stable, tc.want...)
			ended := now
			wantDiag := fmt.Sprintf("accountsd: %s: %s\n", linux.DiagZram,
				&linux.CommandError{Label: "systemctl " + tc.verb, Result: result})
			if diagnostic.String() != wantDiag {
				t.Fatalf("zram diagnostic = %q, want %q", diagnostic.String(), wantDiag)
			}

			f.put(linux.ZramScript, "script needs replacement", 0o755)
			f.setMode(zramUnitPath, 0o600)
			previousUnit := f.stat(zramUnitPath)
			now = ended.Add(linux.ZramRetry - time.Second)
			f.answer = func(call string) (linux.Result, bool) {
				if call == stable[0] {
					now = ended.Add(linux.ZramRetry)
				}
				return linux.Result{}, false
			}
			f.commands = nil
			f.apply(state)
			expectZramTrace(t, f.commands, stable)
			f.expectFile(linux.ZramScript, "script needs replacement", 0o755)
			f.expectFile(zramUnitPath, wantZramUnit, 0o600)
			assertUnchanged(t, f.path(zramUnitPath), previousUnit)
			if diagnostic.String() != wantDiag {
				t.Fatalf("paced apply emitted another diagnostic: %q", diagnostic.String())
			}

			f.answer, f.commands = nil, nil
			f.apply(state)
			expectZramTrace(t, f.commands, stable, zramReload, zramEnabled, zramRestart)
			f.expectFile(linux.ZramScript, wantZramScript, 0o755)
			f.expectFile(zramUnitPath, wantZramUnit, 0o644)
			f.commands = nil
			f.apply(state)
			expectZramTrace(t, f.commands, stable, zramEnabled, zramRestart)
			if diagnostic.String() != wantDiag {
				t.Fatalf("successful retries produced a diagnostic: %q", diagnostic.String())
			}
		})
	}
}

func recordStableZramFixture(f *hardeningFixture, state protocol.DesiredState) []string {
	f.t.Helper()
	f.commands = nil
	f.apply(state)
	return slices.Clone(f.commands)
}

func expectZramTrace(t *testing.T, commands, stable []string, want ...string) {
	t.Helper()
	i := slices.Index(stable, zramEnabled)
	if i < 0 || !slices.Contains(stable[i+1:], claudeKeyProbe) {
		t.Fatalf("quiescent zram and Claude parts missing or out of order: %v", stable)
	}
	expected := slices.Concat(stable[:i], want, stable[i+1:])
	if !slices.Equal(commands, expected) {
		t.Fatalf("Apply trace = %v, want %v", commands, expected)
	}
}
