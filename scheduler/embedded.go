// Package scheduler exposes the resources shipped inside the service binary.
package scheduler

import (
	"embed"
	"io/fs"
)

//go:embed assets etc/manifest.toml etc/nginx.conf migrations/0001_scheduler.sql migrations/0002_drop_accounts.sql migrations/0003_own_email.sql migrations/0004_time_taken.sql migrations/0005_fix.sql migrations/0006_meet_link.sql migrations/0007_tracking.sql migrations/0008_starting_email.sql migrations/0009_moved_at.sql migrations/0010_length_and_message.sql
var resources embed.FS

// Assets returns the page and email templates and the files the pages load.
func Assets() fs.FS { return subtree("assets") }

// Etc returns the deployment configuration files.
func Etc() fs.FS { return subtree("etc") }

// Migrations returns the database migrations.
func Migrations() fs.FS { return subtree("migrations") }

func subtree(dir string) fs.FS {
	f, err := fs.Sub(resources, dir)
	if err != nil {
		panic(err)
	}
	return f
}
