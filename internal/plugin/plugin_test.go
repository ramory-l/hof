package plugin

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ramory-l/hof/internal/config"
	"github.com/ramory-l/hof/internal/store"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func writeFakeBin(t *testing.T, dir, name, script string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/usr/bin/env bash\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeSkill(t *testing.T, root, name string) {
	t.Helper()
	d := filepath.Join(root, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveDefaultRunnerPriority(t *testing.T) {
	runners := []RunnerInfo{
		{ID: "bb", Kind: "plugin", Available: true, Active: true},
		{ID: "rex", Kind: "plugin", Available: true, Active: false},
		{ID: "manual", Kind: "builtin", Available: true},
	}

	// Explicit default wins even when inside another active runner (bb).
	if got := ResolveDefaultRunner("rex", runners); got != "rex" {
		t.Errorf("explicit default = %q, want rex", got)
	}
	// Auto picks active runner (bb).
	if got := ResolveDefaultRunner("auto", runners); got != "bb" {
		t.Errorf("auto with active bb = %q, want bb", got)
	}
	// Auto with no active runner and >1 available falls back to manual.
	runners[0].Active = false
	if got := ResolveDefaultRunner("auto", runners); got != "manual" {
		t.Errorf("auto with 2 non-active = %q, want manual", got)
	}
	// Auto with sole available plugin picks it.
	runners[1].Available = false
	if got := ResolveDefaultRunner("auto", runners); got != "bb" {
		t.Errorf("auto with sole available = %q, want bb", got)
	}
}

func TestInstallDiscoverAndLaunchOfficialRexAndBBPlugins(t *testing.T) {
	root := repoRoot(t)
	pluginsDir := t.TempDir()
	storeDir := t.TempDir()
	skillsSrc := t.TempDir()
	targetDir := t.TempDir()
	worktreeDir := t.TempDir()
	fakeBinDir := t.TempDir()

	writeSkill(t, skillsSrc, "tdd")
	writeSkill(t, skillsSrc, "cloudflare")

	// Fake `pi`, `rex`, and `bb` shims on PATH so we test the REAL plugin executables end-to-end.
	writeFakeBin(t, fakeBinDir, "pi", `echo "pi $@"`)
	writeFakeBin(t, fakeBinDir, "rex", `
case "$1" in
  whoami) echo '{"rex_version":"1.0"}' ;;
  ls) echo '{"sessions":[{"session_id":"s1","label":"Onboarding"}]}' ;;
  new) echo '{"session_id":"s_new","window_id":"w_new"}' ;;
  window) echo '{"session_id":"s1","window_id":"w_tab"}' ;;
  *) echo "unexpected rex args: $*" >&2; exit 1 ;;
esac
`)
	writeFakeBin(t, fakeBinDir, "bb", `
case "$1 $2" in
  "status --json") echo '{"serverId":"srv_1"}' ;;
  "project list") echo '[{"id":"proj_demo","name":"demo","sources":[{"path":"`+targetDir+`"}]}]' ;;
  "provider list") echo '[{"id":"codex","available":true},{"id":"pi","available":true}]' ;;
  "environment create") echo '{"id":"env_wt1","path":"`+worktreeDir+`"}' ;;
  "thread spawn") echo '{"id":"thr_spawned"}' ;;
  *) echo "unexpected bb args: $*" >&2; exit 1 ;;
esac
`)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_BLOCK", "")
	t.Setenv("BB_THREAD_ID", "thr_parent")

	cfg := config.Resolved{
		DefaultRunner: "auto",
		StoreDir:      storeDir,
		PluginsDir:    pluginsDir,
		Skills: config.SkillsConfig{
			Source: skillsSrc,
		},
		Agents: map[string]config.AgentSpec{
			"pi": {Binary: "pi", Args: []string{"--name", "{{.Title}}", "@{{.File}}", "{{.Prompt}}"}},
		},
	}

	ctx := context.Background()

	// 1. Install rex and bb plugins from local runners/ paths.
	if _, err := Install(ctx, cfg, InstallOptions{Source: filepath.Join(root, "runners", "rex", "hof-runner-rex")}); err != nil {
		t.Fatalf("Install(rex) error = %v", err)
	}
	if _, err := Install(ctx, cfg, InstallOptions{Source: filepath.Join(root, "runners", "bb", "hof-runner-bb")}); err != nil {
		t.Fatalf("Install(bb) error = %v", err)
	}

	// 2. Discover resolves `bb` under auto because BB_THREAD_ID is set.
	disc, err := Discover(ctx, cfg, targetDir)
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if disc.ResolvedRunner != "bb" {
		t.Fatalf("ResolvedRunner = %q, want bb (active)", disc.ResolvedRunner)
	}

	doc, err := store.Save(storeDir, store.SaveInput{
		Title:     "Test task",
		TargetDir: targetDir,
		Body:      "# Handoff\n\nDetails.\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Launch via bb (prepare creates worktreeDir -> hof mounts only tdd into worktreeDir -> spawn!).
	bbRes, err := Launch(ctx, cfg, LaunchRequest{
		Runner:       "bb",
		Doc:          doc,
		Options:      map[string]string{"env": "worktree", "mode": "child", "provider": "codex"},
		IgnoreSkills: []string{"cloudflare"},
	})
	if err != nil {
		t.Fatalf("Launch(bb) error = %v", err)
	}
	if bbRes.Ref != "@thread:thr_spawned" || bbRes.WorkDir != worktreeDir || bbRes.EnvironmentID != "env_wt1" {
		t.Fatalf("bbRes = %+v", bbRes)
	}
	if bbRes.MountedSkills == nil || !reflect.DeepEqual(bbRes.MountedSkills.Mounted, []string{"tdd"}) {
		t.Fatalf("bb MountedSkills = %+v", bbRes.MountedSkills)
	}
	if _, err := os.Stat(filepath.Join(worktreeDir, ".agents", "skills", "tdd", "SKILL.md")); err != nil {
		t.Errorf("expected tdd mounted in worktreeDir: %v", err)
	}

	// 4. Launch via rex (outside REX_BLOCK -> `rex new`, mounts skills into targetDir).
	rexRes, err := Launch(ctx, cfg, LaunchRequest{
		Runner:       "rex",
		Doc:          doc,
		Agent:        "pi",
		IgnoreSkills: []string{"cloudflare"},
	})
	if err != nil {
		t.Fatalf("Launch(rex new) error = %v", err)
	}
	if rexRes.Session != "s_new" || !strings.Contains(rexRes.Command, " new ") {
		t.Fatalf("rexRes(new) = %+v", rexRes)
	}

	// 5. Launch via rex with REX_BLOCK set -> `rex window new`.
	t.Setenv("REX_BLOCK", "block:123")
	rexTabRes, err := Launch(ctx, cfg, LaunchRequest{
		Runner:   "rex",
		Doc:      doc,
		Agent:    "pi",
		NoSkills: true,
	})
	if err != nil {
		t.Fatalf("Launch(rex tab) error = %v", err)
	}
	if !strings.Contains(rexTabRes.Command, " window new ") {
		t.Fatalf("rexTabRes = %+v", rexTabRes)
	}

	// 6. Remove plugin cleanly.
	if _, err := Remove(cfg, "rex"); err != nil {
		t.Fatalf("Remove(rex) error = %v", err)
	}
}
