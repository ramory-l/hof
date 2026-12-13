package skills

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ramory-l/hof/internal/config"
)

func createSkill(t *testing.T, root, name string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSyncStatusPruneAndClean(t *testing.T) {
	source := t.TempDir()
	targetBB := filepath.Join(t.TempDir(), "bb-skills")
	targetCodex := filepath.Join(t.TempDir(), "codex-skills")
	foreignSource := t.TempDir()

	createSkill(t, source, "tdd")
	createSkill(t, source, "handoff")
	// Directory without SKILL.md should be ignored.
	if err := os.MkdirAll(filepath.Join(source, "not-a-skill"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Pre-populate targetBB with a foreign symlink and a conflicting real directory.
	if err := os.MkdirAll(targetBB, 0o755); err != nil {
		t.Fatal(err)
	}
	createSkill(t, foreignSource, "third-party")
	if err := os.Symlink(filepath.Join(foreignSource, "third-party"), filepath.Join(targetBB, "third-party")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(targetBB, "tdd"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.SkillsConfig{
		Source: source,
		Targets: []config.SkillTarget{
			{Name: "bb", Dir: targetBB},
			{Name: "codex", Dir: targetCodex},
		},
	}

	// Sync first time.
	rep, err := Sync(cfg, Options{})
	if err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if want := []string{"handoff", "tdd"}; !reflect.DeepEqual(rep.Skills, want) {
		t.Fatalf("Skills = %v, want %v", rep.Skills, want)
	}
	if got := rep.Targets[0].Linked; !reflect.DeepEqual(got, []string{"handoff"}) {
		t.Errorf("bb.Linked = %v, want [handoff]", got)
	}
	if got := rep.Targets[0].Conflicts; !reflect.DeepEqual(got, []string{"tdd"}) {
		t.Errorf("bb.Conflicts = %v, want [tdd]", got)
	}
	if got := rep.Targets[1].Linked; !reflect.DeepEqual(got, []string{"handoff", "tdd"}) {
		t.Errorf("codex.Linked = %v, want [handoff tdd]", got)
	}

	// Second sync is idempotent.
	rep2, err := Sync(cfg, Options{})
	if err != nil {
		t.Fatalf("second Sync() error = %v", err)
	}
	if len(rep2.Targets[1].Linked) != 0 || !reflect.DeepEqual(rep2.Targets[1].OK, []string{"handoff", "tdd"}) {
		t.Errorf("second codex sync = %+v", rep2.Targets[1])
	}

	// Delete a skill in source -> Status sees stale, Sync prunes only managed symlink.
	if err := os.RemoveAll(filepath.Join(source, "handoff")); err != nil {
		t.Fatal(err)
	}
	st, err := Status(cfg, Options{})
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}
	if !reflect.DeepEqual(st.Targets[0].Stale, []string{"handoff"}) {
		t.Errorf("bb.Stale = %v, want [handoff]", st.Targets[0].Stale)
	}

	rep3, err := Sync(cfg, Options{})
	if err != nil {
		t.Fatalf("prune Sync() error = %v", err)
	}
	if !reflect.DeepEqual(rep3.Targets[0].Pruned, []string{"handoff"}) {
		t.Errorf("bb.Pruned = %v, want [handoff]", rep3.Targets[0].Pruned)
	}
	if !reflect.DeepEqual(rep3.Targets[1].Pruned, []string{"handoff"}) {
		t.Errorf("codex.Pruned = %v, want [handoff]", rep3.Targets[1].Pruned)
	}

	// Foreign symlink and real dir in targetBB must remain intact.
	if _, err := os.Lstat(filepath.Join(targetBB, "third-party")); err != nil {
		t.Errorf("foreign symlink removed unexpectedly: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetBB, "tdd")); err != nil {
		t.Errorf("conflicting real dir removed unexpectedly: %v", err)
	}

	// Clean codex target removes remaining managed symlink 'tdd'.
	cleanRep, err := Clean(cfg, Options{TargetFilter: "codex"})
	if err != nil {
		t.Fatalf("Clean() error = %v", err)
	}
	if len(cleanRep.Targets) != 1 || !reflect.DeepEqual(cleanRep.Targets[0].Pruned, []string{"tdd"}) {
		t.Errorf("Clean(codex) = %+v", cleanRep.Targets)
	}
	if _, err := os.Lstat(filepath.Join(targetCodex, "tdd")); !os.IsNotExist(err) {
		t.Errorf("codex/tdd should have been removed")
	}
}
