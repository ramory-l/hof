package runner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramory-l/hof/internal/config"
	"github.com/ramory-l/hof/internal/store"
)

type fakeExec struct {
	bins  map[string]string
	env   map[string]string
	calls []string
	runFn func(dir, name string, args ...string) ([]byte, []byte, error)
}

func (f *fakeExec) LookPath(file string) (string, error) {
	if p, ok := f.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func (f *fakeExec) Getenv(key string) string {
	return f.env[key]
}

func (f *fakeExec) Run(_ context.Context, dir, name string, args ...string) ([]byte, []byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.runFn != nil {
		return f.runFn(dir, name, args...)
	}
	return nil, nil, nil
}

func TestDiscoverMatchesBBProjectAndCustomRunner(t *testing.T) {
	targetDir := t.TempDir()
	canonTarget := canonicalDir(targetDir)

	ex := &fakeExec{
		bins: map[string]string{
			"bb":     "/usr/local/bin/bb",
			"zellij": "/opt/homebrew/bin/zellij",
			"pi":     "/usr/local/bin/pi",
		},
		env: map[string]string{
			"BB_THREAD_ID": "thr_parent",
			"ZELLIJ":       "1",
		},
		runFn: func(_, name string, args ...string) ([]byte, []byte, error) {
			joined := name + " " + strings.Join(args, " ")
			switch {
			case joined == "git rev-parse --show-toplevel":
				return []byte(canonTarget + "\n"), nil, nil
			case joined == "git rev-parse --abbrev-ref HEAD":
				return []byte("main\n"), nil, nil
			case joined == "bb status --json":
				return []byte(`{"serverId":"srv_1"}`), nil, nil
			case joined == "bb project list --json":
				return []byte(fmt.Sprintf(`[{"id":"proj_123","name":"demo","sources":[{"path":%q}]}]`, canonTarget)), nil, nil
			case joined == "bb provider list --json":
				return []byte(`[{"id":"codex","available":true},{"id":"pi","available":true},{"id":"off","available":false}]`), nil, nil
			case joined == "zellij list-sessions --short --no-formatting":
				return []byte("main\n"), nil, nil
			case strings.HasPrefix(joined, "sh -c command -v rex"):
				return []byte("/usr/local/bin/rex\n"), nil, nil
			default:
				return nil, nil, errors.New("unexpected: " + joined)
			}
		},
	}

	cfg := config.Resolved{
		Runners: map[string]config.RunnerSpec{
			"rex": {
				Description: "Custom rex runner",
				Detect:      "command -v rex",
				Launch:      "rex start --cwd {{shellquote .Dir}} --prompt-file {{shellquote .File}}",
			},
		},
	}

	res, err := Discover(context.Background(), ex, cfg, targetDir)
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if !res.Target.IsGit || res.Target.GitBranch != "main" {
		t.Errorf("Target = %+v", res.Target)
	}

	byID := map[string]RunnerInfo{}
	for _, r := range res.Runners {
		byID[r.ID] = r
	}
	if !byID["bb"].Available || byID["bb"].ProjectID != "proj_123" || len(byID["bb"].Providers) != 2 {
		t.Errorf("bb runner = %+v", byID["bb"])
	}
	if !byID["zellij"].Available {
		t.Errorf("zellij runner = %+v", byID["zellij"])
	}
	if byID["tmux"].Available {
		t.Errorf("tmux runner should be unavailable")
	}
	if !byID["rex"].Available || byID["rex"].Kind != "custom" {
		t.Errorf("rex runner = %+v", byID["rex"])
	}
	if !byID["manual"].Available {
		t.Errorf("manual runner should always be available")
	}
}

func TestLaunchBBSpawnsAndExtractsThreadID(t *testing.T) {
	targetDir := t.TempDir()
	canonTarget := canonicalDir(targetDir)
	handoffFile := filepath.Join(t.TempDir(), "handoff.md")

	ex := &fakeExec{
		bins: map[string]string{"bb": "/usr/local/bin/bb"},
		env:  map[string]string{"BB_THREAD_ID": "thr_src"},
		runFn: func(_, name string, args ...string) ([]byte, []byte, error) {
			joined := name + " " + strings.Join(args, " ")
			switch {
			case joined == "git rev-parse --show-toplevel":
				return []byte(canonTarget + "\n"), nil, nil
			case joined == "git rev-parse --abbrev-ref HEAD":
				return []byte("main\n"), nil, nil
			case joined == "bb project list --json":
				return []byte(fmt.Sprintf(`[{"id":"proj_netrun","name":"netrun","sources":[{"path":%q}]}]`, canonTarget)), nil, nil
			case strings.HasPrefix(joined, "bb thread spawn"):
				return []byte(`{"id":"thr_new99"}`), nil, nil
			default:
				return nil, nil, nil
			}
		},
	}

	res, err := Launch(context.Background(), ex, config.Resolved{}, LaunchRequest{
		Runner: "bb",
		Doc: store.Document{
			Meta: store.Meta{
				Title:        "Mantling",
				TargetDir:    targetDir,
				SourceThread: "thr_src",
			},
			File: handoffFile,
			Body: "# Handoff\n\nDo mantling.\n",
		},
		Mode:     "child",
		Env:      "worktree",
		Provider: "codex",
	})
	if err != nil {
		t.Fatalf("Launch(bb) error = %v", err)
	}
	if res.ThreadID != "thr_new99" || res.Ref != "@thread:thr_new99" {
		t.Errorf("LaunchResult = %+v", res)
	}
	if !strings.Contains(res.Command, "'--parent-self'") || !strings.Contains(res.Command, "'--new-environment' 'worktree'") {
		t.Errorf("Command = %s", res.Command)
	}
}

func TestLaunchCustomRunnerRendersTemplate(t *testing.T) {
	targetDir := t.TempDir()
	handoffFile := filepath.Join(t.TempDir(), "doc.md")

	var ranCmd string
	ex := &fakeExec{
		runFn: func(_, name string, args ...string) ([]byte, []byte, error) {
			if name == "sh" && len(args) == 2 && args[0] == "-c" {
				ranCmd = args[1]
				return []byte("spawned ok\n"), nil, nil
			}
			return nil, nil, errors.New("not git")
		},
	}

	cfg := config.Resolved{
		Runners: map[string]config.RunnerSpec{
			"rex": {
				Launch: "rex start --cwd {{shellquote .Dir}} --file {{shellquote .File}} --title {{shellquote .Title}}",
			},
		},
	}

	res, err := Launch(context.Background(), ex, cfg, LaunchRequest{
		Runner: "rex",
		Doc: store.Document{
			Meta: store.Meta{Title: "Fix bug", TargetDir: targetDir},
			File: handoffFile,
		},
	})
	if err != nil {
		t.Fatalf("Launch(rex) error = %v", err)
	}
	if !strings.Contains(ranCmd, "rex start --cwd") || !strings.Contains(ranCmd, handoffFile) {
		t.Errorf("ranCmd = %q", ranCmd)
	}
	if res.Output != "spawned ok" {
		t.Errorf("Output = %q", res.Output)
	}
}
