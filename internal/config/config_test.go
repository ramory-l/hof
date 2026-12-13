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
	if res.DefaultRunner != DefaultRunnerAuto {
		t.Errorf("DefaultRunner = %q, want auto", res.DefaultRunner)
	}
	if got, want := res.StoreDir, filepath.Join(tmp, "hof"); got != want {
		t.Errorf("StoreDir = %q, want %q", got, want)
	}
	if got, want := res.PluginsDir, filepath.Join(home, ".config", "hof", "plugins"); got != want {
		t.Errorf("PluginsDir = %q, want %q", got, want)
	}
	if res.Skills.Enabled() {
		t.Errorf("Skills.Enabled() = true, want false")
	}
}

func TestResolveLoadsAndSetDefaultRunnerPreservesFields(t *testing.T) {
	home := t.TempDir()
	cfgPath := filepath.Join(home, ".config", "hof", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	initial := `
skills:
  source: ~/homerepo/skills
  dests:
    - .agents/skills
  ignore:
    - higgsfield
agents:
  pi:
    binary: pi
    args: ["--name", "{{.Title}}", "@{{.File}}", "{{.Prompt}}"]
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SetDefaultRunner(cfgPath, "rex"); err != nil {
		t.Fatalf("SetDefaultRunner() error = %v", err)
	}

	res, err := Resolve(Options{HomeDir: home, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if res.DefaultRunner != "rex" {
		t.Errorf("DefaultRunner = %q, want rex", res.DefaultRunner)
	}
	if want := []string{"higgsfield"}; !reflect.DeepEqual(res.Skills.Ignore, want) {
		t.Errorf("Skills.Ignore = %v, want %v", res.Skills.Ignore, want)
	}
	if res.Agents["pi"].Binary != "pi" {
		t.Errorf("Agents[pi] lost after SetDefaultRunner: %+v", res.Agents)
	}

	// Update default_runner again.
	if err := SetDefaultRunner(cfgPath, "auto"); err != nil {
		t.Fatalf("second SetDefaultRunner() error = %v", err)
	}
	res2, err := Resolve(Options{HomeDir: home, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if res2.DefaultRunner != "auto" {
		t.Errorf("DefaultRunner = %q, want auto", res2.DefaultRunner)
	}
}
