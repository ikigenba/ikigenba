package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"
)

// ZramScript and ZramUnit configure compressed swap. ZramRetry paces failures.
const (
	ZramScript = "/usr/local/libexec/ikigenba-zram"
	ZramUnit   = "ikigenba-zram.service"
	ZramRetry  = time.Hour
)

// DiagZram introduces a failed attempt to configure compressed swap.
const DiagZram = "cannot configure compressed swap"

const zramScriptContents = `#!/bin/sh
set -e
if grep -q '^/dev/zram0 ' /proc/swaps; then exit 0; fi
modprobe zram
if [ "$(cat /sys/block/zram0/disksize)" = 0 ]; then
	kb=$(sed -n 's/^MemTotal: *\([0-9]*\) kB$/\1/p' /proc/meminfo)
	size=$((kb * 256))
	if [ "$size" -gt 4294967296 ]; then size=4294967296; fi
	echo "$size" > /sys/block/zram0/disksize
fi
mkswap /dev/zram0
swapon -p 100 /dev/zram0
`

const zramUnitContents = "[Unit]\nBefore=sshd.service\n\n[Service]\nType=oneshot\nRemainAfterExit=yes\n" +
	"ExecStart=" + ZramScript + "\n\n[Install]\nWantedBy=multi-user.target\n"

func (h *Host) applyZram(ctx context.Context) error {
	retry := h.zramFailure.seen
	h.zramFailure = packageFailure{}
	if _, err := h.writeZramFile(ZramScript, []byte(zramScriptContents), 0o755); err != nil {
		return err
	}
	changed, err := h.writeZramFile(unitDirectory+ZramUnit, []byte(zramUnitContents), 0o644)
	if err != nil {
		return err
	}
	if changed || retry {
		if failed, err := h.zramAction(ctx, "daemon-reload"); failed || err != nil {
			return err
		}
	}
	enabled, err := h.query(ctx, Command{Name: "systemctl", Args: []string{"is-enabled", ZramUnit}})
	if err != nil {
		return err
	}
	if enabled.ExitCode != 0 {
		if failed, err := h.zramAction(ctx, "enable", ZramUnit); failed || err != nil {
			return err
		}
	}
	for line := range strings.SplitSeq(h.boundedText("/proc/swaps"), "\n") {
		if strings.HasPrefix(line, "/dev/zram0 ") {
			return nil
		}
	}
	_, err = h.zramAction(ctx, "restart", ZramUnit)
	return err
}

func (h *Host) writeZramFile(path string, contents []byte, mode fs.FileMode) (bool, error) {
	full := h.path(path)
	same, err := sameContents(full, contents)
	if same {
		return false, h.mode(path, mode)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, hostError(path, err)
	}
	temp, err := h.stageFileWithWriter(path, mode, func(file *os.File) error {
		if os.Geteuid() == 0 {
			// A setgid parent can give a new file a non-root group. Correct
			// the unpublished inode so the destination is root-owned from
			// the moment it exists, without running another zram command.
			info, err := file.Stat()
			if err != nil {
				return err
			}
			if !ownerIs(info, 0, 0) {
				if err := file.Chown(0, 0); err != nil {
					return err
				}
			}
		}
		return writeFileBytes(file, contents)
	})
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(temp) }()
	if err := os.Rename(temp, full); err != nil {
		return false, hostError(path, err)
	}
	return true, nil
}

func (h *Host) zramAction(ctx context.Context, verb string, args ...string) (bool, error) {
	res, err := h.query(ctx, Command{Name: "systemctl", Args: append([]string{verb}, args...)})
	if err != nil || res.ExitCode == 0 {
		return false, err
	}
	h.zramFailure = packageFailure{at: h.env.Now(), seen: true}
	if h.env.Stderr != nil {
		failure := (&CommandError{Label: "systemctl " + verb, Result: res}).Error()
		line := strings.NewReplacer("\r", " ", "\n", " ").Replace(failure)
		_, _ = fmt.Fprintf(h.env.Stderr, "accountsd: %s: %s\n", DiagZram, line)
	}
	return true, nil
}
