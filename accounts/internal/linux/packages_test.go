package linux_test

import (
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
)

func TestNodePackagePins(t *testing.T) {
	// R-FP9Q-2XIE
	if _, ok := any(linux.NodeLine).(int); !ok {
		t.Fatalf("NodeLine defaults to %T, want int", linux.NodeLine)
	}
	const nodeLine uint8 = linux.NodeLine
	const signedNodeLine int8 = linux.NodeLine
	const keyURL, fingerprint string = linux.NodeKeyURL, linux.NodeKeyFingerprint
	const keyFile, stamp string = linux.NodeKeyFile, linux.NodeStamp
	if nodeLine != 26 || signedNodeLine != 26 || keyURL != "https://rpm.nodesource.com/gpgkey/ns-operations-public.key" ||
		fingerprint != "242B813831AF09562B6C46F76B88DA4E3AF28A14" ||
		keyFile != "/var/lib/accountsd/nodesource.asc" || stamp != "/var/lib/accountsd/nodejs-upgraded" {
		t.Fatal("unexpected Node package pins")
	}
}

func TestChromePackagePins(t *testing.T) {
	// R-FQHM-GP93
	const keyURL, fingerprint string = linux.ChromeKeyURL, linux.ChromeKeyFingerprint
	const keyFile, stamp string = linux.ChromeKeyFile, linux.ChromeStamp
	const chromium, chrome string = linux.ChromiumPath, linux.ChromeBinary
	if keyURL != "https://dl.google.com/linux/linux_signing_key.pub" ||
		fingerprint != "EB4C1BFD4F042F6DDDCCEC917721F63BD38B4796" ||
		keyFile != "/var/lib/accountsd/google-chrome.asc" || stamp != "/var/lib/accountsd/google-chrome-upgraded" ||
		chromium != "/usr/local/bin/chromium" || chrome != "/usr/bin/google-chrome" {
		t.Fatal("unexpected Chrome package pins")
	}
}

func TestPackageIntervals(t *testing.T) {
	// R-FRPI-UGZS
	const interval, retry = linux.PackageUpgradeInterval, linux.PackageRetry
	for _, pair := range []struct {
		got  any
		want time.Duration
	}{
		{interval, 24 * time.Hour},
		{retry, time.Hour},
	} {
		duration, ok := pair.got.(time.Duration)
		if !ok || duration != pair.want {
			t.Errorf("interval is %v (%T), want %v (time.Duration)", pair.got, pair.got, pair.want)
		}
	}
}

func TestPackageDiagnostics(t *testing.T) {
	// R-FSXF-88QH
	const _, _ string = linux.DiagNode, linux.DiagBrowser
	reserved := []error{
		nil, linux.ErrClaudeKey, machine.ErrNoDataVolume, machine.ErrDigestMismatch, machine.ErrNotExecutable,
		machine.ErrTooLarge, machine.ErrIdentity, machine.ErrInvalidState, machine.ErrNotSynced, machine.ErrNoSnapshot,
	}
	for _, keyError := range []*error{&linux.ErrNodeKey, &linux.ErrBrowserKey} {
		if slices.Contains(reserved, *keyError) {
			t.Errorf("package key error %v is nil or matches another error", *keyError)
		}
		reserved = append(reserved, *keyError)
	}
}
