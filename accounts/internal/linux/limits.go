package linux

import (
	"math"
	"strconv"
	"strings"
)

// Limits gives the byte counts for the user and account slice controls.
type Limits struct {
	UserHigh, UserMax, UserSwap, AccountHigh, AccountMax, AccountSwap int64
}

// SliceLimits calculates the controls from the host's total memory in bytes.
func SliceLimits(memTotal int64) Limits {
	if memTotal <= 0 {
		return Limits{
			UserHigh: 1 << 30, UserMax: 3 << 29, UserSwap: 1 << 29,
			AccountHigh: 2 << 30, AccountMax: 3 << 30, AccountSwap: 1 << 30,
		}
	}
	high := max(1<<30, memTotal/8)
	limit := high + high/2
	swap := high / 2
	return Limits{
		UserHigh: high, UserMax: limit, UserSwap: swap,
		AccountHigh: min(2*high, memTotal/2),
		AccountMax:  min(2*limit, memTotal/4*3),
		AccountSwap: 2 * swap,
	}
}

func (h *Host) memoryTotalForLimits() int64 {
	text := h.boundedText("/proc/meminfo")
	if len(text) == MaxCapture {
		// A line cut off by the capture limit may end in a partial number.
		text = text[:strings.LastIndexByte(text, '\n')+1]
	}
	for line := range strings.SplitSeq(text, "\n") {
		value, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		kb, err := strconv.ParseUint(firstField(value), 10, 64)
		if err != nil || kb > math.MaxInt64/1024 {
			return 0
		}
		return int64(kb) * 1024
	}
	return 0
}
