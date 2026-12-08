package machine_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// R-IZGX-0HGY R-IOHT-KJSP
func TestMemoryProtectOutcomesAndState(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m := fixedMachine()
	s := backupState()
	apply(t, m, s)
	before := m.State()
	report := inspect(t, m, s)
	cases := map[string]string{
		"ledger":                   protocol.ProtectDone,
		"":                         protocol.ProtectDone,
		protocol.ProtectNoFile:     protocol.ProtectNoFile,
		protocol.ProtectNotRegular: protocol.ProtectNotRegular,
		protocol.ProtectHardLinked: protocol.ProtectHardLinked,
		protocol.ProtectFailed:     protocol.ProtectFailed,
	}
	var calls sync.WaitGroup
	throughInterface := machine.Machine(m)
	for name, want := range cases {
		calls.Go(func() {
			if got := throughInterface.Protect(ctx, protocol.Account{}, name); got != want {
				t.Errorf("Protect(%q) = %q, want %q", name, got, want)
			}
		})
	}
	calls.Wait()
	if got := m.State(); !reflect.DeepEqual(got, before) {
		t.Errorf("Protect changed State: %+v", got)
	}
	if got := inspect(t, m, s); !reflect.DeepEqual(got, report) {
		t.Errorf("Protect changed Inspect: %+v", got)
	}
}

// R-IZGX-0HGY
func TestMemoryProtectReturnsWhileApplyAndInspectAreHeld(t *testing.T) {
	var workers sync.WaitGroup
	defer workers.Wait()
	sleeping, inspecting := make(chan struct{}), make(chan struct{})
	releaseApply, releaseInspect := make(chan struct{}), make(chan struct{})
	finishApply := sync.OnceFunc(func() { close(releaseApply) })
	finishInspect := sync.OnceFunc(func() { close(releaseInspect) })
	defer finishApply()
	defer finishInspect()
	var holdClock atomic.Bool
	m := machine.NewMemory(machine.MemoryConfig{
		Now: func() time.Time {
			if holdClock.Swap(false) {
				close(inspecting)
				<-releaseInspect
			}
			return fixtureTime
		},
		Sleep: func(context.Context, time.Duration) {
			close(sleeping)
			<-releaseApply
		},
	})
	s := backupState()
	run := func(work func() error) {
		workers.Go(func() {
			if err := work(); err != nil {
				t.Error(err)
			}
		})
	}
	run(func() error { return m.Apply(t.Context(), s) })
	<-sleeping
	holdClock.Store(true)
	run(func() error {
		_, err := m.Inspect(t.Context(), s)
		return err
	})
	<-inspecting

	run(func() error { return m.Stream(t.Context(), s) })
	run(func() error { return m.Backup(t.Context(), s) })
	run(func() error { return m.Relieve(t.Context(), s) })
	run(func() error {
		binary := []byte{0x7f, 'E', 'L', 'F'}
		digest := fmt.Sprintf("%s%x", protocol.DigestPrefix, sha256.Sum256(binary))
		return m.InstallDaemon(t.Context(), bytes.NewReader(binary), digest)
	})
	run(func() error { m.State(); return nil })

	names := []string{"ledger", protocol.ProtectNoFile, protocol.ProtectNotRegular, protocol.ProtectHardLinked, protocol.ProtectFailed}
	outcomes := make(chan string, len(names))
	for _, name := range names {
		workers.Go(func() { outcomes <- m.Protect(t.Context(), s.Accounts[0], name) })
	}
	got := make(map[string]int)
	timeout := time.After(5 * time.Second)
	for range names {
		select {
		case outcome := <-outcomes:
			got[outcome]++
		case <-timeout:
			t.Fatalf("Protect waited for Apply or Inspect, outcomes so far: %v", got)
		}
	}
	finishInspect()
	finishApply()
	workers.Wait()
	for _, want := range []string{protocol.ProtectDone, protocol.ProtectNoFile, protocol.ProtectNotRegular, protocol.ProtectHardLinked, protocol.ProtectFailed} {
		if got[want] != 1 {
			t.Errorf("Protect returned %q %d times, want once", want, got[want])
		}
	}
}
