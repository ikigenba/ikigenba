// Package settings reads mailbox's settings from the environment.
package settings

import (
	"fmt"
	"strconv"
)

// Settings are the numbers a run is started with.
type Settings struct {
	DrainSeconds, HoldSeconds, SilentSeconds, HeaderSeconds, LastEventsSeconds, MaxWaits int
}

// Read takes the settings from the environment, each at its default when it is
// unset or empty.
func Read(lookup func(key string) (string, bool)) (Settings, error) {
	var s Settings
	for _, setting := range []struct {
		value                 *int
		name                  string
		standard, least, most int
	}{
		{&s.DrainSeconds, "DRAIN_SECONDS", 5, 1, 3600},
		{&s.HoldSeconds, "MAILBOX_HOLD_SECONDS", 1800, 1, 3500},
		{&s.SilentSeconds, "MAILBOX_SILENT_SECONDS", 3600, 1, 31536000},
		{&s.HeaderSeconds, "MAILBOX_HEADER_SECONDS", 10, 1, 3600},
		{&s.LastEventsSeconds, "MAILBOX_LAST_EVENTS_SECONDS", 1, 1, 3600},
		{&s.MaxWaits, "MAILBOX_MAX_WAITS", 200, 1, 10000},
	} {
		text, _ := lookup(setting.name)
		if text == "" {
			*setting.value = setting.standard
			continue
		}
		n, err := strconv.ParseUint(text, 10, 31)
		if err != nil || int(n) < setting.least || int(n) > setting.most {
			return Settings{}, fmt.Errorf("%s is '%s', not a whole number from %d to %d", setting.name, text, setting.least, setting.most)
		}
		*setting.value = int(n)
	}
	return s, nil
}
