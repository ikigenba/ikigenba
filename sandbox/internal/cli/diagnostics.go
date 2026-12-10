package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/ikigenba/ikigenba/sandbox/internal/seam"
)

func printedName(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < 32 || c == 127 {
			fmt.Fprintf(&b, "\\x%02x", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (r *invocation) diagnostic(message string) int {
	if _, err := fmt.Fprintf(r.stderr, "sandbox: %s\n", message); err != nil {
		return 1
	}
	return 2
}
func (r *invocation) runnerError(action string, err error) int {
	if _, writeErr := fmt.Fprintf(r.stderr, "sandbox: %s: ", action); writeErr == nil {
		_ = writeOutsideText(r, err.Error(), false)
	}
	return 1
}
func (r *invocation) externalFailure(action string, result seam.Result, detail string) int {
	if _, err := fmt.Fprintf(r.stderr, "sandbox: %s: exit status %d\n", action, result.ExitCode); err != nil {
		return 1
	}
	if len(result.Output) > 0 {
		if err := writeQuotedBlock(r, result.Output); err != nil {
			return 1
		}
	}
	if detail != "" {
		if _, err := fmt.Fprintf(r.stderr, "\n%s\n", strings.TrimSuffix(detail, "\n")); err != nil {
			return 1
		}
	}
	return 1
}

type outsideText interface {
	string | []byte
}

func writeQuotedBlock[T outsideText](r *invocation, text T) error {
	return writeOutsideText(r, text, true)
}

// Match on the original bytes before quoting or escaping them. The fixed
// buffer holds only formatted bytes, including any replacement markers.
func writeOutsideText[T outsideText](r *invocation, text T, quote bool) error {
	// Use a private buffer even when the caller provides a buffered writer.
	w := bufio.NewWriter(struct{ io.Writer }{r.stderr})
	if quote {
		if _, err := w.WriteString("\n> "); err != nil {
			return err
		}
	}
	const hex = "0123456789abcdef"
	escape := [4]byte{'\\', 'x'}
	endOfLine := false
	for len(text) > 0 {
		if quote && endOfLine {
			if _, err := w.WriteString("> "); err != nil {
				return err
			}
		}
		longest := longestProtectedPrefix(text, r.protectedValues)
		if longest > 0 {
			if _, err := w.WriteString("[secret]"); err != nil {
				return err
			}
			text = text[longest:]
			endOfLine = false
			continue
		}

		c := text[0]
		text = text[1:]
		endOfLine = c == '\n'
		if !quote && (c < 32 || c == 127) {
			escape[2], escape[3] = hex[c>>4], hex[c&15]
			if _, err := w.Write(escape[:]); err != nil {
				return err
			}
		} else if err := w.WriteByte(c); err != nil {
			return err
		}
	}
	if !quote || !endOfLine {
		if err := w.WriteByte('\n'); err != nil {
			return err
		}
	}
	return w.Flush()
}

func longestProtectedPrefix[T outsideText](text T, values []string) int {
	longest := 0
	for _, value := range values {
		if len(value) > longest && hasOutsidePrefix(text, value) {
			longest = len(value)
		}
	}
	return longest
}

func hasOutsidePrefix[T outsideText](text T, prefix string) bool {
	if len(text) < len(prefix) {
		return false
	}
	for n := range len(prefix) {
		if text[n] != prefix[n] {
			return false
		}
	}
	return true
}

type externalRunFailure struct {
	action string
	result seam.Result
	err    error
}

func (f externalRunFailure) Error() string {
	if f.err != nil {
		return f.action + ": " + f.err.Error()
	}
	return fmt.Sprintf("%s: exit status %d", f.action, f.result.ExitCode)
}

func (r *invocation) fileError(path string, err error) int {
	var pe *fs.PathError
	var le *os.LinkError
	if errors.As(err, &pe) {
		err = pe.Err
	} else if errors.As(err, &le) {
		err = le.Err
	}
	if _, writeErr := fmt.Fprintf(r.stderr, "sandbox: %s: %s\n", path, err.Error()); writeErr != nil {
		return 1
	}
	return 1
}
