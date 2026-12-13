package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramory-l/hof/internal/runner"
)

type stubExec struct {
	bins map[string]string
	env  map[string]string
}

func (s stubExec) LookPath(file string) (string, error) {
	if p, ok := s.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func (s stubExec) Getenv(k string) string { return s.env[k] }

func (s stubExec) Run(_ context.Context, _, _ string, _ ...string) ([]byte, []byte, error) {
	return nil, nil, errors.New("not git")
}

func TestEndToEndSaveDiscoverLaunchManualAndSkillsSync(t *testing.T) {
	home := t.TempDir()
	storeDir := filepath.Join(t.TempDir(), "store")
	skillsSrc := filepath.Join(t.TempDir(), "skills-src")
	skillsTarget := filepath.Join(t.TempDir(), "skills-dst")
	targetRepo := t.TempDir()

	if err := os.MkdirAll(filepath.Join(skillsSrc, "tdd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillsSrc, "tdd", "SKILL.md"), []byte("---\nname: tdd\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfgYAML := "store_dir: " + storeDir + "\nskills:\n  source: " + skillsSrc + "\n  targets:\n    - name: test-agent\n      dir: " + skillsTarget + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	ex := stubExec{
		bins: map[string]string{"pi": "/usr/local/bin/pi"},
		env:  map[string]string{},
	}

	// 1. Save handoff from stdin.
	var saveOut, errBuf bytes.Buffer
	app := App{
		Stdin:  strings.NewReader("# Handoff\n\nImplement vertical slice 01.\n"),
		Stdout: &saveOut,
		Stderr: &errBuf,
		Exec:   ex,
		Home:   home,
		Getenv: func(string) string { return "" },
	}
	if err := app.Run([]string{"-c", cfgPath, "save", "--dir", targetRepo, "--title", "Slice 01", "--json"}); err != nil {
		t.Fatalf("save error = %v (stderr=%s)", err, errBuf.String())
	}
	var saved struct {
		ID   string `json:"id"`
		File string `json:"file"`
	}
	if err := json.Unmarshal(saveOut.Bytes(), &saved); err != nil {
		t.Fatalf("parse save json: %v", err)
	}
	if saved.ID == "" || saved.File == "" {
		t.Fatalf("saved = %+v", saved)
	}

	// 2. Launch via manual runner (auto-syncs skills too!).
	var launchOut bytes.Buffer
	app.Stdout = &launchOut
	if err := app.Run([]string{"-c", cfgPath, "launch", "--runner", "manual", "--file", saved.ID, "--json"}); err != nil {
		t.Fatalf("launch error = %v", err)
	}
	var launched struct {
		Runner   string            `json:"runner"`
		Commands map[string]string `json:"commands"`
	}
	if err := json.Unmarshal(launchOut.Bytes(), &launched); err != nil {
		t.Fatalf("parse launch json: %v", err)
	}
	if launched.Runner != "manual" || !strings.Contains(launched.Commands["pi"], saved.File) {
		t.Fatalf("launched = %+v", launched)
	}

	// Verify auto-sync created the symlink in skillsTarget.
	if _, err := os.Lstat(filepath.Join(skillsTarget, "tdd")); err != nil {
		t.Fatalf("expected auto-synced skill symlink in %s: %v", skillsTarget, err)
	}

	// 3. Clean skills target.
	var cleanOut bytes.Buffer
	app.Stdout = &cleanOut
	if err := app.Run([]string{"-c", cfgPath, "skills", "clean", "--target", "test-agent", "--json"}); err != nil {
		t.Fatalf("skills clean error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(skillsTarget, "tdd")); !os.IsNotExist(err) {
		t.Fatalf("expected symlink to be cleaned")
	}
}

var _ runner.Exec = stubExec{}
