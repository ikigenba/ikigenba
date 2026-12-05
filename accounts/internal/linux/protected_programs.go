package linux

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

type programOutcome struct {
	reason string
	digest programDigest
	held   bool
}

func (h *Host) programSource(ctx context.Context, users []protocol.User, a protocol.Account, p protocol.Program) (user, source, reason string, err error) {
	if valid.ProgramName(p.Data) != nil {
		return "", "", protocol.ReasonFailed, nil
	}
	for _, candidate := range users {
		if candidate.UID == p.SourceUID && candidate.Account == a.Slug && candidate.State == protocol.UserActive {
			user = candidate.Name
			break
		}
	}
	if user == "" || valid.SourcePath(user, p.SourcePath) != nil {
		return "", "", protocol.ReasonNoSource, nil
	}
	if p.Group != a.Slug+"_"+p.Name || !slices.ContainsFunc(a.Groups, func(g protocol.Group) bool { return g.Name == p.Group }) {
		return "", "", protocol.ReasonNoGroup, nil
	}
	_, found, err := h.protectedGroupID(p.Group)
	if err != nil {
		return "", "", "", err
	}
	if !found {
		return "", "", protocol.ReasonNoGroup, nil
	}
	realpath, err := h.query(ctx, Command{Name: "runuser", Args: []string{"-u", user, "--", "realpath", "-e", "-z", "--", h.path(p.SourcePath)}})
	if err != nil {
		return "", "", "", err
	}
	resolved, ok := strings.CutSuffix(string(realpath.Stdout), "\x00")
	if realpath.ExitCode != 0 || !ok || resolved == "" || strings.ContainsRune(resolved, '\x00') || len(realpath.Stdout) >= MaxCapture {
		return "", "", protocol.ReasonNoSource, nil
	}
	if !strings.HasPrefix(resolved, h.path(filepath.Join("/home", user))+"/") {
		return "", "", protocol.ReasonOutsideHome, nil
	}
	stat, err := h.query(ctx, Command{Name: "runuser", Args: []string{"-u", user, "--", "stat", "--printf=%F", "--", resolved}})
	if err != nil {
		return "", "", "", err
	}
	if stat.ExitCode != 0 {
		return "", "", protocol.ReasonNoSource, nil
	}
	if kind := string(stat.Stdout); kind != "regular file" && kind != "regular empty file" {
		return "", "", protocol.ReasonNotRegular, nil
	}
	return user, resolved, "", nil
}

func (h *Host) installProgram(ctx context.Context, users []protocol.User, a protocol.Account, p protocol.Program, path string) (outcome programOutcome, err error) {
	user, source, reason, err := h.programSource(ctx, users, a, p)
	if err != nil || reason != "" {
		return programOutcome{reason: reason}, err
	}
	bin := filepath.Join(path, "bin")
	staging := filepath.Join(bin, "."+p.Name+".new")
	if err := h.removeProtectedTree(ctx, staging); err != nil {
		return programOutcome{}, err
	}
	file, err := os.OpenFile(h.path(staging), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return programOutcome{}, hostError(staging, err)
	}
	defer func() {
		_ = file.Close()
		_, cleanupErr := h.remove(staging)
		err = errors.Join(err, cleanupErr)
	}()
	hash := sha256.New()
	stream := cappedProgramWriter{output: io.MultiWriter(file, hash)}
	command := Command{Name: "runuser", Args: []string{"-u", user, "--", "dd", "if=" + source, "iflag=nonblock,count_bytes",
		"bs=" + strconv.Itoa(ProgramBlock), "count=" + strconv.Itoa(protocol.MaxProgramBytes+1), "status=none"}, Stdout: &stream}
	result, commandErr := h.query(ctx, command)
	if stream.err != nil {
		return programOutcome{}, hostError(staging, stream.err)
	}
	if commandErr != nil {
		return programOutcome{}, commandErr
	}
	if result.ExitCode != 0 {
		return programOutcome{reason: protocol.ReasonNoSource}, nil
	}
	if stream.count > protocol.MaxProgramBytes {
		return programOutcome{reason: protocol.ReasonTooLarge}, nil
	}
	if err := file.Sync(); err != nil {
		return programOutcome{}, hostError(staging, err)
	}
	if err := file.Close(); err != nil {
		return programOutcome{}, hostError(staging, err)
	}
	destination := filepath.Join(bin, p.Name)
	if err := h.finishProgramInstall(ctx, a, p, path, staging, destination); err != nil {
		return programOutcome{}, err
	}
	info, err := os.Lstat(h.path(destination))
	if err != nil {
		return programOutcome{}, hostError(destination, err)
	}
	if !info.Mode().IsRegular() {
		return programOutcome{}, hostError(destination, fs.ErrInvalid)
	}
	return programOutcome{digest: programDigest{programFile: programFileAt(info), digest: hex.EncodeToString(hash.Sum(nil))}}, nil
}

type cappedProgramWriter struct {
	output io.Writer
	count  int
	err    error
}

func (writer *cappedProgramWriter) Write(p []byte) (int, error) {
	if writer.err != nil {
		return 0, writer.err
	}
	keep := min(len(p), protocol.MaxProgramBytes+1-writer.count)
	n, err := writer.output.Write(p[:keep])
	writer.count += n
	if err != nil {
		writer.err = err
		return n, err
	}
	return len(p), nil
}

func (h *Host) finishProgramInstall(ctx context.Context, a protocol.Account, p protocol.Program, path, staging, destination string) error {
	data := filepath.Join(path, "data", p.Data)
	info, err := h.protectedEntry(data)
	if err != nil {
		return err
	}
	protected := "_" + a.Slug
	if info == nil {
		if err := os.Mkdir(h.path(data), 0o700); err != nil {
			return hostError(data, err)
		}
		if _, err := h.run(ctx, "chown", "--no-dereference", protected+":"+protected, h.path(data)); err != nil {
			return err
		}
	} else if !info.IsDir() {
		return hostError(data, fs.ErrInvalid)
	}
	if _, err := h.run(ctx, "chown", "--no-dereference", protected+":"+p.Group, h.path(staging)); err != nil {
		return err
	}
	if _, err := h.run(ctx, "chmod", "04750", h.path(staging)); err != nil {
		return err
	}
	_, err = h.run(ctx, "mv", "-T", "--", h.path(staging), h.path(destination))
	return err
}

func (h *Host) removeProgram(ctx context.Context, backup *protocol.Backup, a protocol.Account, p protocol.Program, path string) (programOutcome, error) {
	if valid.ProgramName(p.Data) != nil {
		return programOutcome{reason: protocol.ReasonFailed}, nil
	}
	binary := filepath.Join(path, "bin", p.Name)
	if slices.ContainsFunc(a.Programs, func(other protocol.Program) bool {
		return other.Name != p.Name && other.State != protocol.ProgramRemoving && other.Data == p.Data
	}) {
		_, err := h.remove(binary)
		return programOutcome{}, err
	}
	data := filepath.Join(path, "data", p.Data)
	info, err := h.protectedEntry(data)
	if err != nil {
		return programOutcome{}, err
	}
	recordPath := protectedBackupRecord(a.Slug, p.Data)
	if !p.Discard && info != nil {
		record, _ := h.readProtectedBackupRecord(a.Slug, p.Data)
		if record != removalDone(p.Generation) {
			_, hasCredentials := accountBackupCredentials(backup, a.Slug)
			if !backupReady(backup) || !hasCredentials || strings.HasPrefix(record, "failed "+strconv.FormatInt(p.Generation, 10)+" ") {
				return programOutcome{reason: protocol.ReasonNotBackedUp}, nil
			}
			return programOutcome{held: true}, nil
		}
	}
	if _, err := h.remove(binary); err != nil {
		return programOutcome{}, err
	}
	removing := filepath.Join(path, "data", "."+p.Data+".remove")
	if err := h.removeProtectedTree(ctx, removing); err != nil {
		return programOutcome{}, err
	}
	if info != nil {
		if err := os.Rename(h.path(data), h.path(removing)); err != nil {
			return programOutcome{}, hostError(data, err)
		}
		if err := h.removeProtectedTree(ctx, removing); err != nil {
			return programOutcome{}, err
		}
	}
	if err := h.backupDirectory(filepath.Dir(recordPath), "", false); err != nil {
		return programOutcome{}, err
	}
	_, err = h.remove(recordPath)
	return programOutcome{}, err
}
