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

// R-I98X-E18D
func TestSurface(t *testing.T) {
	_ = struct {
		read func(lookup func(key string) (string, bool)) (settings.Settings, error)
	}{settings.Read}
	typ := reflect.TypeFor[settings.Settings]()
	var got []string
	for i := range typ.NumField() {
		got = append(got, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	if want := []string{"DrainSeconds int", "HoldSeconds int", "SilentSeconds int", "MaxWaits int"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fields %v; want %v", got, want)
	}
}

// R-IAGT-RSZ2
func TestReadSources(t *testing.T) {
	names := []string{"DRAIN_SECONDS", "MAILBOX_HOLD_SECONDS", "MAILBOX_SILENT_SECONDS", "MAILBOX_MAX_WAITS"}
	standard := settings.Settings{DrainSeconds: 5, HoldSeconds: 1800, SilentSeconds: 3600, MaxWaits: 200}
	empty := map[string]string{}
	for _, name := range names {
		empty[name] = ""
	}
	for _, tc := range []struct {
		env  map[string]string
		want settings.Settings
	}{
		{nil, standard},
		{empty, standard},
		{map[string]string{names[0]: "7"}, settings.Settings{DrainSeconds: 7, HoldSeconds: 1800, SilentSeconds: 3600, MaxWaits: 200}},
		{map[string]string{names[1]: "7"}, settings.Settings{DrainSeconds: 5, HoldSeconds: 7, SilentSeconds: 3600, MaxWaits: 200}},
		{map[string]string{names[2]: "3607"}, settings.Settings{DrainSeconds: 5, HoldSeconds: 1800, SilentSeconds: 3607, MaxWaits: 200}},
		{map[string]string{names[3]: "7"}, settings.Settings{DrainSeconds: 5, HoldSeconds: 1800, SilentSeconds: 3600, MaxWaits: 7}},
	} {
		got, err := settings.Read(lookup(tc.env))
		if err != nil || got != tc.want {
			t.Errorf("%v: got %+v, %v; want %+v", tc.env, got, err, tc.want)
		}
	}
}

// R-X5I1-98UV
func TestReadRanges(t *testing.T) {
	for _, tc := range []struct {
		name        string
		least, most int
		value       func(settings.Settings) int
	}{
		{"DRAIN_SECONDS", 1, 3600, func(s settings.Settings) int { return s.DrainSeconds }},
		{"MAILBOX_HOLD_SECONDS", 1, 3500, func(s settings.Settings) int { return s.HoldSeconds }},
		{"MAILBOX_SILENT_SECONDS", 3600, 31536000, func(s settings.Settings) int { return s.SilentSeconds }},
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
