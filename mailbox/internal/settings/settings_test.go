package settings_test

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/mailbox/internal/settings"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	}
}

// R-3JMB-HCV5
func TestSurface(t *testing.T) {
	_ = struct {
		read func(lookup func(key string) (string, bool)) (settings.Settings, error)
	}{settings.Read}
	typ := reflect.TypeFor[settings.Settings]()
	var got []string
	for i := range typ.NumField() {
		got = append(got, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	if want := []string{"DrainSeconds int", "HoldSeconds int", "SilentSeconds int", "HeaderSeconds int", "LastEventsSeconds int", "MaxWaits int"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fields %v; want %v", got, want)
	}
}

// R-3KU7-V4LU
func TestReadSources(t *testing.T) {
	standard := settings.Settings{DrainSeconds: 5, HoldSeconds: 1800, SilentSeconds: 3600, HeaderSeconds: 10, LastEventsSeconds: 1, MaxWaits: 200}
	check := func(env map[string]string, want settings.Settings) {
		t.Helper()
		if got, err := settings.Read(lookup(env)); err != nil || got != want {
			t.Errorf("%v: got %+v, %v; want %+v", env, got, err, want)
		}
	}
	check(nil, standard)
	empty := map[string]string{}
	for name, field := range map[string]func(*settings.Settings) *int{
		"DRAIN_SECONDS":               func(s *settings.Settings) *int { return &s.DrainSeconds },
		"MAILBOX_HOLD_SECONDS":        func(s *settings.Settings) *int { return &s.HoldSeconds },
		"MAILBOX_SILENT_SECONDS":      func(s *settings.Settings) *int { return &s.SilentSeconds },
		"MAILBOX_HEADER_SECONDS":      func(s *settings.Settings) *int { return &s.HeaderSeconds },
		"MAILBOX_LAST_EVENTS_SECONDS": func(s *settings.Settings) *int { return &s.LastEventsSeconds },
		"MAILBOX_MAX_WAITS":           func(s *settings.Settings) *int { return &s.MaxWaits },
	} {
		want := standard
		*field(&want) = 7
		check(map[string]string{name: "7"}, want)
		empty[name] = ""
	}
	check(empty, standard)
}

// R-3NA0-MO38
func TestReadRanges(t *testing.T) {
	for _, tc := range []struct {
		name        string
		least, most int
		value       func(settings.Settings) int
	}{
		{"DRAIN_SECONDS", 1, 3600, func(s settings.Settings) int { return s.DrainSeconds }},
		{"MAILBOX_HOLD_SECONDS", 1, 3500, func(s settings.Settings) int { return s.HoldSeconds }},
		{"MAILBOX_SILENT_SECONDS", 1, 31536000, func(s settings.Settings) int { return s.SilentSeconds }},
		{"MAILBOX_HEADER_SECONDS", 1, 3600, func(s settings.Settings) int { return s.HeaderSeconds }},
		{"MAILBOX_LAST_EVENTS_SECONDS", 1, 3600, func(s settings.Settings) int { return s.LastEventsSeconds }},
		{"MAILBOX_MAX_WAITS", 1, 10000, func(s settings.Settings) int { return s.MaxWaits }},
	} {
		for _, n := range []int{tc.least, tc.least + 1, tc.most - 1, tc.most} {
			s, err := settings.Read(lookup(map[string]string{tc.name: strconv.Itoa(n)}))
			if err != nil || tc.value(s) != n {
				t.Errorf("%s %d: got %+v, %v", tc.name, n, s, err)
			}
		}
		least := strconv.Itoa(tc.least)
		for _, value := range []string{
			strconv.Itoa(tc.least - 1), strconv.Itoa(tc.most + 1), "-" + least, "+" + least, least + ".0", least + "s",
			" " + least, least + " ", " ", "0x1000", "4_000", "4e3", "four", "４０００", "99999999999999999999999",
			strconv.Itoa(1<<32 + tc.least),
		} {
			_, err := settings.Read(lookup(map[string]string{tc.name: value}))
			if err == nil || !strings.Contains(err.Error(), tc.name) || !strings.Contains(err.Error(), value) {
				t.Errorf("%s %q: error %v", tc.name, value, err)
			}
		}
	}
}
