package linux_test

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestApplyReconcilesSlicesForCurrentMemory(t *testing.T) {
	// R-HXNW-RUI8 R-VOHU-E3DV
	f := newHardeningFixture(t)
	gid := fixtureFolderID(t)
	f.put("/etc/group", fmt.Sprintf("shell:x:990:alice,bob\ncitron:x:%d:alice,bob\nalice:x:20001:\nbob:x:20002:\n", gid), 0o644)
	f.put("/etc/passwd", fmt.Sprintf("citron:x:%d:%d::/srv/citron:/usr/sbin/nologin\n"+
		"alice:x:20001:20001::/home/alice:/bin/bash\nbob:x:20002:20002::/home/bob:/bin/bash\n", gid, gid), 0o644)
	f.put("/srv/citron/.git/config", "data", 0o600)
	f.put("/home/alice/file", "data", 0o600)
	f.put("/home/bob/file", "data", 0o600)
	state := protocol.DesiredState{
		DataVolume: "vol-12345678",
		Accounts:   []protocol.Account{{Slug: "citron", GID: gid, State: protocol.AccountActive}},
		Users: []protocol.User{
			{Name: "alice", Account: "citron", UID: 20001, State: protocol.UserActive},
			{Name: "bob", Account: "citron", UID: 20002, State: protocol.UserLocked},
		},
	}
	const unitDir = "/etc/systemd/system/"
	pool := unitDir + linux.PoolSlice
	account := unitDir + linux.AccountSlice("citron")
	alice := unitDir + linux.PersonSlice("citron", "alice")
	bob := unitDir + linux.PersonSlice("citron", "bob")
	const accountBody = "[Slice]\nCPUWeight=100\nMemoryHigh=%d\nMemoryMax=%d\nMemorySwapMax=%d\nTasksMax=512\n"
	const personBody = "[Slice]\nMemoryHigh=%d\nMemoryMax=%d\nMemorySwapMax=%d\nTasksMax=256\n"
	f.apply(state)
	poolBefore := f.stat(pool)

	const meminfo = "/proc/meminfo"
	cases := []struct {
		name, meminfo string
		memory        int64
		reload        bool
	}{
		{"resized", "MemTotal:       16777216 kB\n", 16 << 30, true},
		{"unaffected by suffix", "MemTotal:       16777216 kB\n" + strings.Repeat(" ", linux.MaxCapture), 16 << 30, false},
		{"small", "MemFree: 100 kB\nMemTotal: 3884916 kB\n", 3978153984, true},
		{"malformed", "MemTotal: not-a-number kB\n", 0, true},
		{"overflow", fmt.Sprintf("MemTotal: %d kB\n", math.MaxInt64/1024+1), 0, false},
		{"beyond capture", strings.Repeat("\n", linux.MaxCapture) + "MemTotal: 16777216 kB\n", 0, false},
		{"partial number", strings.Repeat("\n", linux.MaxCapture-len("MemTotal: 123")) + "MemTotal: 12345678 kB\n", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.t = t
			f.put(meminfo, tc.meminfo, 0o644)
			before := map[string]os.FileInfo{account: f.stat(account), alice: f.stat(alice), bob: f.stat(bob)}
			f.commands = nil
			limits := linux.SliceLimits(tc.memory)
			check := func() {
				f.expectFile(account, fmt.Sprintf(accountBody, limits.AccountHigh, limits.AccountMax, limits.AccountSwap), 0o644)
				for _, path := range []string{alice, bob} {
					f.expectFile(path, fmt.Sprintf(personBody, limits.UserHigh, limits.UserMax, limits.UserSwap), 0o644)
				}
			}
			f.observe = func(c linux.Command) {
				if c.Name == "systemctl" && slices.Equal(c.Args, []string{"daemon-reload"}) {
					check()
				}
			}
			f.apply(state)
			check()
			assertUnchanged(t, f.path(pool), poolBefore)
			reloads := 0
			for _, cmd := range f.commands {
				if cmd == "systemctl daemon-reload" {
					reloads++
				}
			}
			wantReloads := 0
			if tc.reload {
				wantReloads = 1
			} else {
				for path, info := range before {
					assertUnchanged(t, f.path(path), info)
				}
			}
			if reloads != wantReloads {
				t.Fatalf("daemon-reloads = %d, want %d (%v)", reloads, wantReloads, f.commands)
			}
		})
	}
}

func TestApplyRemovesDeletedUserSliceForFormerAccount(t *testing.T) {
	// R-HXNW-RUI8
	f := newHardeningFixture(t)
	state := protocol.DesiredState{DataVolume: "vol-12345678"}
	f.apply(state)
	former := "/etc/systemd/system/" + linux.PersonSlice("root", "retired")
	outside := "/etc/systemd/escape-rogue.slice"
	f.put(former, "remove", 0o644)
	f.put(outside, "keep", 0o644)
	f.commands = nil
	state.Users = []protocol.User{
		{Name: "retired", Account: "root", UID: 20001, State: protocol.UserDeleted},
		{Name: "rogue", Account: "unsafe/../../escape", UID: 20002, State: protocol.UserDeleted},
	}
	f.apply(state)
	f.expectAbsent(former)
	f.expectFile(outside, "keep", 0o644)
	reloads := 0
	for _, cmd := range f.commands {
		if cmd == "systemctl daemon-reload" {
			reloads++
		}
	}
	if reloads != 1 {
		t.Fatalf("daemon-reloads = %d after removing old slice, want 1 (%v)", reloads, f.commands)
	}
}
