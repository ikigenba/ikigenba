package linux

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// Per-person limits and the timing of memory-pressure relief.
const (
	StuckPressure  = 50.0
	StuckAfter     = 30 * time.Second
	KillHoldOff    = 30 * time.Second
	PersonTasksMax = 256
)

// Diagnostics for the result of a pressure-relief kill.
const (
	DiagKill       = "killed a process under sustained memory pressure"
	DiagKillFailed = "cannot kill a process under sustained memory pressure"
)

type diagnosticWriter struct {
	mu  sync.Mutex
	out io.Writer
}

func (w *diagnosticWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(p)
}

type pressureUser struct {
	account string
	name    string
}

func (u pressureUser) path() string {
	if !machine.ValidAccountSlug(u.account) || valid.Name(u.name) != nil {
		return ""
	}
	return filepath.Join(cgroupPool, AccountSlice(u.account), PersonSlice(u.account, u.name))
}

func reportsPressure(user protocol.User) bool {
	return user.State == protocol.UserActive || user.State == protocol.UserLocked
}

type pressureState struct {
	high      bool
	highSince time.Time
	stuck     bool
	kill      protocol.Kill
	killedAt  time.Time
}

func (h *Host) pressureFor(u pressureUser) pressureState {
	h.pressureMu.RLock()
	defer h.pressureMu.RUnlock()
	return h.pressure[u]
}

func (h *Host) setPressure(u pressureUser, state pressureState) {
	h.pressureMu.Lock()
	defer h.pressureMu.Unlock()
	h.pressure[u] = state
}

func fullPressure(dir *os.File) (avg10, avg60 float64) {
	for line := range strings.SplitSeq(pressureText(dir, "memory.pressure"), "\n") {
		full, ok := strings.CutPrefix(line, "full ")
		if !ok {
			continue
		}
		for field := range strings.FieldsSeq(full) {
			key, value, _ := strings.Cut(field, "=")
			switch key {
			case "avg10":
				avg10 = parseFloat(value)
			case "avg60":
				avg60 = parseFloat(value)
			}
		}
		break
	}
	return avg10, avg60
}

func openPressureAt(dir *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func (h *Host) openPressureDirectory(path string) (*os.File, error) {
	dir, err := os.Open(filepath.Clean(h.path("/")))
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		next, err := openPressureAt(dir, part, unix.O_DIRECTORY)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

func openPressureFile(dir *os.File, name string) (file *os.File, size int64, ok bool) {
	file, err := openPressureAt(dir, name, unix.O_NONBLOCK)
	if err != nil {
		return nil, 0, false
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, 0, false
	}
	return file, info.Size(), true
}

func pressureText(dir *os.File, name string) string {
	file, size, ok := openPressureFile(dir, name)
	if !ok {
		return ""
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxCapture))
	if err != nil {
		return ""
	}
	if len(data) == MaxCapture && size != MaxCapture {
		// The end of the capture may be an incomplete value.
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	return string(data)
}

// Relieve ends one process per stuck user, with a hold-off after a successful kill.
func (h *Host) Relieve(ctx context.Context, s protocol.DesiredState) error {
	seen := make(map[pressureUser]struct{}, len(s.Users))
	h.pressureMu.Lock()
	if h.pressure == nil {
		h.pressure = make(map[pressureUser]pressureState)
	}
	h.pressureMu.Unlock()
	for _, user := range s.Users {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !reportsPressure(user) {
			continue
		}
		u := pressureUser{account: user.Account, name: user.Name}
		if _, alreadyRead := seen[u]; alreadyRead {
			continue
		}
		seen[u] = struct{}{}
		h.relieveUser(ctx, u)
	}
	h.pressureMu.Lock()
	for u := range h.pressure {
		if _, ok := seen[u]; !ok {
			delete(h.pressure, u)
		}
	}
	h.pressureMu.Unlock()
	return ctx.Err()
}

func (h *Host) relieveUser(ctx context.Context, u pressureUser) {
	now := h.env.Now()
	var dir *os.File
	var avg10 float64
	if path := u.path(); path != "" {
		dir, _ = h.openPressureDirectory(path)
	}
	if dir != nil {
		defer func() { _ = dir.Close() }()
		avg10, _ = fullPressure(dir)
	}
	state := h.pressureFor(u)
	high := avg10 >= StuckPressure
	switch {
	case !high:
		state.highSince = time.Time{}
	case !state.high || now.Before(state.highSince):
		state.highSince = now
	}
	state.high = high
	state.stuck = high && now.Sub(state.highSince) >= StuckAfter
	h.setPressure(u, state)
	if dir == nil || !state.stuck || (state.kill.Bytes > 0 && now.Sub(state.killedAt) < KillHoldOff) {
		return
	}
	var walk pressureWalk
	h.pressureProcesses(ctx, dir, &walk)
	process := walk.best
	if process.pid == 0 || ctx.Err() != nil {
		return
	}
	_, err := h.run(ctx, "kill", "-s", "KILL", strconv.Itoa(process.pid))
	if err != nil {
		h.pressureDiagnostic(DiagKillFailed, err.Error())
		return
	}
	state.killedAt = now
	state.kill = protocol.Kill{At: now.UTC().Truncate(time.Second), Command: process.name, Bytes: process.size}
	h.setPressure(u, state)
	h.pressureDiagnostic(DiagKill, fmt.Sprintf("%s %d %d %s", u.name, process.pid, process.size, process.name))
}

var pressureOneLine = strings.NewReplacer("\r", " ", "\n", " ")

func (h *Host) pressureDiagnostic(label, detail string) {
	if h.env.Stderr != nil {
		_, _ = fmt.Fprintf(h.env.Stderr, "accountsd: %s: %s\n", label, pressureOneLine.Replace(detail))
	}
}

type pressureProcess struct {
	pid  int
	name string
	size int64
}

type pressureWalk struct {
	directories int
	statusReads int
	best        pressureProcess
}

func (h *Host) pressureProcesses(ctx context.Context, dir *os.File, walk *pressureWalk) {
	if walk.directories >= PersonTasksMax || ctx.Err() != nil {
		return
	}
	walk.directories++
	h.pressureCandidates(ctx, dir, walk)
	for walk.directories < PersonTasksMax && ctx.Err() == nil {
		entries, err := dir.ReadDir(16)
		for _, entry := range entries {
			if walk.directories >= PersonTasksMax || ctx.Err() != nil {
				return
			}
			if !entry.IsDir() {
				continue
			}
			child, openErr := openPressureAt(dir, entry.Name(), unix.O_DIRECTORY)
			if openErr == nil {
				h.pressureProcesses(ctx, child, walk)
				_ = child.Close()
			}
		}
		if err != nil {
			return
		}
	}
}

func (h *Host) pressureCandidates(ctx context.Context, dir *os.File, walk *pressureWalk) {
	file, size, ok := openPressureFile(dir, "cgroup.procs")
	if !ok {
		return
	}
	defer func() { _ = file.Close() }()
	limit := &io.LimitedReader{R: file, N: MaxCapture}
	lines := bufio.NewScanner(limit)
	lines.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if atEOF && limit.N == 0 && size != MaxCapture && bytes.IndexByte(data, '\n') < 0 {
			// A prefix ending mid-PID must never supply a different PID.
			return len(data), nil, nil
		}
		return bufio.ScanLines(data, atEOF)
	})
	for lines.Scan() {
		for field := range strings.FieldsSeq(lines.Text()) {
			if walk.statusReads >= PersonTasksMax || ctx.Err() != nil {
				return
			}
			pid, err := strconv.ParseInt(field, 10, 32)
			if err != nil || pid <= 0 {
				continue
			}
			walk.statusReads++
			candidate := h.pressureProcess(int(pid))
			if candidate.size > 0 && (candidate.size > walk.best.size ||
				(candidate.size == walk.best.size && candidate.pid < walk.best.pid)) {
				candidate.name = strings.Clone(candidate.name)
				walk.best = candidate
			}
		}
		if walk.statusReads >= PersonTasksMax {
			return
		}
	}
}

func (h *Host) pressureProcess(pid int) pressureProcess {
	process := pressureProcess{pid: pid}
	var rss, swap int64
	dir, err := h.openPressureDirectory(filepath.Join("/proc", strconv.Itoa(pid)))
	if err != nil {
		return process
	}
	defer func() { _ = dir.Close() }()
	for line := range strings.SplitSeq(pressureText(dir, "status"), "\n") {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "Name":
			process.name = strings.Trim(value, " \t")
		case "VmRSS":
			rss = pressureKB(value)
		case "VmSwap":
			swap = pressureKB(value)
		}
	}
	if rss <= math.MaxInt64/1024-swap {
		process.size = 1024 * (rss + swap)
	}
	return process
}

func pressureKB(value string) int64 {
	n, err := strconv.ParseInt(firstField(value), 10, 64)
	if err != nil || n < 0 || n > math.MaxInt64/1024 {
		return 0
	}
	return n
}
