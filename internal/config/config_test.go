package config

import (
	"os"
	"path/filepath"
	"reflect"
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
	if got, want := res.StoreDir, filepath.Join(tmp, "hof"); got != want {
		t.Errorf("StoreDir = %q, want %q", got, want)
	}
	if res.Skills.Enabled() {
		t.Errorf("Skills.Enabled() = true, want false when source is unset")
	}
	dests, err := res.Skills.EffectiveDests()
	if err != nil || !reflect.DeepEqual(dests, []string{".agents/skills"}) {
		t.Errorf("EffectiveDests() = (%v, %v), want [.agents/skills]", dests, err)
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

func TestResolveRejectsEscapingSkillDest(t *testing.T) {
	cfgFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgFile, []byte("skills:\n  source: /tmp/skills\n  dests:\n    - ../outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(Options{FlagConfig: cfgFile, Getenv: func(string) string { return "" }}); err == nil {
		t.Fatal("expected error for escaping dest path")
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
  dests:
    - .agents/skills
    - .claude/skills
  ignore:
    - higgsfield
    - cloudflare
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

	res, err := Resolve(Options{
		HomeDir: home,
		Getenv:  func(string) string { return "" },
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
	if !res.Skills.Enabled() {
		t.Errorf("Skills.Enabled() = false, want true")
	}
	if want := []string{"higgsfield", "cloudflare"}; !reflect.DeepEqual(res.Skills.Ignore, want) {
		t.Errorf("Skills.Ignore = %v, want %v", res.Skills.Ignore, want)
	}
	dests, err := res.Skills.EffectiveDests()
	if err != nil || !reflect.DeepEqual(dests, []string{".agents/skills", ".claude/skills"}) {
		t.Errorf("EffectiveDests() = (%v, %v)", dests, err)
	}
	if got, want := res.Agents["myagent"].Binary, filepath.Join(home, "bin", "myagent"); got != want {
		t.Errorf("Agents[myagent].Binary = %q, want %q", got, want)
	}
}
