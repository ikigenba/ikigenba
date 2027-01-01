package scheduler_test

import (
	"io/fs"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/scheduler"
)

// R-K3F5-JKUP
func TestEmbeddedFiles(t *testing.T) {
	assets := []string{
		"InterVariable.woff2", "OFL.txt", "scheduler.css",
		"layout.html", "not-owner.html", "notfound.html", "owner.html", "went-wrong.html", "email-layout.html", "event.txt", "entry.txt",
	}
	for _, name := range []string{"cancelled", "confirm", "moved", "owner-cancelled", "owner-scheduled", "reminder", "scheduled", "starting"} {
		assets = append(assets, "email-"+name+".html", "email-"+name+".txt")
	}
	slices.Sort(assets)
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		name  string
		open  func() fs.FS
		files []string
	}{
		{"assets", scheduler.Assets, assets},
		{"etc", scheduler.Etc, []string{"manifest.toml", "nginx.conf"}},
		{"migrations", scheduler.Migrations, []string{
			"0001_scheduler.sql", "0002_drop_accounts.sql", "0003_own_email.sql", "0004_time_taken.sql",
			"0005_fix.sql", "0006_meet_link.sql", "0007_tracking.sql", "0008_starting_email.sql",
			"0009_moved_at.sql", "0010_length_and_message.sql",
		}},
	} {
		entries, err := fs.ReadDir(tc.open(), ".")
		if err != nil {
			t.Fatal(err)
		}
		var files []string
		for _, entry := range entries {
			files = append(files, entry.Name())
			if content, err := fs.ReadFile(tc.open(), entry.Name()); err != nil || len(content) == 0 {
				t.Errorf("%s/%s: %d bytes, %v", tc.name, entry.Name(), len(content), err)
			}
		}
		if !slices.Equal(files, tc.files) {
			t.Errorf("%s holds %v, want %v", tc.name, files, tc.files)
		}
	}
}
