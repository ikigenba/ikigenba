package scheduler_test

import (
	"io/fs"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
)

// R-BVJ7-NJ8U R-F0R5-S945 R-BWR4-1AZJ
func TestEmbeddedFilesIndependentOfWorkingDirectory(t *testing.T) {
	assets := []string{
		"InterVariable.woff2", "OFL.txt", "scheduler.css", "scheduler.js",
		"already-booked.html", "calendar-full.html", "calendar.html", "cancelled.html", "check-email.html",
		"confirm.html", "details.html", "expired.html", "layout.html", "manage.html", "not-owner.html",
		"notfound.html", "owner.html", "scheduled.html", "weeks.html", "email-layout.html", "event.txt", "entry.txt",
	}
	for _, name := range []string{"already-booked", "cancelled", "confirm", "owner-cancelled", "owner-moved", "owner-scheduled", "reminder", "scheduled"} {
		assets = append(assets, "email-"+name+".html", "email-"+name+".txt")
	}
	slices.Sort(assets)
	tests := []struct {
		name  string
		open  func() fs.FS
		names []string
	}{
		{"assets", scheduler.Assets, assets},
		{"etc", scheduler.Etc, []string{"manifest.toml", "nginx.conf"}},
		{"migrations", scheduler.Migrations, []string{"0001_scheduler.sql", "0002_drop_accounts.sql", "0003_own_email.sql"}},
	}
	initial := make(map[string]string)
	for range 3 {
		t.Chdir(t.TempDir())
		for _, tc := range tests {
			entries, err := fs.ReadDir(tc.open(), ".")
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range entries {
				info, err := entry.Info()
				if err != nil {
					t.Fatal(err)
				}
				if !info.Mode().IsRegular() {
					t.Fatalf("%s/%s is not regular", tc.name, entry.Name())
				}
				names = append(names, entry.Name())
				content, err := fs.ReadFile(tc.open(), entry.Name())
				if err != nil {
					t.Fatal(err)
				}
				if len(content) == 0 {
					t.Fatalf("%s/%s is empty", tc.name, entry.Name())
				}
				key := tc.name + "/" + entry.Name()
				if old, ok := initial[key]; ok && old != string(content) {
					t.Fatalf("%s changed between calls", key)
				}
				initial[key] = string(content)
			}
			if !slices.Equal(names, tc.names) {
				t.Fatalf("%s entries = %v; want %v", tc.name, names, tc.names)
			}
		}
	}
}

// R-G7FN-682G R-LCSD-BCS0
func TestEmbeddedDeploymentConstants(t *testing.T) {
	const manifest string = cli.Manifest
	const nginx string = cli.NginxConf
	if nginx != "location = /events { return 404; }\nlocation = /declarations { return 404; }\n" {
		t.Fatalf("nginx configuration = %q", nginx)
	}
	for name, want := range map[string]string{"manifest.toml": manifest, "nginx.conf": nginx} {
		got, err := fs.ReadFile(scheduler.Etc(), name)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("%s differs from its constant", name)
		}
	}
}
