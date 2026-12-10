package seam

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"testing"
)

// R-BGTU-4C4L R-BI1Q-I3VA R-BJ9M-VVLZ
func TestExactPublicFields(t *testing.T) {
	command := Cmd{"/bin/sh", []string{"-c", "printf ab"}, t.TempDir(), []string{"SANDBOX_TEST_ENV=explicit"}, 1}
	result := Result{[]byte("a"), []byte("a"), 0, true}
	deps := Deps{command.Dir, 1000, func(string) string { return "value" }, Exec, Stream, Request}
	// Struct conversions require matching field names, types, and order.
	var (
		_ = struct {
			Path  string
			Args  []string
			Dir   string
			Env   []string
			Limit int
		}(command)
		_ = struct {
			Stdout   []byte
			Output   []byte
			ExitCode int
			Overflow bool
		}(result)
		_ = struct {
			Dir     string
			EUID    int
			Getenv  func(string) string
			Exec    Runner
			Stream  StreamRunner
			Request Requester
		}(deps)
	)
	got, err := deps.Exec(context.Background(), command)
	if err != nil || string(got.Stdout) != string(result.Stdout) || string(got.Output) != string(result.Output) || got.ExitCode != result.ExitCode || got.Overflow != result.Overflow {
		t.Fatalf("got %+v, %v, want %+v", got, err, result)
	}
	if _, err := deps.Stream(context.Background(), command, io.Discard); err != nil {
		t.Fatal(err)
	}
	if deps.Dir != command.Dir || deps.EUID != 1000 || deps.Getenv("HOME") != "value" {
		t.Fatal("public dependency fields changed")
	}
}

// R-BKHJ-9NCO R-BXWF-H4IB
func TestRequesterMissingSocket(t *testing.T) {
	var request Requester = Request
	deps := Deps{Request: request}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://auth/check", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := deps.Request(filepath.Join(t.TempDir(), "missing"), req)
	if resp != nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}
	if resp != nil || err == nil {
		t.Fatalf("missing socket returned response %v, error %v", resp, err)
	}
}
