package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"github.com/ramory-l/hof/internal/config"
	"github.com/ramory-l/hof/internal/skills"
	"github.com/ramory-l/hof/internal/store"
)

// Exec abstracts external command execution and environment inspection for testability.
type Exec interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, dir string, name string, args ...string) (stdout, stderr []byte, err error)
	Getenv(key string) string
}

// OSExec is the real OS-backed Exec implementation.
type OSExec struct{}

func (OSExec) LookPath(file string) (string, error) { return exec.LookPath(file) }
func (OSExec) Getenv(key string) string             { return os.Getenv(key) }
func (OSExec) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.Bytes(), errBuf.Bytes(), err
}

// TargetInfo describes the resolved target directory.
type TargetInfo struct {
	Dir       string `json:"dir"`
	Name      string `json:"name"`
	IsGit     bool   `json:"is_git"`
	GitRoot   string `json:"git_root,omitempty"`
	GitBranch string `json:"git_branch,omitempty"`
}

// CurrentInfo describes the caller's environment.
type CurrentInfo struct {
	Dir        string `json:"dir"`
	BBThreadID string `json:"bb_thread_id,omitempty"`
}

// SkillsSummary reports available master skills, default ignores, and active mounts.
type SkillsSummary struct {
	Source        string   `json:"source"`
	Dests         []string `json:"dests"`
	Available     []string `json:"available"`
	DefaultIgnore []string `json:"default_ignore,omitempty"`
	Mounted       []string `json:"mounted,omitempty"`
}

// AgentInfo describes a detected CLI coding agent.
type AgentInfo struct {
	ID        string `json:"id"`
	Binary    string `json:"binary"`
	Available bool   `json:"available"`
}

// RunnerInfo describes one launch backend and its detected capabilities.
type RunnerInfo struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"` // builtin | custom
	Description string   `json:"description,omitempty"`
	Available   bool     `json:"available"`
	Reason      string   `json:"reason,omitempty"`
	ProjectID   string   `json:"project_id,omitempty"`
	ProjectName string   `json:"project_name,omitempty"`
	Providers   []string `json:"providers,omitempty"`
	Modes       []string `json:"modes,omitempty"`
	Envs        []string `json:"envs,omitempty"`
	InSession   *bool    `json:"in_session,omitempty"`
	Sessions    []string `json:"sessions,omitempty"`
}

// DiscoverResult is returned by `hof discover`.
type DiscoverResult struct {
	Target  TargetInfo     `json:"target"`
	Current CurrentInfo    `json:"current"`
	Skills  *SkillsSummary `json:"skills,omitempty"`
	Agents  []AgentInfo    `json:"agents"`
	Runners []RunnerInfo   `json:"runners"`
}

// LaunchRequest configures `hof launch`.
type LaunchRequest struct {
	Runner         string
	Doc            store.Document
	TargetDir      string
	Title          string
	Agent          string
	Mode           string // bb: root | child
	Env            string // bb: worktree | checkout
	BaseBranch     string // bb worktree base branch
	ProjectID      string // optional explicit bb project override
	Provider       string // bb provider override
	Model          string // bb model override
	ReasoningLevel string // bb reasoning level override
	PermissionMode string // bb permission mode override
	Session        string // zellij / tmux session name override
	IgnoreSkills   []string
	OnlySkills     []string
	NoSkills       bool
	DryRun         bool
}

// LaunchResult is returned by `hof launch`.
type LaunchResult struct {
	Runner        string              `json:"runner"`
	TargetDir     string              `json:"target_dir"`
	WorkDir       string              `json:"work_dir,omitempty"`
	EnvironmentID string              `json:"environment_id,omitempty"`
	File          string              `json:"file"`
	Title         string              `json:"title,omitempty"`
	DryRun        bool                `json:"dry_run,omitempty"`
	ThreadID      string              `json:"thread_id,omitempty"`
	Ref           string              `json:"ref,omitempty"`
	Agent         string              `json:"agent,omitempty"`
	Session       string              `json:"session,omitempty"`
	Command       string              `json:"command,omitempty"`
	Commands      map[string]string   `json:"commands,omitempty"`
	MountedSkills *skills.MountReport `json:"mounted_skills,omitempty"`
	UnmountCmd    string              `json:"unmount_cmd,omitempty"`
	Output        string              `json:"output,omitempty"`
}

// DefaultAgents returns the built-in CLI coding agent definitions.
func DefaultAgents() map[string]config.AgentSpec {
	return map[string]config.AgentSpec{
		"pi": {
			Binary: "pi",
			Args:   []string{"--name", "{{.Title}}", "@{{.File}}", "{{.Prompt}}"},
		},
		"codex": {
			Binary: "codex",
			Args:   []string{"{{.Prompt}}"},
		},
		"claude": {
			Binary: "claude",
			Args:   []string{"{{.Prompt}}"},
		},
		"agy": {
			Binary: "agy",
			Args:   []string{"-i", "{{.Prompt}}"},
		},
	}
}

// ResolveTarget resolves dir (defaulting to current working directory) and probes git metadata.
func ResolveTarget(ctx context.Context, ex Exec, dir string) (TargetInfo, error) {
	if ex == nil {
		ex = OSExec{}
	}
	if strings.TrimSpace(dir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return TargetInfo{}, fmt.Errorf("get working directory: %w", err)
		}
		dir = wd
	}
	home, _ := os.UserHomeDir()
	dir = config.ExpandPath(dir, home, ex.Getenv)
	abs, err := filepath.Abs(dir)
	if err != nil {
		return TargetInfo{}, fmt.Errorf("resolve target dir %s: %w", dir, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return TargetInfo{}, fmt.Errorf("target dir %s: %w", abs, err)
	}
	if !st.IsDir() {
		return TargetInfo{}, fmt.Errorf("target path %s is not a directory", abs)
	}

	info := TargetInfo{
		Dir:  abs,
		Name: filepath.Base(abs),
	}

	if out, _, err := ex.Run(ctx, abs, "git", "rev-parse", "--show-toplevel"); err == nil {
		root := strings.TrimSpace(string(out))
		if root != "" {
			info.IsGit = true
			info.GitRoot = root
		}
	}
	if info.IsGit {
		if out, _, err := ex.Run(ctx, abs, "git", "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
			info.GitBranch = strings.TrimSpace(string(out))
		}
	}
	return info, nil
}

// Discover probes target metadata, configured skills, available CLI agents, and launch runners.
func Discover(ctx context.Context, ex Exec, cfg config.Resolved, targetDir string) (DiscoverResult, error) {
	if ex == nil {
		ex = OSExec{}
	}
	target, err := ResolveTarget(ctx, ex, targetDir)
	if err != nil {
		return DiscoverResult{}, err
	}
	wd, _ := os.Getwd()

	var skillSummary *SkillsSummary
	if cfg.Skills.Enabled() {
		avail, err := skills.DiscoverSourceSkills(cfg.Skills.Source)
		if err == nil {
			dests, _ := cfg.Skills.EffectiveDests()
			skillSummary = &SkillsSummary{
				Source:        cfg.Skills.Source,
				Dests:         dests,
				Available:     avail,
				DefaultIgnore: cfg.Skills.Ignore,
				Mounted:       skills.MountedIn(cfg.Skills, target.Dir),
			}
		}
	}

	agents := discoverAgents(ex, cfg.Agents)

	runners := []RunnerInfo{
		discoverBB(ctx, ex, target),
		discoverZellij(ctx, ex),
		discoverTmux(ctx, ex),
	}

	customNames := make([]string, 0, len(cfg.Runners))
	for name := range cfg.Runners {
		customNames = append(customNames, name)
	}
	sort.Strings(customNames)
	for _, name := range customNames {
		runners = append(runners, discoverCustom(ctx, ex, name, cfg.Runners[name]))
	}

	runners = append(runners, RunnerInfo{
		ID:          "manual",
		Kind:        "builtin",
		Description: "Print handoff file path and ready-to-run launch commands",
		Available:   true,
	})

	return DiscoverResult{
		Target: target,
		Current: CurrentInfo{
			Dir:        wd,
			BBThreadID: strings.TrimSpace(ex.Getenv("BB_THREAD_ID")),
		},
		Skills:  skillSummary,
		Agents:  agents,
		Runners: runners,
	}, nil
}

// Launch mounts filtered skills into the active workspace and starts the chosen runner.
func Launch(ctx context.Context, ex Exec, cfg config.Resolved, req LaunchRequest) (LaunchResult, error) {
	if ex == nil {
		ex = OSExec{}
	}
	runnerID := strings.TrimSpace(req.Runner)
	if runnerID == "" {
		return LaunchResult{}, errors.New("--runner is required (e.g. bb, zellij, tmux, manual, or a custom runner from config)")
	}

	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = strings.TrimSpace(req.Doc.TargetDir)
	}
	target, err := ResolveTarget(ctx, ex, targetDir)
	if err != nil {
		return LaunchResult{}, err
	}
	req.TargetDir = target.Dir

	if strings.TrimSpace(req.Title) == "" {
		req.Title = strings.TrimSpace(req.Doc.Title)
	}
	if req.Title == "" {
		req.Title = "Handoff: " + target.Name
	}

	// BB handles its own mounting because worktree mode creates a fresh worktree
	// directory first via `bb environment create` and mounts skills into that path.
	if _, isCustom := cfg.Runners[runnerID]; !isCustom && runnerID == "bb" {
		return launchBB(ctx, ex, cfg, target, req)
	}

	var mountRep *skills.MountReport
	if cfg.Skills.Enabled() && !req.NoSkills {
		rep, err := skills.Mount(cfg.Skills, target.Dir, skills.MountOptions{
			Ignore:   req.IgnoreSkills,
			Only:     req.OnlySkills,
			StateDir: cfg.StoreDir,
			DryRun:   req.DryRun,
		})
		if err != nil {
			return LaunchResult{}, err
		}
		mountRep = &rep
	}

	var res LaunchResult
	if spec, ok := cfg.Runners[runnerID]; ok {
		res, err = launchCustom(ctx, ex, runnerID, spec, target, req)
	} else {
		switch runnerID {
		case "zellij":
			res, err = launchZellij(ctx, ex, cfg, target, req)
		case "tmux":
			res, err = launchTmux(ctx, ex, cfg, target, req)
		case "manual":
			res, err = launchManual(ctx, ex, cfg, target, req)
		default:
			err = fmt.Errorf("unknown runner %q (run `hof discover` to see available runners)", runnerID)
		}
	}
	if err != nil {
		// Roll back freshly mounted skills if the launch itself failed.
		if mountRep != nil && !req.DryRun {
			_, _ = skills.Unmount(cfg.Skills, target.Dir, skills.UnmountOptions{StateDir: cfg.StoreDir})
		}
		return LaunchResult{}, err
	}

	res.WorkDir = target.Dir
	if mountRep != nil {
		res.MountedSkills = mountRep
		if len(mountRep.Mounted) > 0 {
			res.UnmountCmd = "hof unmount --dir " + ShellQuote(target.Dir)
		}
	}
	return res, nil
}

func mergedAgents(custom map[string]config.AgentSpec) map[string]config.AgentSpec {
	out := DefaultAgents()
	for k, v := range custom {
		out[k] = v
	}
	return out
}

func discoverAgents(ex Exec, custom map[string]config.AgentSpec) []AgentInfo {
	all := mergedAgents(custom)
	order := []string{"pi", "codex", "claude", "agy"}
	seen := make(map[string]bool, len(all))
	var names []string
	for _, n := range order {
		if _, ok := all[n]; ok {
			names = append(names, n)
			seen[n] = true
		}
	}
	var extras []string
	for n := range all {
		if !seen[n] {
			extras = append(extras, n)
		}
	}
	sort.Strings(extras)
	names = append(names, extras...)

	res := make([]AgentInfo, 0, len(names))
	for _, n := range names {
		spec := all[n]
		bin := strings.TrimSpace(spec.Binary)
		if bin == "" {
			bin = n
		}
		_, err := ex.LookPath(bin)
		res = append(res, AgentInfo{
			ID:        n,
			Binary:    bin,
			Available: err == nil,
		})
	}
	return res
}

type templateData struct {
	Dir          string
	File         string
	Title        string
	Agent        string
	Prompt       string
	SourceThread string
	Mode         string
	Env          string
	Provider     string
	Model        string
}

func defaultPromptText(filePath string) string {
	return fmt.Sprintf("Read the handoff document at %s and continue the work described there. Verify the current workspace state before acting.", filePath)
}

func renderTemplate(tmpl string, data templateData) (string, error) {
	t, err := template.New("hof").Funcs(template.FuncMap{
		"shellquote": ShellQuote,
	}).Parse(tmpl)
	if err != nil {
		return "", fmt.Errorf("parse template %q: %w", tmpl, err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute template %q: %w", tmpl, err)
	}
	return buf.String(), nil
}

// ShellQuote wraps s in POSIX single quotes safely.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func formatCommand(bin string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, ShellQuote(bin))
	for _, a := range args {
		parts = append(parts, ShellQuote(a))
	}
	return strings.Join(parts, " ")
}

func canonicalDir(p string) string {
	clean := filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return real
	}
	return clean
}
