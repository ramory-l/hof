package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSaveLoadListClean(t *testing.T) {
	dir := t.TempDir()
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 13, 14, 30, 0, 0, time.UTC)

	doc1, err := Save(dir, SaveInput{
		Title:        "Old task",
		TargetDir:    "/tmp/proj-a",
		SourceDir:    "/tmp/home",
		SourceThread: "thr_old",
		Body:         "# Old\n\nDetails here.\n",
		Now:          t1,
	})
	if err != nil {
		t.Fatalf("Save(doc1) error = %v", err)
	}

	doc2, err := Save(dir, SaveInput{
		Title:     "Parkour Mantling!",
		TargetDir: "/tmp/netrun",
		Body:      "# Mantling\n\nUse `ALS-Refactored`.\n",
		Now:       t2,
	})
	if err != nil {
		t.Fatalf("Save(doc2) error = %v", err)
	}

	loaded, err := Load(dir, doc2.ID)
	if err != nil {
		t.Fatalf("Load(by ID) error = %v", err)
	}
	if loaded.TargetDir != "/tmp/netrun" {
		t.Errorf("TargetDir = %q, want /tmp/netrun", loaded.TargetDir)
	}
	if !strings.Contains(loaded.Body, "ALS-Refactored") {
		t.Errorf("Body = %q, missing content", loaded.Body)
	}

	list, err := List(dir, 10)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len(List) = %d, want 2", len(list))
	}
	if list[0].ID != doc2.ID || list[1].ID != doc1.ID {
		t.Errorf("List order = [%s, %s], want newest first [%s, %s]", list[0].ID, list[1].ID, doc2.ID, doc1.ID)
	}

	removed, err := Clean(dir, 7*24*time.Hour, false, t2)
	if err != nil {
		t.Fatalf("Clean() error = %v", err)
	}
	if len(removed) != 1 || removed[0] != doc1.File {
		t.Errorf("removed = %v, want [%s]", removed, doc1.File)
	}
}

func TestLoadPlainMarkdownWithoutFrontmatter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "plain.md")
	if err := os.WriteFile(p, []byte("# Just Markdown\n\nHello.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := Load("", p)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if doc.ID != "plain" {
		t.Errorf("ID = %q, want plain", doc.ID)
	}
	if !strings.Contains(doc.Body, "Just Markdown") {
		t.Errorf("Body = %q", doc.Body)
	}
}

func TestParseDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"7d":  7 * 24 * time.Hour,
		"2w":  14 * 24 * time.Hour,
		"12h": 12 * time.Hour,
		"0s":  0,
	}
	for raw, want := range cases {
		got, err := ParseDuration(raw)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = (%v, %v), want (%v, nil)", raw, got, err, want)
		}
	}
}
