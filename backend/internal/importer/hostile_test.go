package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestImportOddFiles: odd names and contents neither abort the import nor
// leave files and rows out of step; the counts always add up.
func TestImportOddFiles(t *testing.T) {
	e := newEnv(t)
	e.write(t, "empty.eml", "")
	e.write(t, "garbage.eml", "\x00\xff\xfe not mail at all")
	e.write(t, "no-headers.eml", "just a body line\r\n")
	e.write(t, "Ordner mit Leerzeichen/Grüße [Gmail]/über.eml", mail("u@x", "a@example.com", "Ü", "umlaut path"))
	e.write(t, "dots/..hidden.eml", mail("h@x", "a@example.com", "H", "hidden"))
	e.write(t, "noext", mail("n@x", "a@example.com", "N", "no extension"))
	e.write(t, "x.eml.txt", mail("t@x", "a@example.com", "T", "txt"))
	if err := os.MkdirAll(filepath.Join(e.dir, "folder.eml", "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.write(t, "folder.eml/inner/m.eml", mail("m@x", "a@example.com", "M", "inside a dir named .eml"))

	sum, out := e.run(t, "Odd")
	if sum.Files != 6 {
		t.Errorf("files = %d, want 6 (summary %v)", sum.Files, sum)
	}
	if sum.Stored+sum.Duplicates+sum.Skipped+sum.Failed != sum.Files {
		t.Errorf("counts do not add up: %v", sum)
	}
	if sum.Stored < 5 {
		t.Errorf("stored = %d, want at least the 5 non-empty files (summary %v)", sum.Stored, sum)
	}
	if strings.Contains(out, "umlaut path") || strings.Contains(out, "not mail") {
		t.Errorf("output contains message content:\n%s", out)
	}
	locs := strings.Join(e.locations(t), "\n")
	for _, want := range []string{"Ordner mit Leerzeichen/Grüße [Gmail]|über.eml", "folder.eml/inner|m.eml", "dots|..hidden.eml"} {
		if !strings.Contains(locs, want) {
			t.Errorf("locations miss %q:\n%s", want, locs)
		}
	}
	rows := e.count(t, "SELECT count(*) FROM messages")
	if rows != sum.Stored {
		t.Errorf("%d rows for %d stored", rows, sum.Stored)
	}

	again, _ := e.run(t, "Odd")
	if again.Stored != 0 || again.Files != sum.Files {
		t.Errorf("second run = %v", again)
	}
}
