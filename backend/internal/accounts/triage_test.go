package accounts

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/db"
)

func TestTriageValidateNormalises(t *testing.T) {
	c := TriageConfig{
		PaperlessFolder: " Paperless ",
		KontorFolders:   []KontorTarget{{Label: " Kontor ", Folder: " Kontor/In "}, {ID: "0a1b2c3d", Label: "Other", Folder: "Other"}},
		TrashFolder:     " Bin ",
		CopyAccountID:   " 6F1C2D3E-4B5A-4C6D-8E7F-8091A2B3C4D5 ",
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.PaperlessFolder != "Paperless" || c.TrashFolder != "Bin" || c.ArchivePattern != DefaultArchivePattern ||
		c.CopyAccountID != "6f1c2d3e-4b5a-4c6d-8e7f-8091a2b3c4d5" {
		t.Errorf("normalised = %+v", c)
	}
	if k := c.KontorFolders[0]; k.Label != "Kontor" || k.Folder != "Kontor/In" || !targetIDPattern.MatchString(k.ID) {
		t.Errorf("target 0 = %+v", k)
	}
	if c.KontorFolders[1].ID != "0a1b2c3d" {
		t.Errorf("supplied ID changed: %+v", c.KontorFolders[1])
	}
	before := c.KontorFolders[0].ID
	if err := c.Validate(); err != nil || c.KontorFolders[0].ID != before {
		t.Errorf("revalidation changed the ID: %v, %+v", err, c.KontorFolders[0])
	}
	targets := c.Targets()
	if len(targets) != 3 || targets[0].Key != KeyPaperless || targets[1].Key != before || targets[2].Key != "0a1b2c3d" {
		t.Errorf("targets = %+v", targets)
	}
	if got := (TriageConfig{KontorFolders: []KontorTarget{{ID: "0a1b2c3d", Label: "x"}}}).Targets(); len(got) != 0 {
		t.Errorf("empty folders not skipped: %+v", got)
	}
}

func TestTriageValidateRejects(t *testing.T) {
	target := func(label, folder string) KontorTarget { return KontorTarget{Label: label, Folder: folder} }
	many := make([]KontorTarget, 11)
	for i := range many {
		many[i] = target(strings.Repeat("l", i+1), strings.Repeat("f", i+1))
	}
	for name, c := range map[string]TriageConfig{
		"paperless INBOX":       {PaperlessFolder: "inbox"},
		"trash INBOX":           {TrashFolder: "INBOX"},
		"control in folder":     {PaperlessFolder: "a\nb"},
		"long folder":           {PaperlessFolder: strings.Repeat("x", 1025)},
		"invalid utf8":          {TrashFolder: "\xff"},
		"too many targets":      {KontorFolders: many},
		"empty label":           {KontorFolders: []KontorTarget{target(" ", "a")}},
		"long label":            {KontorFolders: []KontorTarget{target(strings.Repeat("l", 51), "a")}},
		"duplicate label":       {KontorFolders: []KontorTarget{target("A", "a"), target("a", "b")}},
		"shared folder":         {KontorFolders: []KontorTarget{target("A", "a"), target("B", "a")}},
		"paperless shared":      {PaperlessFolder: "a", KontorFolders: []KontorTarget{target("A", "a")}},
		"target INBOX":          {KontorFolders: []KontorTarget{target("A", "INBOX")}},
		"bad id":                {KontorFolders: []KontorTarget{{ID: "XYZ", Label: "A", Folder: "a"}}},
		"paperless as id":       {KontorFolders: []KontorTarget{{ID: "paperless", Label: "A", Folder: "a"}}},
		"duplicate id":          {KontorFolders: []KontorTarget{{ID: "0a1b2c3d", Label: "A", Folder: "a"}, {ID: "0a1b2c3d", Label: "B", Folder: "b"}}},
		"long pattern":          {ArchivePattern: strings.Repeat("a", 256)},
		"unknown placeholder":   {ArchivePattern: "archive/{month}"},
		"lone brace":            {ArchivePattern: "archive/{year"},
		"pattern INBOX":         {ArchivePattern: "inbox"},
		"pattern empty segment": {ArchivePattern: "archive//{year}"},
		"pattern wildcard":      {ArchivePattern: "archive/*"},
		"pattern percent":       {ArchivePattern: "archive/%{year}"},
		"copy account not uuid": {CopyAccountID: "mailbox"},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTriageValidateErrorsNameNoValues(t *testing.T) {
	c := TriageConfig{PaperlessFolder: "canary-folder\n", KontorFolders: []KontorTarget{{Label: "canary-label", Folder: "INBOX"}}}
	if err := c.Validate(); err == nil || strings.Contains(err.Error(), "canary") {
		t.Errorf("error = %v", err)
	}
}

func TestArchiveFolder(t *testing.T) {
	for _, tc := range []struct {
		pattern, delimiter, want string
		year                     int
		ok                       bool
	}{
		{"archive/{year}", "/", "archive/2025", 2025, true},
		{"archive/{year}", ".", "archive.2025", 2025, true},
		{"archive/{year}", "", "archive/2025", 2025, true},
		{"archive", "/", "archive", 2025, true},
		{"Archive.{year}.Mail", ".", "Archive.2025.Mail", 2025, true},
		{"Archive.{year}.Mail", "/", "Archive.2025.Mail", 2025, true},
		{"{year}", "/", "0099", 99, true},
		{"{year}", "/", "", 10000, false},
		{"inbox", "/", "", 2025, false},
		{"a//b", "/", "", 2025, false},
		{"a//b", ".", "", 2025, false},
		{"/a", "/", "", 2025, false},
		{"a/", "/", "", 2025, false},
		{"a*", "/", "", 2025, false},
		{"a%", "/", "", 2025, false},
		{"a\x00", "/", "", 2025, false},
		{strings.Repeat("a", 1025), "/", "", 2025, false},
		{"", "/", "", 2025, false},
	} {
		got, err := ArchiveFolder(tc.pattern, tc.year, tc.delimiter)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("ArchiveFolder(%q, %d, %q) = %q, %v", tc.pattern, tc.year, tc.delimiter, got, err)
		}
	}
}

func TestStoreTriageSettings(t *testing.T) {
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if _, err := sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('u1', 'u1@example.com', 'x', 0)"); err != nil {
		t.Fatal(err)
	}
	s := NewStore(sqlDB, []byte("0123456789abcdef0123456789abcdef"), nil)
	ctx := t.Context()

	in := validInput()
	if err := in.Validate(true); err != nil {
		t.Fatal(err)
	}
	a, err := s.Create(ctx, "u1", in)
	if err != nil {
		t.Fatal(err)
	}
	if a.Triage == nil || a.Triage.ArchivePattern != DefaultArchivePattern || a.Triage.KontorFolders == nil || a.Triage.PaperlessFolder != "" {
		t.Fatalf("default triage = %+v", a.Triage)
	}
	var raw string
	if err := sqlDB.QueryRow("SELECT triage_json FROM accounts WHERE id = ?", a.ID).Scan(&raw); err != nil || raw != "{}" {
		t.Fatalf("stored default = %q, %v", raw, err)
	}

	set := validInput()
	set.Triage = &TriageConfig{PaperlessFolder: "Paperless", KontorFolders: []KontorTarget{{Label: "Kontor", Folder: "Kontor"}}, ArchivePattern: "A.{year}"}
	if err := set.Validate(false); err != nil {
		t.Fatal(err)
	}
	a, err = s.Update(ctx, "u1", a.ID, set)
	if err != nil {
		t.Fatal(err)
	}
	id := a.Triage.KontorFolders[0].ID
	if a.Triage.PaperlessFolder != "Paperless" || a.Triage.ArchivePattern != "A.{year}" || !targetIDPattern.MatchString(id) {
		t.Fatalf("stored triage = %+v", a.Triage)
	}

	keep := validInput()
	keep.Name = "Renamed"
	if err := keep.Validate(false); err != nil {
		t.Fatal(err)
	}
	a, err = s.Update(ctx, "u1", a.ID, keep)
	if err != nil || a.Name != "Renamed" || a.Triage.PaperlessFolder != "Paperless" || a.Triage.KontorFolders[0].ID != id {
		t.Fatalf("nil triage did not keep the settings: %+v, %v", a.Triage, err)
	}

	moved := validInput()
	moved.Host = "other.example.com"
	moved.Password = ptr("secret")
	if err := moved.Validate(false); err != nil {
		t.Fatal(err)
	}
	a, err = s.Update(ctx, "u1", a.ID, moved)
	if err != nil || a.Triage.PaperlessFolder != "" || len(a.Triage.KontorFolders) != 0 || a.Triage.ArchivePattern != DefaultArchivePattern {
		t.Fatalf("connection change kept the settings: %+v, %v", a.Triage, err)
	}

	again := moved
	again.Triage = &TriageConfig{PaperlessFolder: "New"}
	if err := again.Validate(false); err != nil {
		t.Fatal(err)
	}
	if a, err = s.Update(ctx, "u1", a.ID, again); err != nil || a.Triage.PaperlessFolder != "New" {
		t.Fatalf("update with triage = %+v, %v", a.Triage, err)
	}

	imp, err := s.FindOrCreateImport(ctx, "u1", "Mailstore")
	if err != nil || imp.Triage != nil {
		t.Fatalf("import account triage = %+v, %v", imp.Triage, err)
	}
	if _, err := s.Update(ctx, "u1", imp.ID, Input{Name: "x", Triage: &TriageConfig{}}); !errors.Is(err, ErrNotIMAP) {
		t.Errorf("import with triage = %v", err)
	}
}
