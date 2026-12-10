package linux_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestPackageAndClaudeFetchDeadlines(t *testing.T) {
	// R-VS5J-JELY
	f := newPackageFixture(t)
	node, browser := clientPackages[0], clientPackages[1]
	f.answer = func(call string) (linux.Result, bool) {
		switch call {
		case claudeKeyProbe, node.keyQuery(), browser.keyQuery():
			return linux.Result{ExitCode: 1}, true
		case "gpg --homedir " + f.path(linux.GnupgHome) + " --batch --show-keys --with-colons " + f.path(linux.ClaudeKeyFile):
			return hostAnswer("pub:claude\nfpr:::::::::" + linux.ClaudeKeyFingerprint + ":\n"), true
		}
		return f.installAnswers(call)
	}
	f.cycle()
	f.expectFetches(linux.ClaudeKeyURL, node.url, browser.url)
	if f.stderr.Len() != 0 {
		t.Fatalf("package diagnostics = %q", f.stderr.String())
	}
	f.resetCycle()
	if _, err := f.host.Inspect(t.Context(), protocol.DesiredState{}); err != nil {
		t.Fatal(err)
	}
	f.expectFetches()
}

func TestBackupPassesUseInstallerFetches(t *testing.T) {
	// R-VS5J-JELY
	f := newBackupPassFixture(t)
	f.put("/srv/acme/data/app.db", walSQLite, 0o600)
	for _, path := range []string{linux.ResticPath, linux.LitestreamPath} {
		if err := os.Remove(f.path(path)); err != nil {
			t.Fatal(err)
		}
	}
	var fetches []string
	f.env.Fetch = func(ctx context.Context, url string) (io.ReadCloser, error) {
		checkPackageDeadline(ctx, t, linux.InstallTimeout)
		fetches = append(fetches, url)
		return nil, errors.New("fixture installer failure")
	}
	f.host = linux.New(f.env)
	if err := f.host.Stream(t.Context(), f.state); err == nil {
		t.Fatal("Stream ignored installer failure")
	}
	if err := f.host.Backup(t.Context(), f.state); err == nil {
		t.Fatal("Backup ignored installer failure")
	}
	want := []string{
		fmt.Sprintf("https://github.com/benbjohnson/litestream/releases/download/v%[1]s/litestream-%[1]s-linux-arm64.tar.gz", linux.LitestreamVersion),
		fmt.Sprintf("https://github.com/restic/restic/releases/download/v%[1]s/restic_%[1]s_linux_arm64.bz2", linux.ResticVersion),
	}
	if !slices.Equal(fetches, want) {
		t.Fatalf("backup pass fetches = %v, want %v", fetches, want)
	}
}

func TestPackageFailureWithNilDiagnosticSink(t *testing.T) {
	// R-VS5J-JELY R-XDGT-IMGL
	f := newPackageFixture(t)
	node, browser := clientPackages[0], clientPackages[1]
	f.env.Stderr = nil
	f.host = linux.New(f.env)
	f.answer = func(call string) (linux.Result, bool) {
		return linux.Result{ExitCode: 7}, call == claudeKeyProbe || call == node.keyQuery() || call == browser.keyQuery()
	}
	capture, err := os.CreateTemp(t.TempDir(), "output-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = capture.Close() }()
	func() {
		stdout, stderr := os.Stdout, os.Stderr
		defer func() { os.Stdout, os.Stderr = stdout, stderr }()
		os.Stdout, os.Stderr = capture, capture
		f.cycle()
	}()
	info, err := capture.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if bytes := info.Size(); bytes != 0 {
		t.Fatalf("Apply wrote %d bytes to process output with a nil diagnostic sink", bytes)
	}
	f.expectFetches()
	expectPackageOrder(t, f.commands, claudeKeyProbe, node.keyQuery(), browser.keyQuery())
}
