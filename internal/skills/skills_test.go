package skills

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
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

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "init", "-q", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v: %s", err, out)
	}
}

func TestMountFilterGitExcludeAndUnmount(t *testing.T) {
	source := t.TempDir()
	stateDir := t.TempDir()
	project := t.TempDir()
	initGitRepo(t, project)

	createSkill(t, source, "tdd")
	createSkill(t, source, "code-review")
	createSkill(t, source, "higgsfield")
	createSkill(t, source, "cloudflare")

	// Pre-existing project-owned skill with same name as one source skill ("tdd") and one unique ("project-own").
	createSkill(t, filepath.Join(project, ".agents", "skills"), "project-own")
	createSkill(t, filepath.Join(project, ".agents", "skills"), "tdd")

	cfg := config.SkillsConfig{
		Source: source,
		Dests:  []string{".agents/skills"},
		Ignore: []string{"higgsfield"},
	}

	// Mount with additional flag ignore ("cloudflare").
	rep, err := Mount(cfg, project, MountOptions{
		Ignore:   []string{"cloudflare"},
		StateDir: stateDir,
	})
	if err != nil {
		t.Fatalf("Mount() error = %v", err)
	}
	if want := []string{"code-review"}; !reflect.DeepEqual(rep.Mounted, want) {
		t.Errorf("Mounted = %v, want %v", rep.Mounted, want)
	}
	if want := []string{"cloudflare", "higgsfield"}; !reflect.DeepEqual(rep.Ignored, want) {
		t.Errorf("Ignored = %v, want %v", rep.Ignored, want)
	}
	if want := []string{"tdd"}; !reflect.DeepEqual(rep.SkippedExisting, want) {
		t.Errorf("SkippedExisting = %v, want %v", rep.SkippedExisting, want)
	}

	// Verify git status stays clean (mounted skill excluded via .git/info/exclude).
	// Ignore pre-existing project-own/tdd by checking code-review specifically is ignored.
	cmd := exec.Command("git", "-C", project, "check-ignore", "-q", ".agents/skills/code-review/SKILL.md")
	if err := cmd.Run(); err != nil {
		t.Errorf("expected mounted skill to be ignored by git info/exclude: %v", err)
	}

	// Verify MountedIn detects only hof-managed skills.
	if got := MountedIn(cfg, project); !reflect.DeepEqual(got, []string{"code-review"}) {
		t.Errorf("MountedIn() = %v, want [code-review]", got)
	}

	// Verify mounts state recorded.
	mounts, err := ListMounts(stateDir)
	if err != nil || len(mounts) != 1 {
		t.Fatalf("ListMounts() = (%v, %v), want 1 record", mounts, err)
	}

	// Re-mount with --only cloudflare (overrides global ignore, removes stale code-review).
	rep2, err := Mount(cfg, project, MountOptions{
		Only:     []string{"cloudflare"},
		StateDir: stateDir,
	})
	if err != nil {
		t.Fatalf("Mount(--only) error = %v", err)
	}
	if !reflect.DeepEqual(rep2.Mounted, []string{"cloudflare"}) {
		t.Errorf("rep2.Mounted = %v, want [cloudflare]", rep2.Mounted)
	}
	if !reflect.DeepEqual(rep2.Removed, []string{"code-review"}) {
		t.Errorf("rep2.Removed = %v, want [code-review]", rep2.Removed)
	}

	// Unmount cleans only hof-mounted skills and strips exclude block; project-own & tdd survive.
	unRep, err := Unmount(cfg, project, UnmountOptions{StateDir: stateDir})
	if err != nil {
		t.Fatalf("Unmount() error = %v", err)
	}
	if !reflect.DeepEqual(unRep.Removed, []string{"cloudflare"}) {
		t.Errorf("Unmount.Removed = %v, want [cloudflare]", unRep.Removed)
	}
	if _, err := os.Stat(filepath.Join(project, ".agents", "skills", "project-own", "SKILL.md")); err != nil {
		t.Errorf("project-own skill should remain intact: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".agents", "skills", "tdd", "SKILL.md")); err != nil {
		t.Errorf("unmanaged tdd skill should remain intact: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".agents", "skills", "cloudflare")); !os.IsNotExist(err) {
		t.Errorf("cloudflare should have been removed")
	}

	excludeBytes, err := os.ReadFile(unRep.GitExcludePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(excludeBytes), "hof managed skills") {
		t.Errorf("expected hof block removed from git exclude, got:\n%s", string(excludeBytes))
	}
}

func TestFilterSkillsUnknownOnlyErrors(t *testing.T) {
	_, _, err := FilterSkills([]string{"tdd"}, nil, nil, []string{"nonexistent"})
	if err == nil {
		t.Fatal("expected error for unknown skill in --only")
	}
}
