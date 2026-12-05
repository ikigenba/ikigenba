package linux

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

type programFile struct {
	size, mtime int64
	inode       uint64
}

type programDigest struct {
	programFile
	digest string
}

type programRecord struct {
	programDigest
	generation int64
	reason     string
}

func programFileAt(info fs.FileInfo) programFile {
	return programFile{size: info.Size(), mtime: info.ModTime().UnixNano(), inode: info.Sys().(*syscall.Stat_t).Ino}
}

func parseProgramRecord(line string) (string, programRecord, bool) {
	var record programRecord
	fields := strings.Split(line, " ")
	if len(fields) != 7 || valid.ProgramName(fields[0]) != nil {
		return "", record, false
	}
	generation, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || generation < 0 {
		return "", record, false
	}
	switch fields[2] {
	case "-":
	case protocol.ReasonFailed, protocol.ReasonNoSource, protocol.ReasonNoGroup, protocol.ReasonNotRegular,
		protocol.ReasonOutsideHome, protocol.ReasonTooLarge, protocol.ReasonNotBackedUp:
		record.reason = fields[2]
	default:
		return "", record, false
	}
	record.generation = generation
	if fields[3] == "-" && fields[4] == "-" && fields[5] == "-" && fields[6] == "-" {
		return fields[0], record, true
	}
	size, sizeErr := strconv.ParseInt(fields[3], 10, 64)
	mtime, timeErr := strconv.ParseInt(fields[4], 10, 64)
	inode, inodeErr := strconv.ParseUint(fields[5], 10, 64)
	digest := fields[6]
	if sizeErr != nil || size < 0 || timeErr != nil || inodeErr != nil ||
		len(digest) != 2*sha256.Size || !onlyBytes(digest, "0123456789abcdef") {
		return "", programRecord{}, false
	}
	record.programDigest = programDigest{programFile: programFile{size: size, mtime: mtime, inode: inode}, digest: digest}
	return fields[0], record, true
}

func (h *Host) programRecords(slug string) (map[string]programRecord, error) {
	records := make(map[string]programRecord)
	if err := h.backupDirectory(ProtectedDir, "", false); err != nil {
		return records, err
	}
	data, err := h.readBounded(filepath.Join(ProtectedDir, slug))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, machine.ErrTooLarge) {
			return records, nil
		}
		return records, err
	}
	lines := string(data)
	for {
		line, rest, found := strings.Cut(lines, "\n")
		if !found {
			return records, nil
		}
		if name, record, valid := parseProgramRecord(line); valid {
			records[name] = record
		}
		lines = rest
	}
}

func (h *Host) writeProgramRecords(ctx context.Context, slug string, programs []protocol.Program, records map[string]programRecord) error {
	var output strings.Builder
	var previous string
	for _, program := range programs {
		record, found := records[program.Name]
		if !found || program.Name == previous {
			continue
		}
		previous = program.Name
		_, _ = fmt.Fprintf(&output, "%s %d %s ", program.Name, record.generation, cmp.Or(record.reason, "-"))
		if record.digest == "" {
			output.WriteString("- - - -\n")
		} else {
			_, _ = fmt.Fprintf(&output, "%d %d %d %s\n", record.size, record.mtime, record.inode, record.digest)
		}
	}
	if _, err := h.dir(ProtectedDir, 0o700); err != nil {
		return err
	}
	return h.writeProtectedFile(ctx, filepath.Join(ProtectedDir, slug), []byte(output.String()), 0o600)
}

func sortedPrograms(programs []protocol.Program) []protocol.Program {
	return slices.SortedFunc(slices.Values(programs), func(a, b protocol.Program) int {
		return cmp.Compare(a.Name, b.Name)
	})
}

func (h *Host) reconcilePrograms(ctx context.Context, s protocol.DesiredState, a protocol.Account, path string) error {
	programs := sortedPrograms(a.Programs)
	records, err := h.programRecords(a.Slug)
	if err != nil {
		return err
	}
	for _, program := range programs {
		record := records[program.Name]
		if valid.ProgramName(program.Name) != nil || record.generation >= program.Generation {
			continue
		}
		var outcome programOutcome
		var err error
		switch program.State {
		case protocol.ProgramInstalling:
			outcome, err = h.installProgram(ctx, s.Users, a, program, path)
		case protocol.ProgramRemoving:
			outcome, err = h.removeProgram(ctx, s.Backup, a, program, path)
		default:
			continue
		}
		if outcome.held {
			continue
		}
		if err != nil {
			outcome.reason = protocol.ReasonFailed
		}
		if outcome.digest.digest != "" {
			record.programDigest = outcome.digest
		}
		record.generation, record.reason = program.Generation, outcome.reason
		records[program.Name] = record
		if saveErr := h.writeProgramRecords(ctx, a.Slug, programs, records); saveErr != nil {
			err = errors.Join(err, saveErr)
			record.reason = protocol.ReasonFailed
			records[program.Name] = record
		}
		if err != nil {
			h.protectedDiagnostic(a.Slug, program.Name, err)
		}
	}
	return nil
}

func (h *Host) inspectProtected(s protocol.DesiredState) []protocol.Protected {
	reasons := h.protectedReasons.Load()
	allowed := machine.ProtectedAllowed(s.Accounts)
	digests := make(map[string]programDigest)
	var result []protocol.Protected
	for _, account := range s.Accounts {
		if !hasProtectedPrograms(account) {
			continue
		}
		report := protocol.Protected{GID: account.GID}
		if reasons != nil {
			report.Reason = (*reasons)[account.Slug]
		}
		var records map[string]programRecord
		var accessible bool
		bin := filepath.Join(ProtectedRoot, account.Slug, "bin")
		if valid.Slug(account.Slug) == nil {
			records, _ = h.programRecords(account.Slug)
			accessible = allowed && h.realProtectedDirectory(bin)
		}
		for _, program := range sortedPrograms(account.Programs) {
			if valid.ProgramName(program.Name) != nil {
				continue
			}
			record := records[program.Name]
			entry := protocol.ProgramReport{Name: program.Name, Reason: record.reason, Generation: record.generation}
			if accessible {
				entry.SHA256 = h.inspectProgram(filepath.Join(bin, program.Name), record.programDigest, digests)
			}
			report.Programs = append(report.Programs, entry)
		}
		result = append(result, report)
	}
	h.programDigests = digests
	slices.SortStableFunc(result, func(a, b protocol.Protected) int {
		return cmp.Compare(a.GID, b.GID)
	})
	return result
}

// Check each directory from the protected root without accepting symlinks.
func (h *Host) realProtectedDirectory(path string) bool {
	if path != ProtectedRoot && !h.realProtectedDirectory(filepath.Dir(path)) {
		return false
	}
	info, err := h.protectedEntry(path)
	return err == nil && info != nil && info.IsDir()
}

func (h *Host) inspectProgram(path string, recorded programDigest, digests map[string]programDigest) string {
	info, err := h.protectedEntry(path)
	if err != nil || info == nil || !info.Mode().IsRegular() {
		return ""
	}
	file := programFileAt(info)
	if recorded.digest != "" && recorded.programFile == file {
		return recorded.digest
	}
	if cached, found := h.programDigests[path]; found && cached.programFile == file {
		digests[path] = cached
		return cached.digest
	}
	digest, err := h.hashProgram(path, file)
	if err == nil {
		digests[path] = programDigest{programFile: file, digest: digest}
	}
	return digest
}

func (h *Host) hashProgram(path string, expected programFile) (string, error) {
	full := h.path(path)
	fd, err := unix.Open(full, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	file := os.NewFile(uintptr(fd), full)
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || programFileAt(info) != expected {
		return "", fs.ErrInvalid
	}
	hash := sha256.New()
	count, err := io.Copy(hash, io.LimitReader(file, expected.size))
	if err != nil || count != expected.size {
		return "", errors.Join(err, io.ErrUnexpectedEOF)
	}
	info, err = file.Stat()
	if err != nil {
		return "", err
	}
	if programFileAt(info) != expected {
		return "", fs.ErrInvalid
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
