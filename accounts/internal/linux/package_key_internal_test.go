package linux

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
)

func TestPackageKeyErrorIdentity(t *testing.T) {
	// R-FZ0X-53FY R-G08T-IV6N
	for _, tc := range []struct {
		name, keyPackage string
		part             packagePart
		want             error
		bytes            int
	}{
		{"Node wrong key", "gpg-pubkey-3af28a14", packageNode, ErrNodeKey, 1},
		{"Chrome wrong key", "gpg-pubkey-d38b4796", packageBrowser, ErrBrowserKey, 1},
		{"Node oversize", "gpg-pubkey-3af28a14", packageNode, machine.ErrTooLarge, MaxKeyBytes + 1},
		{"Chrome oversize", "gpg-pubkey-d38b4796", packageBrowser, machine.ErrTooLarge, MaxKeyBytes + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(Env{
				Root: t.TempDir(),
				Fetch: func(context.Context, string) (io.ReadCloser, error) {
					return io.NopCloser(strings.NewReader(strings.Repeat("x", tc.bytes))), nil
				},
				Execute: func(_ context.Context, c Command) (Result, error) {
					if c.Name != "gpg" || tc.bytes > MaxKeyBytes {
						t.Fatalf("unexpected key command %s %v", c.Name, c.Args)
					}
					return Result{Stdout: []byte("pub:fixture\nfpr:::::::::WRONG:\n")}, nil
				},
			})
			err := h.ensurePackageKey(t.Context(), tc.part, tc.keyPackage, true)
			if !errors.Is(err, tc.want) {
				t.Fatalf("key failure = %v, want %v", err, tc.want)
			}
		})
	}
}
