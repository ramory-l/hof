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

func TestCLIReportReportsShowAndAutoUnmount(t *testing.T) {
	home := t.TempDir()
	storeDir := filepath.Join(t.TempDir(), "store")
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	skillsSrc := filepath.Join(t.TempDir(), "skills-src")
	targetRepo := t.TempDir()
	fakeBinDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(fakeBinDir, "pi"), []byte("#!/bin/sh\necho pi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rexShim := `#!/usr/bin/env bash
case "$1" in
  whoami) echo '{"rex_version":"1.0","session_id":"sess_1"}' ;;
  ls) echo '{"sessions":[{"session_id":"sess_1","label":"Main"}]}' ;;
  window|new) echo '{"session_id":"sess_1","window_id":"win_2"}' ;;
  block) echo '{"block":{"id":"block:parent"}}' ;;
  send) cat >/dev/null ;;
  *) echo "unexpected rex: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(fakeBinDir, "rex"), []byte(rexShim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_BLOCK", "block:parent")
	t.Setenv("BB_THREAD_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("ZELLIJ", "")

	for _, name := range []string{"tdd"} {
		if err := os.MkdirAll(filepath.Join(skillsSrc, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillsSrc, name, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfgYAML := "store_dir: " + storeDir + "\nplugins_dir: " + pluginsDir + "\nskills:\n  source: " + skillsSrc + "\nagents:\n  pi:\n    binary: pi\n    args: [\"{{.Prompt}}\"]\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	wd, _ := os.Getwd()
	rexPlugin := filepath.Clean(filepath.Join(wd, "..", "..", "runners", "rex", "hof-runner-rex"))
	var outBuf, errBuf bytes.Buffer
	app := App{
		Stdin:  strings.NewReader("# Handoff\n\nImplement report.\n"),
		Stdout: &outBuf,
		Stderr: &errBuf,
		Home:   home,
		Getenv: os.Getenv,
	}

	if err := app.Run([]string{"-c", cfgPath, "install", "runner", rexPlugin, "--json"}); err != nil {
		t.Fatalf("install rex error = %v (stderr=%s)", err, errBuf.String())
	}

	// 1. Save captures active rex parent and defaults report_mode to brief.
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "save", "--dir", targetRepo, "--title", "Report Feature", "--json"}); err != nil {
		t.Fatalf("save error = %v (stderr=%s)", err, errBuf.String())
	}
	var saved struct {
		ID         string `json:"id"`
		ReportMode string `json:"report_mode"`
		Parent     struct {
			Runner string         `json:"runner"`
			Target map[string]any `json:"target"`
		} `json:"parent"`
	}
	if err := json.Unmarshal(outBuf.Bytes(), &saved); err != nil {
		t.Fatalf("parse save json: %v", err)
	}
	if saved.ReportMode != "brief" || saved.Parent.Runner != "rex" || saved.Parent.Target["block_id"] != "block:parent" {
		t.Fatalf("saved = %+v", saved)
	}

	// 2. Launch mounts tdd into targetRepo and saves launch sidecar.
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "launch", "--runner", "rex", "--file", saved.ID, "--json"}); err != nil {
		t.Fatalf("launch error = %v (stderr=%s)", err, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(targetRepo, ".agents", "skills", "tdd", "SKILL.md")); err != nil {
		t.Fatalf("expected tdd mounted: %v", err)
	}

	// 3. Child reports done with --from-file - and auto-resolved --id from --dir targetRepo.
	t.Setenv("REX_BLOCK", "block:child")
	app.Stdin = strings.NewReader("## Summary\n\nImplemented everything cleanly.\n")
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "report", "--dir", targetRepo, "--status", "done", "--summary", "Done cleanly", "--from-file", "-", "--json"}); err != nil {
		t.Fatalf("report error = %v (stderr=%s)", err, errBuf.String())
	}
	var repRes struct {
		Report struct {
			ID              string   `json:"id"`
			HandoffID       string   `json:"handoff_id"`
			Status          string   `json:"status"`
			Delivered       bool     `json:"delivered"`
			DeliveryRunner  string   `json:"delivery_runner"`
			DeliveryMethod  string   `json:"delivery_method"`
			UnmountedSkills []string `json:"unmounted_skills"`
			File            string   `json:"file"`
		} `json:"report"`
	}
	if err := json.Unmarshal(outBuf.Bytes(), &repRes); err != nil {
		t.Fatalf("parse report json: %v", err)
	}
	if repRes.Report.HandoffID != saved.ID || !repRes.Report.Delivered || repRes.Report.DeliveryRunner != "rex" {
		t.Fatalf("repRes = %+v", repRes)
	}
	if !reflect.DeepEqual(repRes.Report.UnmountedSkills, []string{"tdd"}) {
		t.Fatalf("UnmountedSkills = %v, want [tdd]", repRes.Report.UnmountedSkills)
	}
	if _, err := os.Stat(filepath.Join(targetRepo, ".agents", "skills", "tdd")); !os.IsNotExist(err) {
		t.Fatalf("expected tdd to be auto-unmounted on done")
	}

	// 4. `hof reports --id <id> --json` lists the saved report.
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "reports", "--id", saved.ID, "--json"}); err != nil {
		t.Fatalf("reports error = %v", err)
	}
	var listed []map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &listed); err != nil {
		t.Fatalf("parse reports json: %v", err)
	}
	if len(listed) != 1 || listed[0]["id"] != repRes.Report.ID {
		t.Fatalf("listed = %+v", listed)
	}

	// 5. `hof show <id> --json` includes linked reports.
	outBuf.Reset()
	if err := app.Run([]string{"-c", cfgPath, "show", saved.ID, "--json"}); err != nil {
		t.Fatalf("show error = %v", err)
	}
	var shown struct {
		ID      string           `json:"id"`
		Reports []map[string]any `json:"reports"`
	}
	if err := json.Unmarshal(outBuf.Bytes(), &shown); err != nil {
		t.Fatalf("parse show json: %v", err)
	}
	if len(shown.Reports) != 1 || shown.Reports[0]["id"] != repRes.Report.ID {
		t.Fatalf("shown.Reports = %+v", shown.Reports)
	}
}
