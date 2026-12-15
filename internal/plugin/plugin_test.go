package plugin

import (
	"context"
	"os"
	"os/exec"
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

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", "-q", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init %s failed: %v: %s", dir, err, out)
	}
}

func TestBBPluginPollsAsyncEnvironmentCreateUntilReady(t *testing.T) {
	root := repoRoot(t)
	pluginsDir := t.TempDir()
	storeDir := t.TempDir()
	skillsSrc := t.TempDir()
	targetDir := t.TempDir()
	worktreeDir := t.TempDir()
	fakeBinDir := t.TempDir()
	pollCounter := filepath.Join(t.TempDir(), "polls")

	writeSkill(t, skillsSrc, "tdd")

	writeFakeBin(t, fakeBinDir, "bb", `
case "$1 $2" in
  "status --json") echo '{"serverId":"srv_1"}' ;;
  "project list") echo '[{"id":"proj_demo","name":"demo","sources":[{"path":"`+targetDir+`"}]}]' ;;
  "provider list") echo '[{"id":"codex","available":true}]' ;;
  "environment create") echo '{"id":"env_async","status":"creating","statusMessage":"Preparing Worktree...","path":null,"lifecycle":{"phase":"active"}}' ;;
  "environment get")
    n=0
    if [ -f "`+pollCounter+`" ]; then n=$(cat "`+pollCounter+`"); fi
    n=$((n + 1))
    echo "$n" > "`+pollCounter+`"
    if [ "$n" -lt 2 ]; then
      echo '{"id":"env_async","status":"creating","statusMessage":"Preparing Worktree...","path":null,"lifecycle":{"phase":"active"}}'
    else
      echo '{"id":"env_async","status":"ready","statusMessage":null,"path":"`+worktreeDir+`","lifecycle":{"phase":"active"}}'
    fi
    ;;
  "thread spawn") echo '{"id":"thr_async"}' ;;
  *) echo "unexpected bb args: $*" >&2; exit 1 ;;
esac
`)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BB_THREAD_ID", "thr_parent")
	t.Setenv("HOF_BB_ENV_POLL_INTERVAL", "0.01")
	t.Setenv("HOF_BB_ENV_TIMEOUT", "5")

	cfg := config.Resolved{
		DefaultRunner: "auto",
		StoreDir:      storeDir,
		PluginsDir:    pluginsDir,
		Skills:        config.SkillsConfig{Source: skillsSrc},
	}

	ctx := context.Background()
	if _, err := Install(ctx, cfg, InstallOptions{Source: filepath.Join(root, "runners", "bb", "hof-runner-bb")}); err != nil {
		t.Fatalf("Install(bb) error = %v", err)
	}

	doc, err := store.Save(storeDir, store.SaveInput{
		Title:     "Async worktree",
		TargetDir: targetDir,
		Body:      "# Handoff\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := Launch(ctx, cfg, LaunchRequest{
		Runner:  "bb",
		Doc:     doc,
		Options: map[string]string{"env": "worktree", "mode": "child"},
	})
	if err != nil {
		t.Fatalf("Launch(bb) error = %v", err)
	}
	if res.Ref != "@thread:thr_async" || res.WorkDir != worktreeDir || res.EnvironmentID != "env_async" {
		t.Fatalf("res = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(worktreeDir, ".agents", "skills", "tdd", "SKILL.md")); err != nil {
		t.Errorf("expected tdd mounted in async worktreeDir: %v", err)
	}
}

func TestBBPluginFailsFastOnEnvironmentCreateError(t *testing.T) {
	root := repoRoot(t)
	pluginsDir := t.TempDir()
	storeDir := t.TempDir()
	targetDir := t.TempDir()
	fakeBinDir := t.TempDir()

	writeFakeBin(t, fakeBinDir, "bb", `
case "$1 $2" in
  "status --json") echo '{"serverId":"srv_1"}' ;;
  "project list") echo '[{"id":"proj_demo","name":"demo","sources":[{"path":"`+targetDir+`"}]}]' ;;
  "provider list") echo '[{"id":"codex","available":true}]' ;;
  "environment create") echo '{"id":"env_bad","status":"creating","path":null}' ;;
  "environment get") echo '{"id":"env_bad","status":"failed","statusMessage":"setup hook failed","path":null}' ;;
  *) echo "unexpected bb args: $*" >&2; exit 1 ;;
esac
`)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BB_THREAD_ID", "thr_parent")
	t.Setenv("HOF_BB_ENV_POLL_INTERVAL", "0.01")
	t.Setenv("HOF_BB_ENV_TIMEOUT", "5")

	cfg := config.Resolved{
		DefaultRunner: "auto",
		StoreDir:      storeDir,
		PluginsDir:    pluginsDir,
	}

	ctx := context.Background()
	if _, err := Install(ctx, cfg, InstallOptions{Source: filepath.Join(root, "runners", "bb", "hof-runner-bb")}); err != nil {
		t.Fatalf("Install(bb) error = %v", err)
	}

	doc, err := store.Save(storeDir, store.SaveInput{
		Title:     "Failing worktree",
		TargetDir: targetDir,
		Body:      "# Handoff\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = Launch(ctx, cfg, LaunchRequest{
		Runner:   "bb",
		Doc:      doc,
		NoSkills: true,
		Options:  map[string]string{"env": "worktree"},
	})
	if err == nil || !strings.Contains(err.Error(), "setup hook failed") {
		t.Fatalf("expected setup hook failure error, got %v", err)
	}
}

func TestBBPluginDoesNotMatchOuterProjectForNestedGitRepo(t *testing.T) {
	root := repoRoot(t)
	pluginsDir := t.TempDir()
	storeDir := t.TempDir()
	fakeBinDir := t.TempDir()

	outerRepo := filepath.Join(t.TempDir(), "home-repo")
	nestedRepo := filepath.Join(outerRepo, "projects", "nested-app")
	monorepoSubdir := filepath.Join(outerRepo, "services", "api")
	initGitRepo(t, outerRepo)
	initGitRepo(t, nestedRepo)
	if err := os.MkdirAll(monorepoSubdir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFakeBin(t, fakeBinDir, "bb", `
case "$1 $2" in
  "status --json") echo '{"serverId":"srv_1"}' ;;
  "project list") echo '[{"id":"proj_home","name":"home-repo","sources":[{"path":"`+outerRepo+`"}]}]' ;;
  "provider list") echo '[{"id":"codex","available":true}]' ;;
  *) echo "unexpected bb args: $*" >&2; exit 1 ;;
esac
`)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BB_THREAD_ID", "thr_parent")

	cfg := config.Resolved{
		DefaultRunner: "auto",
		StoreDir:      storeDir,
		PluginsDir:    pluginsDir,
	}

	ctx := context.Background()
	if _, err := Install(ctx, cfg, InstallOptions{Source: filepath.Join(root, "runners", "bb", "hof-runner-bb")}); err != nil {
		t.Fatalf("Install(bb) error = %v", err)
	}

	// Regular subdirectory inside the same git repo still matches outerRepo.
	subDisc, err := Discover(ctx, cfg, monorepoSubdir)
	if err != nil {
		t.Fatalf("Discover(monorepoSubdir) error = %v", err)
	}
	if got := bbMetaProjectID(subDisc); got != "proj_home" {
		t.Fatalf("monorepoSubdir matched project %q, want proj_home", got)
	}

	// Separate nested git repo must NOT match outerRepo.
	nestedDisc, err := Discover(ctx, cfg, nestedRepo)
	if err != nil {
		t.Fatalf("Discover(nestedRepo) error = %v", err)
	}
	if got := bbMetaProjectID(nestedDisc); got != "" {
		t.Fatalf("nestedRepo matched project %q, want empty", got)
	}

	doc, err := store.Save(storeDir, store.SaveInput{
		Title:     "Nested handoff",
		TargetDir: nestedRepo,
		Body:      "# Handoff\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = Launch(ctx, cfg, LaunchRequest{
		Runner:   "bb",
		Doc:      doc,
		NoSkills: true,
		Options:  map[string]string{"env": "worktree"},
	})
	if err == nil || !strings.Contains(err.Error(), "no BB project matches") {
		t.Fatalf("expected 'no BB project matches' error, got %v", err)
	}
}

func bbMetaProjectID(disc DiscoverResult) string {
	for _, r := range disc.Runners {
		if r.ID == "bb" {
			if id, ok := r.Meta["project_id"].(string); ok {
				return id
			}
		}
	}
	return ""
}

func TestUniversalParentReportingCrossRunnerCleanupAndFallback(t *testing.T) {
	root := repoRoot(t)
	pluginsDir := t.TempDir()
	storeDir := t.TempDir()
	skillsSrc := t.TempDir()
	targetDir := t.TempDir()
	worktreeDir := t.TempDir()
	fakeBinDir := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")

	writeSkill(t, skillsSrc, "tdd")
	writeSkill(t, skillsSrc, "cloudflare")

	writeFakeBin(t, fakeBinDir, "pi", `echo "pi $@"`)
	writeFakeBin(t, fakeBinDir, "rex", `
echo "rex $*" >> "`+logFile+`"
case "$1" in
  whoami) echo '{"rex_version":"1.0","session_id":"sess_parent"}' ;;
  ls) echo '{"sessions":[{"session_id":"sess_parent","label":"Onboarding"}]}' ;;
  new) echo '{"session_id":"s_new","window_id":"w_new"}' ;;
  window) echo '{"session_id":"sess_parent","window_id":"w_tab"}' ;;
  block) echo '{"block":{"id":"block:parent"}}' ;;
  send) cat >> "`+logFile+`"; echo "" ;;
  *) echo "unexpected rex args: $*" >&2; exit 1 ;;
esac
`)
	writeFakeBin(t, fakeBinDir, "bb", `
echo "bb $*" >> "`+logFile+`"
case "$1 $2" in
  "status --json") echo '{"serverId":"srv_1"}' ;;
  "project list") echo '[{"id":"proj_demo","name":"demo","sources":[{"path":"`+targetDir+`"}]}]' ;;
  "provider list") echo '[{"id":"codex","available":true}]' ;;
  "environment create") echo '{"id":"env_wt1","path":"`+worktreeDir+`"}' ;;
  "thread spawn") echo '{"id":"thr_child"}' ;;
  "thread tell") cat >> "`+logFile+`"; echo '{"ok":true,"id":"msg_1"}' ;;
  *) echo "unexpected bb args: $*" >&2; exit 1 ;;
esac
`)
	writeFakeBin(t, fakeBinDir, "tmux", `
echo "tmux $*" >> "`+logFile+`"
case "$1" in
  -S) shift; shift ;;
esac
case "$1" in
  new-window|new-session) echo "" ;;
  display-message) echo "%5" ;;
  load-buffer) cat >> "`+logFile+`" ;;
  paste-buffer|send-keys|delete-buffer) echo "" ;;
  *) echo "unexpected tmux args: $*" >&2; exit 1 ;;
esac
`)
	writeFakeBin(t, fakeBinDir, "zellij", `
echo "zellij $*" >> "`+logFile+`"
case "$1" in
  --session) shift; shift ;;
esac
case "$1" in
  list-sessions) echo "main-sess [Created 1m ago]" ;;
  action)
    if [ "$2" = "list-panes" ]; then
      echo '[{"id":"terminal_1","exited":false},{"id":"terminal_2","exited":false}]'
    else
      echo ""
    fi
    ;;
  *) echo "unexpected zellij args: $*" >&2; exit 1 ;;
esac
`)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_BLOCK", "block:parent")
	t.Setenv("BB_THREAD_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("ZELLIJ", "")
	t.Setenv("ZELLIJ_SESSION_NAME", "")
	t.Setenv("ZELLIJ_PANE_ID", "")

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
	for _, name := range []string{"rex", "bb", "tmux", "zellij"} {
		p := filepath.Join(root, "runners", name, "hof-runner-"+name)
		if _, err := Install(ctx, cfg, InstallOptions{Source: p}); err != nil {
			t.Fatalf("Install(%s) error = %v", name, err)
		}
	}

	// 1. DetectParent finds active rex with block_id + session_id.
	target, err := ResolveTarget(ctx, targetDir)
	if err != nil {
		t.Fatal(err)
	}
	parent := DetectParent(ctx, cfg, target)
	if parent == nil || parent.Runner != "rex" || parent.Target["block_id"] != "block:parent" || parent.Target["session_id"] != "sess_parent" {
		t.Fatalf("DetectParent = %+v, want rex/block:parent", parent)
	}

	// 2. Save handoff with rex parent, launch child in rex (persistent checkout, mounts tdd).
	doc, err := store.Save(storeDir, store.SaveInput{
		Title:      "Persistent task",
		TargetDir:  targetDir,
		Parent:     parent,
		ReportMode: store.ReportModeBrief,
		Body:       "# Handoff\n\nDo the work.\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	launchRes, err := Launch(ctx, cfg, LaunchRequest{
		Runner:       "rex",
		Doc:          doc,
		Agent:        "pi",
		IgnoreSkills: []string{"cloudflare"},
	})
	if err != nil {
		t.Fatalf("Launch(rex) error = %v", err)
	}
	if !strings.Contains(launchRes.Command, "HOF_HANDOFF_ID="+doc.ID) {
		t.Errorf("rex command missing HOF_HANDOFF_ID env: %s", launchRes.Command)
	}
	if !strings.Contains(launchRes.Command, "hof report --id "+doc.ID) {
		t.Errorf("rex command missing hof report prompt instruction: %s", launchRes.Command)
	}

	// 3. Report blocked from child pane (different REX_BLOCK): delivers to rex parent, keeps skills mounted.
	t.Setenv("REX_BLOCK", "block:child")
	blockedRes, err := Report(ctx, cfg, ReportRequest{
		Status:  store.ReportStatusBlocked,
		Summary: "Need API key",
		WorkDir: targetDir,
		Getenv:  func(string) string { return "" }, // forces cwd auto-resolve!
	})
	if err != nil {
		t.Fatalf("Report(blocked) error = %v", err)
	}
	if !blockedRes.Report.Delivered || blockedRes.Report.DeliveryMethod != "rex-send" {
		t.Fatalf("blockedRes.Report = %+v", blockedRes.Report)
	}
	if _, err := os.Stat(filepath.Join(targetDir, ".agents", "skills", "tdd", "SKILL.md")); err != nil {
		t.Errorf("expected skills to remain mounted on blocked: %v", err)
	}

	// 4. Report done via $HOF_HANDOFF_ID: delivers to rex parent AND auto-unmounts skills.
	doneRes, err := Report(ctx, cfg, ReportRequest{
		Status:  store.ReportStatusDone,
		Summary: "All tests pass",
		WorkDir: targetDir,
		Getenv:  func(k string) string { if k == "HOF_HANDOFF_ID" { return doc.ID }; return "" },
	})
	if err != nil {
		t.Fatalf("Report(done) error = %v", err)
	}
	if !doneRes.Report.Delivered || !reflect.DeepEqual(doneRes.Report.UnmountedSkills, []string{"tdd"}) {
		t.Fatalf("doneRes.Report = %+v", doneRes.Report)
	}
	if _, err := os.Stat(filepath.Join(targetDir, ".agents", "skills", "tdd")); !os.IsNotExist(err) {
		t.Errorf("expected tdd to be unmounted after done")
	}

	// 5. Self-delivery guard in Rex: calling report from parent block skips delivery gracefully.
	t.Setenv("REX_BLOCK", "block:parent")
	selfRes, err := Report(ctx, cfg, ReportRequest{
		HandoffID: doc.ID,
		Status:    store.ReportStatusDone,
		Summary:   "Self check",
		WorkDir:   targetDir,
	})
	if err != nil {
		t.Fatalf("Report(self) error = %v", err)
	}
	if selfRes.Report.Delivered || !strings.Contains(selfRes.Report.DeliveryReason, "self-delivery") {
		t.Fatalf("expected self-delivery skip, got %+v", selfRes.Report)
	}

	// 6. Cross-runner: BB parent -> launches child via BB ephemeral worktree -> report delivers via bb thread tell, does NOT unmount ephemeral worktree.
	t.Setenv("REX_BLOCK", "")
	t.Setenv("BB_THREAD_ID", "thr_parent")
	bbParent := DetectParent(ctx, cfg, target)
	if bbParent == nil || bbParent.Runner != "bb" || bbParent.Target["thread_id"] != "thr_parent" {
		t.Fatalf("DetectParent(bb) = %+v", bbParent)
	}
	bbDoc, err := store.Save(storeDir, store.SaveInput{
		Title:     "BB worktree task",
		TargetDir: targetDir,
		Parent:    bbParent,
		Body:      "# BB Task\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Launch(ctx, cfg, LaunchRequest{
		Runner:       "bb",
		Doc:          bbDoc,
		Options:      map[string]string{"env": "worktree", "mode": "child"},
		IgnoreSkills: []string{"cloudflare"},
	}); err != nil {
		t.Fatalf("Launch(bb) error = %v", err)
	}
	// Simulate child BB thread reporting back to parent BB thread.
	t.Setenv("BB_THREAD_ID", "thr_child")
	bbRep, err := Report(ctx, cfg, ReportRequest{
		HandoffID: bbDoc.ID,
		Status:    store.ReportStatusDone,
		Summary:   "Worktree done",
		WorkDir:   worktreeDir,
	})
	if err != nil {
		t.Fatalf("Report(bb) error = %v", err)
	}
	if !bbRep.Report.Delivered || bbRep.Report.DeliveryMethod != "bb-thread-tell" {
		t.Fatalf("bbRep.Report = %+v", bbRep.Report)
	}
	// Ephemeral worktree skills should NOT be unmounted.
	if _, err := os.Stat(filepath.Join(worktreeDir, ".agents", "skills", "tdd", "SKILL.md")); err != nil {
		t.Errorf("expected ephemeral worktree skills to remain untouched: %v", err)
	}

	// 7. tmux and zellij report delivery.
	t.Setenv("BB_THREAD_ID", "")
	t.Setenv("TMUX", "/tmp/tmux-1000/default,123,0")
	t.Setenv("TMUX_PANE", "%5")
	tmuxParent := DetectParent(ctx, cfg, target)
	if tmuxParent == nil || tmuxParent.Runner != "tmux" || tmuxParent.Target["pane_id"] != "%5" {
		t.Fatalf("DetectParent(tmux) = %+v", tmuxParent)
	}
	tmuxDoc, _ := store.Save(storeDir, store.SaveInput{Title: "Tmux task", TargetDir: targetDir, Parent: tmuxParent, Body: "# Tmux\n"})
	t.Setenv("TMUX_PANE", "%9")
	tmuxRep, err := Report(ctx, cfg, ReportRequest{HandoffID: tmuxDoc.ID, Status: store.ReportStatusDone, Summary: "Tmux ok", WorkDir: targetDir})
	if err != nil || !tmuxRep.Report.Delivered || tmuxRep.Report.DeliveryMethod != "tmux-paste" {
		t.Fatalf("tmuxRep = %+v, err = %v", tmuxRep, err)
	}

	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("ZELLIJ", "0")
	t.Setenv("ZELLIJ_SESSION_NAME", "main-sess")
	t.Setenv("ZELLIJ_PANE_ID", "terminal_1")
	zjParent := DetectParent(ctx, cfg, target)
	if zjParent == nil || zjParent.Runner != "zellij" || zjParent.Target["session"] != "main-sess" || zjParent.Target["pane_id"] != "terminal_1" {
		t.Fatalf("DetectParent(zellij) = %+v", zjParent)
	}
	zjDoc, _ := store.Save(storeDir, store.SaveInput{Title: "Zellij task", TargetDir: targetDir, Parent: zjParent, Body: "# Zellij\n"})
	t.Setenv("ZELLIJ_PANE_ID", "terminal_2")
	zjRep, err := Report(ctx, cfg, ReportRequest{HandoffID: zjDoc.ID, Status: store.ReportStatusDone, Summary: "Zellij ok", WorkDir: targetDir})
	if err != nil || !zjRep.Report.Delivered || zjRep.Report.DeliveryMethod != "zellij-paste" {
		t.Fatalf("zjRep = %+v, err = %v", zjRep, err)
	}

	// 8. Legacy 3-subcommand plugin (supports_report omitted): graceful fallback without error.
	legacyPlugin := filepath.Join(pluginsDir, "hof-runner-legacy")
	if err := os.WriteFile(legacyPlugin, []byte("#!/usr/bin/env bash\necho '{\"available\":true,\"active\":false}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyDoc, _ := store.Save(storeDir, store.SaveInput{
		Title:     "Legacy task",
		TargetDir: targetDir,
		Parent:    &store.ParentRef{Runner: "legacy", Target: map[string]any{"id": "1"}},
		Body:      "# Legacy\n",
	})
	legacyRep, err := Report(ctx, cfg, ReportRequest{HandoffID: legacyDoc.ID, Status: store.ReportStatusDone, Summary: "Fallback ok", WorkDir: targetDir})
	if err != nil {
		t.Fatalf("Report(legacy) unexpected error = %v", err)
	}
	if legacyRep.Report.Delivered || !strings.Contains(legacyRep.Report.DeliveryReason, "does not support report") {
		t.Fatalf("legacyRep.Report = %+v", legacyRep.Report)
	}
	if _, err := os.Stat(legacyRep.Report.File); err != nil {
		t.Errorf("expected fallback report file to exist: %v", err)
	}
}

func TestRexPluginSplitPlacement(t *testing.T) {
	root := repoRoot(t)
	pluginsDir := t.TempDir()
	storeDir := t.TempDir()
	targetDir := t.TempDir()
	fakeBinDir := t.TempDir()
	argsLog := filepath.Join(t.TempDir(), "rex-args.log")

	writeFakeBin(t, fakeBinDir, "pi", `echo "pi $@"`)
	writeFakeBin(t, fakeBinDir, "rex", `
printf '%s\n' "$*" >> "`+argsLog+`"
case "$1" in
  whoami) echo '{"rex_version":"1.0.2","session_id":"session:main"}' ;;
  ls) echo '{"sessions":[{"session_id":"session:main","label":"Main"}]}' ;;
  new) echo '{"session_id":"session:new","window_id":"window:new"}' ;;
  window) echo '{"window_id":"window:tab","block_ids":["block:tab1"],"revision":10}' ;;
  split) echo '{"anchor_id":"block:parent","block_ids":["block:split1"],"split_ids":["split:1"],"revision":11}' ;;
  *) echo "unexpected rex args: $*" >&2; exit 1 ;;
esac
`)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_BLOCK", "block:parent")
	t.Setenv("BB_THREAD_ID", "")

	cfg := config.Resolved{
		DefaultRunner: "auto",
		StoreDir:      storeDir,
		PluginsDir:    pluginsDir,
		Agents: map[string]config.AgentSpec{
			"pi": {Binary: "pi", Args: []string{"--name", "{{.Title}}", "@{{.File}}", "{{.Prompt}}"}},
		},
	}

	ctx := context.Background()
	if _, err := Install(ctx, cfg, InstallOptions{Source: filepath.Join(root, "runners", "rex", "hof-runner-rex")}); err != nil {
		t.Fatalf("Install(rex) error = %v", err)
	}

	// 1. Discover exposes placement option with window default and 4 split directions.
	disc, err := Discover(ctx, cfg, targetDir)
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	var rexRunner *RunnerInfo
	for i := range disc.Runners {
		if disc.Runners[i].ID == "rex" {
			rexRunner = &disc.Runners[i]
			break
		}
	}
	if rexRunner == nil {
		t.Fatalf("rex runner not found in Discover: %+v", disc.Runners)
	}
	var placementOpt, sessionOpt *OptionSpec
	for i := range rexRunner.Options {
		switch rexRunner.Options[i].Name {
		case "placement":
			placementOpt = &rexRunner.Options[i]
		case "session":
			sessionOpt = &rexRunner.Options[i]
		}
	}
	if placementOpt == nil {
		t.Fatalf("rex options missing placement: %+v", rexRunner.Options)
	}
	if placementOpt.Default != "window" {
		t.Errorf("placement default = %q, want window", placementOpt.Default)
	}
	wantChoices := []string{"window", "right", "left", "below", "above"}
	if !reflect.DeepEqual(placementOpt.Choices, wantChoices) {
		t.Errorf("placement choices = %v, want %v", placementOpt.Choices, wantChoices)
	}
	if sessionOpt == nil || !reflect.DeepEqual(sessionOpt.Choices, []string{"Main"}) {
		t.Errorf("session option = %+v, want choices [Main]", sessionOpt)
	}

	doc, err := store.Save(storeDir, store.SaveInput{
		Title:     "Split task",
		TargetDir: targetDir,
		Body:      "# Handoff\n\nDetails.\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	launchRex := func(opts map[string]string, dryRun bool) (LaunchResult, error) {
		return Launch(ctx, cfg, LaunchRequest{
			Runner:   "rex",
			Doc:      doc,
			Agent:    "pi",
			NoSkills: true,
			DryRun:   dryRun,
			Options:  opts,
		})
	}

	// 2. Dry-run split inside Rex renders rex split anchored to $REX_BLOCK with env and label flags, without invoking rex split.
	if err := os.WriteFile(argsLog, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dryRes, err := launchRex(map[string]string{"placement": "right"}, true)
	if err != nil {
		t.Fatalf("Launch(rex split dry-run) error = %v", err)
	}
	for _, want := range []string{
		" split ",
		" --split right ",
		" -b block:parent ",
		" --cwd ",
		" --interactive ",
		" --keep-open ",
		" --env HOF_HANDOFF_ID=" + doc.ID,
		" --label 'Split task' ",
		" --json -- ",
	} {
		if !strings.Contains(dryRes.Command, want) {
			t.Errorf("dry-run split command missing %q:\n%s", want, dryRes.Command)
		}
	}
	loggedAfterDry, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(loggedAfterDry), "split") {
		t.Errorf("dry-run unexpectedly executed rex split:\n%s", loggedAfterDry)
	}

	// 3. Executed split launches for all 4 directions inside Rex anchor to $REX_BLOCK and parse block_ids[0] into ref.
	for _, dir := range []string{"right", "left", "below", "above"} {
		res, err := launchRex(map[string]string{"placement": dir}, false)
		if err != nil {
			t.Fatalf("Launch(rex split %s) error = %v", dir, err)
		}
		if !strings.Contains(res.Command, " split --split "+dir+" -b block:parent ") {
			t.Errorf("placement=%s command = %s", dir, res.Command)
		}
		if !strings.Contains(res.Command, "--env HOF_HANDOFF_ID="+doc.ID) {
			t.Errorf("placement=%s command missing HOF_HANDOFF_ID: %s", dir, res.Command)
		}
		if !strings.Contains(res.Command, "--label 'Split task'") {
			t.Errorf("placement=%s command missing --label: %s", dir, res.Command)
		}
		if res.Ref != "block:split1" {
			t.Errorf("placement=%s ref = %q, want block:split1", dir, res.Ref)
		}
		if res.Meta == nil || res.Meta["anchor_id"] != "block:parent" {
			t.Errorf("placement=%s meta = %+v, want anchor_id=block:parent", dir, res.Meta)
		}
	}

	// 4. Explicit placement=window inside Rex preserves `rex window new`.
	winRes, err := launchRex(map[string]string{"placement": "window"}, false)
	if err != nil {
		t.Fatalf("Launch(rex window) error = %v", err)
	}
	if !strings.Contains(winRes.Command, " window new ") || winRes.Ref != "window:tab" {
		t.Errorf("placement=window res = %+v", winRes)
	}

	// 5. Explicit session with split inside Rex passes -s <session> and omits -b $REX_BLOCK.
	sessSplitRes, err := launchRex(map[string]string{"placement": "below", "session": "Main"}, false)
	if err != nil {
		t.Fatalf("Launch(rex split with session) error = %v", err)
	}
	if !strings.Contains(sessSplitRes.Command, " split --split below -s Main ") {
		t.Errorf("session split command = %s", sessSplitRes.Command)
	}
	if strings.Contains(sessSplitRes.Command, " -b ") {
		t.Errorf("session split command should not pass -b when session is explicit: %s", sessSplitRes.Command)
	}
	if sessSplitRes.Session != "Main" || sessSplitRes.Ref != "block:split1" {
		t.Errorf("session split res = %+v", sessSplitRes)
	}

	// 6. Outside Rex with explicit session succeeds using -s <session>.
	t.Setenv("REX_BLOCK", "")
	outsideSessRes, err := launchRex(map[string]string{"placement": "left", "session": "Main"}, false)
	if err != nil {
		t.Fatalf("Launch(rex split outside rex with session) error = %v", err)
	}
	if !strings.Contains(outsideSessRes.Command, " split --split left -s Main ") {
		t.Errorf("outside-rex session split command = %s", outsideSessRes.Command)
	}

	// 7. Outside Rex with split placement and no session fails cleanly.
	_, err = launchRex(map[string]string{"placement": "right"}, false)
	if err == nil || !strings.Contains(err.Error(), "REX_BLOCK") || !strings.Contains(err.Error(), "session") {
		t.Fatalf("expected clear outside-Rex split validation error, got %v", err)
	}

	// 8. Outside Rex with placement=window and no session still falls back to `rex new`.
	outsideWinRes, err := launchRex(map[string]string{"placement": "window"}, false)
	if err != nil {
		t.Fatalf("Launch(rex window outside rex) error = %v", err)
	}
	if !strings.Contains(outsideWinRes.Command, " new ") || outsideWinRes.Session != "session:new" {
		t.Errorf("outside-rex window res = %+v", outsideWinRes)
	}

	// 9. Unknown placement fails cleanly with valid choices listed.
	_, err = launchRex(map[string]string{"placement": "diagonal"}, false)
	if err == nil || !strings.Contains(err.Error(), "invalid placement") || !strings.Contains(err.Error(), "window") {
		t.Fatalf("expected invalid placement error, got %v", err)
	}
}
