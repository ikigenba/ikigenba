package mailbox_test

import (
	"bytes"
	"html/template"
	"io/fs"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/mailbox"
)

// R-I6T4-MHQZ
func TestEmbeddedFiles(t *testing.T) {
	cases := []struct {
		name string
		open func() fs.FS
		want []string
	}{
		{"assets", mailbox.Assets, []string{"about.html", "landing.html", "notfound.html"}},
		{"etc", mailbox.Etc, []string{"manifest.toml", "nginx.conf"}},
		{"migrations", mailbox.Migrations, []string{"0001_mailbox.sql", "0002_sessions.sql"}},
	}
	read := func() map[string][]byte {
		held := make(map[string][]byte)
		for _, tc := range cases {
			files := tc.open()
			entries, err := fs.ReadDir(files, ".")
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
				content, err := fs.ReadFile(files, entry.Name())
				if err != nil {
					t.Fatal(err)
				}
				if len(content) == 0 {
					t.Errorf("%s/%s is empty", tc.name, entry.Name())
				}
				held[tc.name+"/"+entry.Name()] = content
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("%s holds %v; want %v", tc.name, names, tc.want)
			}
		}
		return held
	}
	before := read()
	templates, err := template.ParseFS(mailbox.Assets(), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"about", "landing", "notfound"} {
		if templates.Lookup(name) == nil {
			t.Errorf("assets define no template %s", name)
		}
	}
	t.Chdir(t.TempDir())
	for name, content := range read() {
		if !bytes.Equal(content, before[name]) {
			t.Errorf("%s changed with the working directory", name)
		}
	}
}
