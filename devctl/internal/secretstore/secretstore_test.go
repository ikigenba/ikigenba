package secretstore

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/devctl/internal/seam"
)

func TestLookupAPI(t *testing.T) {
	// R-QYJ0-WR59
	_ = []func(context.Context, seam.Deps, string) (string, error){Lookup}

	_ = NoValueError(struct{ Name string }{})
	err := &NoValueError{Name: "CRM_API_KEY"}
	if got, want := err.Error(), "no value for 'CRM_API_KEY' in the secret store or the environment"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestLookupPrefersEnvironment(t *testing.T) {
	// R-R0YT-OAMN
	var gotName string
	calledExec := false
	deps := seam.Deps{
		Getenv: func(name string) string {
			gotName = name
			return "environment-value\r\n\n"
		},
		Exec: func(context.Context, seam.Cmd) (seam.Result, error) {
			calledExec = true
			return seam.Result{}, nil
		},
	}
	got, err := Lookup(context.Background(), deps, "CRM_API_KEY")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got != "environment-value" {
		t.Fatalf("Lookup value = %q, want %q", got, "environment-value")
	}
	if gotName != "CRM_API_KEY" {
		t.Fatalf("Getenv name = %q, want CRM_API_KEY", gotName)
	}
	if calledExec {
		t.Fatal("Lookup called Exec for a nonempty environment value")
	}
}

func TestLookupFallsBackToSecretStore(t *testing.T) {
	// R-R4MI-TLUQ
	tests := []struct {
		name        string
		result      seam.Result
		runnerErr   error
		want        string
		wantNoValue bool
		wantWrapped error
	}{
		{name: "value", result: seam.Result{Stdout: []byte("stored-value\n\n")}, want: "stored-value"},
		{name: "empty output", result: seam.Result{}, wantNoValue: true},
		{name: "newline-only output", result: seam.Result{Stdout: []byte("\r\n")}, wantNoValue: true},
		{name: "nonzero exit", result: seam.Result{Stdout: []byte("ignored"), ExitCode: 1}, wantNoValue: true},
		{name: "runner error", runnerErr: errors.New("cannot execute"), wantWrapped: errors.New("cannot execute")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var commands []seam.Cmd
			deps := seam.Deps{
				Dir: "/checkout/app",
				Getenv: func(name string) string {
					if name != "CRM_API_KEY" {
						t.Fatalf("Getenv name = %q, want CRM_API_KEY", name)
					}
					return "\n"
				},
				Exec: func(_ context.Context, command seam.Cmd) (seam.Result, error) {
					commands = append(commands, command)
					if test.runnerErr != nil {
						return seam.Result{}, test.runnerErr
					}
					return test.result, nil
				},
			}

			got, err := Lookup(context.Background(), deps, "CRM_API_KEY")
			if got != test.want {
				t.Fatalf("Lookup value = %q, want %q", got, test.want)
			}
			if len(commands) != 1 {
				t.Fatalf("Exec calls = %d, want 1", len(commands))
			}
			wantCommand := seam.Cmd{
				Path: "secret",
				Args: []string{"get", "CRM_API_KEY"},
				Dir:  "/checkout/app",
			}
			if !reflect.DeepEqual(commands[0], wantCommand) {
				t.Fatalf("command = %#v, want %#v", commands[0], wantCommand)
			}

			var noValue *NoValueError
			switch {
			case test.wantNoValue:
				if !errors.As(err, &noValue) || noValue.Name != "CRM_API_KEY" {
					t.Fatalf("error = %v, want *NoValueError for CRM_API_KEY", err)
				}
			case test.wantWrapped != nil:
				if err == nil || !strings.HasPrefix(err.Error(), "secret: ") || !strings.Contains(err.Error(), "cannot execute") {
					t.Fatalf("error = %v, want wrapped secret error", err)
				}
			case err != nil:
				t.Fatalf("Lookup: %v", err)
			}
		})
	}
}
