package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

func TestEndToEndSaveLaunchMountIgnoreAndUnmount(t *testing.T) {
	home := t.TempDir()
	storeDir := filepath.Join(t.TempDir(), "store")
	skillsSrc := filepath.Join(t.TempDir(), "skills-src")
	targetRepo := t.TempDir()

	for _, name := range []string{"tdd", "code-review", "higgsfield"} {
		if err := os.MkdirAll(filepath.Join(skillsSrc, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillsSrc, name, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfgYAML := "store_dir: " + storeDir + "\nskills:\n  source: " + skillsSrc + "\n  ignore:\n    - higgsfield\n"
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

	// 2. Launch via manual runner, ignoring code-review on top of global higgsfield ignore.
	var launchOut bytes.Buffer
	app.Stdout = &launchOut
	if err := app.Run([]string{"-c", cfgPath, "launch", "--runner", "manual", "--file", saved.ID, "--ignore", "code-review", "--json"}); err != nil {
		t.Fatalf("launch error = %v (stderr=%s)", err, errBuf.String())
	}
	var launched struct {
		Runner        string            `json:"runner"`
		Commands      map[string]string `json:"commands"`
		UnmountCmd    string            `json:"unmount_cmd"`
		MountedSkills struct {
			Mounted []string `json:"mounted"`
			Ignored []string `json:"ignored"`
		} `json:"mounted_skills"`
	}
	if err := json.Unmarshal(launchOut.Bytes(), &launched); err != nil {
		t.Fatalf("parse launch json: %v", err)
	}
	if !reflect.DeepEqual(launched.MountedSkills.Mounted, []string{"tdd"}) {
		t.Fatalf("Mounted = %v, want [tdd]", launched.MountedSkills.Mounted)
	}
	if !reflect.DeepEqual(launched.MountedSkills.Ignored, []string{"code-review", "higgsfield"}) {
		t.Fatalf("Ignored = %v, want [code-review higgsfield]", launched.MountedSkills.Ignored)
	}
	if !strings.Contains(launched.Commands["pi"], saved.File) || launched.UnmountCmd == "" {
		t.Fatalf("launched = %+v", launched)
	}

	// Verify skill exists inside targetRepo/.agents/skills/tdd.
	if _, err := os.Stat(filepath.Join(targetRepo, ".agents", "skills", "tdd", "SKILL.md")); err != nil {
		t.Fatalf("expected mounted skill in targetRepo: %v", err)
	}

	// 3. Unmount --all removes mounted skill cleanly.
	var unmountOut bytes.Buffer
	app.Stdout = &unmountOut
	if err := app.Run([]string{"-c", cfgPath, "unmount", "--all", "--json"}); err != nil {
		t.Fatalf("unmount --all error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetRepo, ".agents", "skills", "tdd")); !os.IsNotExist(err) {
		t.Fatalf("expected tdd to be removed after unmount")
	}
}

var _ runner.Exec = stubExec{}
