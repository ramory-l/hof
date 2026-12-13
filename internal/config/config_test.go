package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveMissingDefaultConfigUsesDefaults(t *testing.T) {
	home := t.TempDir()
	tmp := t.TempDir()

	res, err := Resolve(Options{
		HomeDir: home,
		TempDir: tmp,
		Getenv:  func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if res.ConfigPath != "" {
		t.Errorf("ConfigPath = %q, want empty", res.ConfigPath)
	}
	wantStore := filepath.Join(tmp, "hof")
	if res.StoreDir != wantStore {
		t.Errorf("StoreDir = %q, want %q", res.StoreDir, wantStore)
	}
	if res.Skills.ShouldAutoSyncOnLaunch() {
		t.Errorf("ShouldAutoSyncOnLaunch() = true, want false when unconfigured")
	}
}

func TestResolveExplicitMissingConfigErrors(t *testing.T) {
	_, err := Resolve(Options{
		FlagConfig: filepath.Join(t.TempDir(), "does-not-exist.yaml"),
		Getenv:     func(string) string { return "" },
	})
	if err == nil {
		t.Fatal("Resolve() expected error for missing explicit config, got nil")
	}
}

func TestResolveLoadsAndExpandsYAML(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".config", "hof")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgFile := filepath.Join(cfgDir, "config.yaml")
	yamlContent := `
store_dir: ~/cache/hof-docs
skills:
  source: ~/homerepo/skills
  targets:
    - name: bb
      dir: ~/.bb/skills
    - name: codex
      dir: $CODEX_HOME/skills
    - name: disabled
      dir: ~/.disabled/skills
      enabled: false
runners:
  rex:
    description: Custom rex runner
    detect: command -v rex
    launch: rex start --cwd {{shellquote .Dir}} --prompt-file {{shellquote .File}}
agents:
  myagent:
    binary: ~/bin/myagent
    args: ["--file", "{{.File}}"]
`
	if err := os.WriteFile(cfgFile, []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"CODEX_HOME": filepath.Join(home, "custom-codex"),
	}
	res, err := Resolve(Options{
		HomeDir: home,
		Getenv:  func(k string) string { return env[k] },
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if res.ConfigPath != cfgFile {
		t.Errorf("ConfigPath = %q, want %q", res.ConfigPath, cfgFile)
	}
	if got, want := res.StoreDir, filepath.Join(home, "cache", "hof-docs"); got != want {
		t.Errorf("StoreDir = %q, want %q", got, want)
	}
	if got, want := res.Skills.Source, filepath.Join(home, "homerepo", "skills"); got != want {
		t.Errorf("Skills.Source = %q, want %q", got, want)
	}
	if !res.Skills.ShouldAutoSyncOnLaunch() {
		t.Errorf("ShouldAutoSyncOnLaunch() = false, want true")
	}
	if len(res.Skills.Targets) != 3 {
		t.Fatalf("len(Targets) = %d, want 3", len(res.Skills.Targets))
	}
	if got, want := res.Skills.Targets[1].Dir, filepath.Join(home, "custom-codex", "skills"); got != want {
		t.Errorf("Targets[1].Dir = %q, want %q", got, want)
	}
	if res.Skills.Targets[2].IsEnabled() {
		t.Errorf("Targets[2].IsEnabled() = true, want false")
	}
	if res.Runners["rex"].Detect != "command -v rex" {
		t.Errorf("Runners[rex].Detect = %q", res.Runners["rex"].Detect)
	}
	if got, want := res.Agents["myagent"].Binary, filepath.Join(home, "bin", "myagent"); got != want {
		t.Errorf("Agents[myagent].Binary = %q, want %q", got, want)
	}
}
