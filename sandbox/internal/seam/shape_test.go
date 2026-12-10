package seam

import (
	"context"
	"io"
	"testing"
)

// R-L2PB-PCQ0 R-Y0FV-28L8 R-Y43K-7JTB
func TestExactPublicFields(t *testing.T) {
	command := Cmd{"/bin/true", []string{}, t.TempDir(), []string{"SANDBOX_TEST_ENV=explicit"}}
	result := Result{[]byte("stdout"), []byte("output"), 0}
	deps := Deps{command.Dir, 1000, func(string) string { return "value" }, Exec, Stream}
	// Struct conversions require matching field names, types, and order.
	var (
		_ = struct {
			Path string
			Args []string
			Dir  string
			Env  []string
		}(command)
		_ = struct {
			Stdout   []byte
			Output   []byte
			ExitCode int
		}(result)
		_ = struct {
			Dir    string
			EUID   int
			Getenv func(string) string
			Exec   Runner
			Stream StreamRunner
		}(deps)
	)
	if len(command.Env) != 1 || command.Env[0] != "SANDBOX_TEST_ENV=explicit" {
		t.Fatal("command environment field changed")
	}
	if command.Path != "/bin/true" || len(command.Args) != 0 || command.Dir != deps.Dir || string(result.Stdout) != "stdout" || string(result.Output) != "output" || result.ExitCode != 0 || deps.EUID != 1000 || deps.Getenv("HOME") != "value" {
		t.Fatal("public fields changed")
	}
	if _, err := deps.Exec(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if _, err := deps.Stream(context.Background(), command, io.Discard); err != nil {
		t.Fatal(err)
	}
}
