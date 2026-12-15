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
		Title:      "Old task",
		TargetDir:  "/tmp/proj-a",
		SourceDir:  "/tmp/home",
		Parent:     &ParentRef{Runner: "bb", Target: map[string]any{"thread_id": "thr_old"}},
		ReportMode: ReportModeDetailed,
		Body:       "# Old\n\nDetails here.\n",
		Now:        t1,
	})
	if err != nil {
		t.Fatalf("Save(doc1) error = %v", err)
	}

	doc2, err := Save(dir, SaveInput{
		Title:      "Parkour Mantling!",
		TargetDir:  "/tmp/netrun",
		Parent:     &ParentRef{Runner: "rex", Target: map[string]any{"block_id": "block:123"}},
		ReportMode: ReportModeBrief,
		Body:       "# Mantling\n\nUse `ALS-Refactored`.\n",
		Now:        t2,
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
	if loaded.Parent == nil || loaded.Parent.Runner != "rex" || loaded.Parent.Target["block_id"] != "block:123" {
		t.Errorf("Parent = %+v, want rex/block:123", loaded.Parent)
	}
	if loaded.ReportMode != ReportModeBrief {
		t.Errorf("ReportMode = %q, want %q", loaded.ReportMode, ReportModeBrief)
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

func TestLaunchesReportsResolveAndClean(t *testing.T) {
	storeDir := t.TempDir()
	workDir := filepath.Join(t.TempDir(), "worktree-a")
	subDir := filepath.Join(workDir, "internal", "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tOld := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tNew := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	oldDoc, err := Save(storeDir, SaveInput{
		Title:     "Old work",
		TargetDir: workDir,
		Body:      "# Old\n",
		Now:       tOld,
	})
	if err != nil {
		t.Fatal(err)
	}
	newDoc, err := Save(storeDir, SaveInput{
		Title:     "New work",
		TargetDir: "/tmp/other-target",
		Body:      "# New\n",
		Now:       tNew,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Launch record for oldDoc (old timestamp) and newDoc (newer timestamp, launched into workDir).
	if err := SaveLaunch(storeDir, LaunchRecord{
		HandoffID:  oldDoc.ID,
		Runner:     "rex",
		TargetDir:  workDir,
		WorkDir:    workDir,
		LaunchedAt: tOld,
	}); err != nil {
		t.Fatal(err)
	}
	if err := SaveLaunch(storeDir, LaunchRecord{
		HandoffID:         newDoc.ID,
		HandoffFile:       newDoc.File,
		Title:             newDoc.Title,
		Runner:            "bb",
		TargetDir:         "/tmp/other-target",
		WorkDir:           workDir,
		EphemeralWorktree: true,
		Parent:            &ParentRef{Runner: "rex", Target: map[string]any{"block_id": "block:parent"}},
		ReportMode:        ReportModeBrief,
		LaunchedAt:        tNew,
	}); err != nil {
		t.Fatal(err)
	}

	// Resolving from a subdirectory inside workDir should match the newest launch (newDoc).
	gotID, gotLaunch, err := ResolveHandoffForDir(storeDir, subDir)
	if err != nil {
		t.Fatalf("ResolveHandoffForDir(subDir) error = %v", err)
	}
	if gotID != newDoc.ID || gotLaunch == nil || !gotLaunch.EphemeralWorktree {
		t.Fatalf("ResolveHandoffForDir = (%q, %+v), want %q", gotID, gotLaunch, newDoc.ID)
	}

	// Save reports (one old, one new) and update delivery outcome on the new one.
	repOld, err := SaveReport(storeDir, SaveReportInput{
		HandoffID: oldDoc.ID,
		Status:    ReportStatusBlocked,
		Summary:   "Blocked on creds",
		Now:       tOld,
	})
	if err != nil {
		t.Fatal(err)
	}
	repNew, err := SaveReport(storeDir, SaveReportInput{
		HandoffID: newDoc.ID,
		Title:     newDoc.Title,
		Status:    ReportStatusDone,
		Summary:   "Implemented everything",
		Body:      "Full details.\n",
		WorkDir:   workDir,
		Parent:    &ParentRef{Runner: "rex", Target: map[string]any{"block_id": "block:parent"}},
		Now:       tNew,
	})
	if err != nil {
		t.Fatal(err)
	}
	repNew.Delivered = true
	repNew.DeliveryRunner = "rex"
	repNew.DeliveryMethod = "rex-send"
	repNew.UnmountedSkills = []string{"tdd"}
	if err := UpdateReport(repNew); err != nil {
		t.Fatalf("UpdateReport() error = %v", err)
	}

	loadedRep, err := LoadReport(repNew.File)
	if err != nil {
		t.Fatalf("LoadReport() error = %v", err)
	}
	if !loadedRep.Delivered || loadedRep.DeliveryMethod != "rex-send" || len(loadedRep.UnmountedSkills) != 1 || loadedRep.UnmountedSkills[0] != "tdd" {
		t.Fatalf("loadedRep = %+v", loadedRep)
	}
	if !strings.Contains(loadedRep.Body, "Full details.") {
		t.Fatalf("loadedRep.Body = %q", loadedRep.Body)
	}

	byHandoff, err := ListReports(storeDir, newDoc.ID, 10)
	if err != nil {
		t.Fatalf("ListReports(newDoc) error = %v", err)
	}
	if len(byHandoff) != 1 || byHandoff[0].ID != repNew.ID {
		t.Fatalf("ListReports(newDoc) = %+v", byHandoff)
	}

	allReps, err := ListReports(storeDir, "", 10)
	if err != nil {
		t.Fatalf("ListReports(all) error = %v", err)
	}
	if len(allReps) != 2 || allReps[0].ID != repNew.ID || allReps[1].ID != repOld.ID {
		t.Fatalf("ListReports(all) = %+v", allReps)
	}

	// Clean older than 7d removes oldDoc, old launch record, and repOld, keeping new ones.
	removed, err := Clean(storeDir, 7*24*time.Hour, false, tNew)
	if err != nil {
		t.Fatalf("Clean() error = %v", err)
	}
	if len(removed) != 3 {
		t.Fatalf("Clean() removed %d files (%v), want 3 (old handoff + old launch + old report)", len(removed), removed)
	}
	if _, err := LoadLaunch(storeDir, newDoc.ID); err != nil {
		t.Errorf("expected new launch to survive Clean: %v", err)
	}
	if _, err := os.Stat(repNew.File); err != nil {
		t.Errorf("expected new report to survive Clean: %v", err)
	}

	// Verify UTF-8 Cyrillic summary truncation does not produce invalid UTF-8.
	longRu := strings.Repeat("Привет мир ", 30)
	ruRep, err := PreviewReport(storeDir, SaveReportInput{
		HandoffID: newDoc.ID,
		Status:    ReportStatusDone,
		Body:      "# " + longRu + "\n",
		Now:       tNew,
	})
	if err != nil {
		t.Fatalf("PreviewReport(utf8) error = %v", err)
	}
	if len([]rune(ruRep.Summary)) != 160 || !strings.HasSuffix(ruRep.Summary, "...") {
		t.Fatalf("UTF-8 Summary rune len = %d, value = %q", len([]rune(ruRep.Summary)), ruRep.Summary)
	}
}
