// Package mailbox holds the files the binary carries: its page templates, its
// host files and its database migrations.
package mailbox

import (
	"embed"
	"io/fs"
)

//go:embed assets/landing.html assets/about.html assets/notfound.html
var assets embed.FS

// Assets returns the page templates at the file system's root.
func Assets() fs.FS { return sub(assets, "assets") }

//go:embed etc/manifest.toml etc/nginx.conf
var etc embed.FS

// Etc returns the manifest and the nginx fragment at the file system's root.
func Etc() fs.FS { return sub(etc, "etc") }

//go:embed migrations/0001_mailbox.sql migrations/0002_sessions.sql
var migrations embed.FS

// Migrations returns the database migrations at the file system's root.
func Migrations() fs.FS { return sub(migrations, "migrations") }

func sub(files embed.FS, dir string) fs.FS {
	result, err := fs.Sub(files, dir)
	if err != nil {
		panic(err)
	}
	return result
}
