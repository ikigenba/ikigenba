package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	// HomeAgentsFile is the instructions file at the top of a user's home.
	HomeAgentsFile = "AGENTS.md"
	// GeminiDir is Gemini CLI's directory relative to a user's home.
	GeminiDir = ".gemini"
	// GeminiLink is the path to Gemini CLI's link relative to a user's home.
	GeminiLink = GeminiDir + "/" + HomeAgentsFile
	// DiagShellFile introduces a failure to copy or set the mode of a shell startup file.
	DiagShellFile = "cannot install shell startup file"
)

func (h *Host) populateHome(ctx context.Context, user protocol.User, home string) (bool, error) {
	source := templateFiles(h.path(filepath.Join(CloneDir, "home")))
	var wroteAgents bool
	err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		target := filepath.Join(home, name)
		if err != nil {
			return hostError(target, err)
		}
		if name == "." {
			return nil
		}
		full := h.path(target)
		if _, err := os.Lstat(full); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return hostError(target, err)
			}
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			_, err := h.run(ctx, "runuser", "-u", user.Name, "--", "mkdir", "-m", "0755", full)
			return err
		}
		body, err := source.Open(name)
		if err != nil {
			return hostError(target, err)
		}
		defer func() { _ = body.Close() }()
		if err := h.teeAs(ctx, user.Name, full, machine.FillHome(body, user.Name, user.Account)); err != nil {
			return err
		}
		wroteAgents = wroteAgents || name == HomeAgentsFile
		_, err = h.run(ctx, "runuser", "-u", user.Name, "--", "chmod", "0644", full)
		return err
	})
	return wroteAgents, err
}

func (h *Host) linkGeminiAgents(ctx context.Context, user, home string) error {
	dir := filepath.Join(home, GeminiDir)
	link := filepath.Join(home, GeminiLink)
	info, err := os.Lstat(h.path(dir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, err := h.run(ctx, "runuser", "-u", user, "--", "mkdir", "-m", "0700", h.path(dir)); err != nil {
			return err
		}
	case err != nil:
		return hostError(dir, err)
	case !info.IsDir():
		return nil
	default:
		if _, err := os.Lstat(h.path(link)); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return hostError(link, err)
			}
			return nil
		}
	}
	_, err = h.run(ctx, "runuser", "-u", user, "--", "ln", "-s", "-T", filepath.Join(home, HomeAgentsFile), h.path(link))
	return err
}

func (h *Host) ensureShellFiles(ctx context.Context, user, home string) error {
	info, err := os.Lstat(h.path(home))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return hostError(home, err)
	case !info.IsDir():
		return nil
	}
	for _, filename := range []string{".bashrc", ".bash_profile", ".bash_logout"} {
		source := filepath.Join("/etc/skel", filename)
		info, err := os.Lstat(h.path(source))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return hostError(source, err)
		case !info.Mode().IsRegular():
			continue
		}
		target := filepath.Join(home, filename)
		if _, err := os.Lstat(h.path(target)); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return hostError(target, err)
			}
			continue
		}
		_, err = h.run(ctx, "runuser", "-u", user, "--", "cp", "-T", "--", h.path(source), h.path(target))
		if err == nil {
			_, err = h.run(ctx, "runuser", "-u", user, "--", "chmod", "0644", h.path(target))
		}
		if err != nil && h.env.Stderr != nil {
			line := strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error())
			_, _ = fmt.Fprintf(h.env.Stderr, "accountsd: %s: %s %s: %s\n", DiagShellFile, user, filename, line)
		}
	}
	return nil
}
