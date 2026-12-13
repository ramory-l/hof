package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCLISaveLaunchManualSetRunnerAndUnmount(t *testing.T) {
	home := t.TempDir()
	storeDir := filepath.Join(t.TempDir(), "store")
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	skillsSrc := filepath.Join(t.TempDir(), "skills-src")
	targetRepo := t.TempDir()
	fakeBinDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(fakeBinDir, "pi"), []byte("#!/bin/sh\necho pi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, name := range []string{"tdd", "code-review", "higgsfield"} {
		if err := os.MkdirAll(filepath.Join(skillsSrc, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillsSrc, name, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfgYAML := "store_dir: " + storeDir + "\nplugins_dir: " + pluginsDir + "\nskills:\n  source: " + skillsSrc + "\n  ignore:\n    - higgsfield\nagents:\n  pi:\n    binary: pi\n    args: [\"--name\", \"{{.Title}}\", \"@{{.File}}\", \"{{.Prompt}}\"]\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Install official rex plugin from local path via `hof install runner`.
	wd, _ := os.Getwd()
	rexPlugin := filepath.Clean(filepath.Join(wd, "..", "..", "runners", "rex", "hof-runner-rex"))
	var outBuf, errBuf bytes.Buffer
	app := App{
		Stdin:  strings.NewReader("# Handoff\n\nImplement vertical slice 01.\n"),
		Stdout: &outBuf,
		Stderr: &errBuf,
		Home:   home,
		Getenv: func(string) string { return "" },
	}
	if err := app.Run([]string{"-c", cfgPath, "install", "runner", rexPlugin, "--json"}); err != nil {
		t.Fatalf("install runner error = %v (stderr=%s)", err, errBuf.String())
	}

	// 2. Set default runner to rex.
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "set", "runner", "rex"}); err != nil {
		t.Fatalf("set runner rex error = %v", err)
	}
	if !strings.Contains(outBuf.String(), `Default runner set to "rex"`) {
		t.Fatalf("unexpected set runner output: %s", outBuf.String())
	}

	// 3. Save handoff from stdin.
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "save", "--dir", targetRepo, "--title", "Slice 01", "--json"}); err != nil {
		t.Fatalf("save error = %v (stderr=%s)", err, errBuf.String())
	}
	var saved struct {
		ID   string `json:"id"`
		File string `json:"file"`
	}
	if err := json.Unmarshal(outBuf.Bytes(), &saved); err != nil {
		t.Fatalf("parse save json: %v", err)
	}

	// 4. Launch via manual runner, ignoring code-review on top of global higgsfield ignore.
	outBuf.Reset()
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
	if err := json.Unmarshal(outBuf.Bytes(), &launched); err != nil {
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

	// 5. Unmount --all removes mounted skill cleanly.
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "unmount", "--all", "--json"}); err != nil {
		t.Fatalf("unmount --all error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetRepo, ".agents", "skills", "tdd")); !os.IsNotExist(err) {
		t.Fatalf("expected tdd to be removed after unmount")
	}
}
