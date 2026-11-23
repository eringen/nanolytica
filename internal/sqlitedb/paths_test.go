package sqlitedb

import (
	"path/filepath"
	"testing"
)

func TestFileURL(t *testing.T) {
	for path, want := range map[string]string{
		"/tmp/site #1?.sqlite":     "file:///tmp/site%20%231%3F.sqlite",
		"C:/Users/a b/site.sqlite": "file:///C:/Users/a%20b/site.sqlite",
	} {
		uri := FileURL(path)
		if got := uri.String(); got != want {
			t.Fatalf("FileURL(%q)=%q, want %q", path, got, want)
		}
	}
	conn, err := Open(filepath.Join(t.TempDir(), "site #1.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}
