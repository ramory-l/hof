package plugin

import (
	"bytes"
	"context"
	"encoding/json"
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

// PluginPrefix is the executable filename prefix for hof runner plugins.
const PluginPrefix = "hof-runner-"

// InstalledPlugin describes one discovered runner plugin executable.
type InstalledPlugin struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Source string `json:"source"` // plugins_dir | path
}

// TargetInfo describes the resolved target directory.
type TargetInfo struct {
	Dir       string `json:"dir"`
	Name      string `json:"name"`
	IsGit     bool   `json:"is_git"`
	GitRoot   string `json:"git_root,omitempty"`
	GitBranch string `json:"git_branch,omitempty"`
}

// SkillsSummary reports configured master skills, default ignores, and active mounts.
type SkillsSummary struct {
	Source        string   `json:"source"`
	Dests         []string `json:"dests"`
	Available     []string `json:"available"`
	DefaultIgnore []string `json:"default_ignore,omitempty"`
	Mounted       []string `json:"mounted,omitempty"`
}

// AgentInfo describes a configured CLI agent.
type AgentInfo struct {
	ID        string `json:"id"`
	Binary    string `json:"binary"`
	Available bool   `json:"available"`
}

// OptionSpec describes a runner-specific option returned by a plugin's `status`.
type OptionSpec struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Default     string   `json:"default,omitempty"`
	Choices     []string `json:"choices,omitempty"`
}

// StatusRequest is sent as JSON on stdin to `<plugin> status`.
type StatusRequest struct {
	Dir       string `json:"dir"`
	IsGit     bool   `json:"is_git"`
	GitRoot   string `json:"git_root,omitempty"`
	GitBranch string `json:"git_branch,omitempty"`
}

// StatusResponse is read as JSON from stdout of `<plugin> status`.
type StatusResponse struct {
	Available      bool           `json:"available"`
	Active         bool           `json:"active,omitempty"`
	SupportsReport bool           `json:"supports_report,omitempty"`
	ParentTarget   map[string]any `json:"parent_target,omitempty"`
	Description    string         `json:"description,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	NeedsAgent     bool           `json:"needs_agent,omitempty"`
	Options        []OptionSpec   `json:"options,omitempty"`
	Meta           map[string]any `json:"meta,omitempty"`
}

// PrepareRequest is sent as JSON on stdin to `<plugin> prepare`.
type PrepareRequest struct {
	Dir     string            `json:"dir"`
	IsGit   bool              `json:"is_git"`
	GitRoot string            `json:"git_root,omitempty"`
	Title   string            `json:"title,omitempty"`
	Options map[string]string `json:"options,omitempty"`
	DryRun  bool              `json:"dry_run,omitempty"`
}

// PrepareResponse is read as JSON from stdout of `<plugin> prepare`.
type PrepareResponse struct {
	WorkDir       string         `json:"work_dir,omitempty"`
	EnvironmentID string         `json:"environment_id,omitempty"`
	Command       string         `json:"command,omitempty"`
	State         map[string]any `json:"state,omitempty"`
}

// LaunchInput is sent as JSON on stdin to `<plugin> launch`.
type LaunchInput struct {
	HandoffID  string            `json:"handoff_id,omitempty"`
	Dir        string            `json:"dir"`
	WorkDir    string            `json:"work_dir"`
	File       string            `json:"file"`
	Title      string            `json:"title"`
	Prompt     string            `json:"prompt"`
	Body       string            `json:"body,omitempty"`
	SourceDir  string            `json:"source_dir,omitempty"`
	Parent     *store.ParentRef  `json:"parent,omitempty"`
	ReportMode string            `json:"report_mode,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Agent      string            `json:"agent,omitempty"`
	AgentCmd   []string          `json:"agent_cmd,omitempty"`
	Options    map[string]string `json:"options,omitempty"`
	State      map[string]any    `json:"state,omitempty"`
	DryRun     bool              `json:"dry_run,omitempty"`
}

// LaunchOutput is read as JSON from stdout of `<plugin> launch`.
type LaunchOutput struct {
	Ref      string         `json:"ref,omitempty"`
	ThreadID string         `json:"thread_id,omitempty"`
	Session  string         `json:"session,omitempty"`
	Command  string         `json:"command,omitempty"`
	Output   string         `json:"output,omitempty"`
	Meta     map[string]any `json:"meta,omitempty"`
}

// RunnerInfo summarizes one runner in `hof discover` / `hof runner list`.
type RunnerInfo struct {
	ID             string         `json:"id"`
	Kind           string         `json:"kind"` // plugin | builtin
	Path           string         `json:"path,omitempty"`
	Source         string         `json:"source,omitempty"`
	Available      bool           `json:"available"`
	Active         bool           `json:"active,omitempty"`
	SupportsReport bool           `json:"supports_report,omitempty"`
	ParentTarget   map[string]any `json:"parent_target,omitempty"`
	IsDefault      bool           `json:"is_default,omitempty"`
	Description    string         `json:"description,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	NeedsAgent     bool           `json:"needs_agent,omitempty"`
	Options        []OptionSpec   `json:"options,omitempty"`
	Meta           map[string]any `json:"meta,omitempty"`
}

// DiscoverResult is returned by `hof discover`.
type DiscoverResult struct {
	Target         TargetInfo       `json:"target"`
	CurrentDir     string           `json:"current_dir"`
	DefaultRunner  string           `json:"default_runner"`
	ResolvedRunner string           `json:"resolved_runner"`
	ActiveParent   *store.ParentRef `json:"active_parent,omitempty"`
	Skills         *SkillsSummary   `json:"skills,omitempty"`
	Agents         []AgentInfo      `json:"agents"`
	Runners        []RunnerInfo     `json:"runners"`
}

// LaunchRequest configures `hof launch`.
type LaunchRequest struct {
	Runner       string
	Doc          store.Document
	TargetDir    string
	Title        string
	Agent        string
	ReportMode   string
	Options      map[string]string
	IgnoreSkills []string
	OnlySkills   []string
	NoSkills     bool
	DryRun       bool
}

// LaunchResult is returned by `hof launch`.
type LaunchResult struct {
	HandoffID     string              `json:"handoff_id,omitempty"`
	Runner        string              `json:"runner"`
	TargetDir     string              `json:"target_dir"`
	WorkDir       string              `json:"work_dir"`
	EnvironmentID string              `json:"environment_id,omitempty"`
	File          string              `json:"file"`
	Title         string              `json:"title,omitempty"`
	Parent        *store.ParentRef    `json:"parent,omitempty"`
	ReportMode    string              `json:"report_mode,omitempty"`
	DryRun        bool                `json:"dry_run,omitempty"`
	Ref           string              `json:"ref,omitempty"`
	ThreadID      string              `json:"thread_id,omitempty"`
	Agent         string              `json:"agent,omitempty"`
	Session       string              `json:"session,omitempty"`
	Command       string              `json:"command,omitempty"`
	Commands      map[string]string   `json:"commands,omitempty"`
	MountedSkills *skills.MountReport `json:"mounted_skills,omitempty"`
	UnmountCmd    string              `json:"unmount_cmd,omitempty"`
	Output        string              `json:"output,omitempty"`
	Meta          map[string]any      `json:"meta,omitempty"`
}

// FindInstalled discovers `hof-runner-<name>` executables in pluginsDir and $PATH.
// Entries in pluginsDir take precedence over $PATH on name collisions.
func FindInstalled(pluginsDir, pathEnv string) []InstalledPlugin {
	seen := make(map[string]InstalledPlugin)

	scan := func(dir, source string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			fname := entry.Name()
			if !strings.HasPrefix(fname, PluginPrefix) {
				continue
			}
			name := strings.TrimPrefix(fname, PluginPrefix)
			if name == "" || name == "manual" || name == config.DefaultRunnerAuto {
				continue
			}
			if _, exists := seen[name]; exists {
				continue
			}
			full := filepath.Join(dir, fname)
			st, err := os.Stat(full)
			if err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
				continue
			}
			seen[name] = InstalledPlugin{
				Name:   name,
				Path:   full,
				Source: source,
			}
		}
	}

	scan(pluginsDir, "plugins_dir")
	for _, dir := range filepath.SplitList(pathEnv) {
		scan(dir, "path")
	}

	out := make([]InstalledPlugin, 0, len(seen))
	for _, p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ResolveTarget resolves dir (defaulting to cwd) and probes git metadata.
func ResolveTarget(ctx context.Context, dir string) (TargetInfo, error) {
	if strings.TrimSpace(dir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return TargetInfo{}, fmt.Errorf("get working directory: %w", err)
		}
		dir = wd
	}
	home, _ := os.UserHomeDir()
	dir = config.ExpandPath(dir, home, os.Getenv)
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
	if out, err := exec.CommandContext(ctx, "git", "-C", abs, "rev-parse", "--show-toplevel").Output(); err == nil {
		if root := strings.TrimSpace(string(out)); root != "" {
			info.IsGit = true
			info.GitRoot = root
		}
	}
	if info.IsGit {
		if out, err := exec.CommandContext(ctx, "git", "-C", abs, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
			info.GitBranch = strings.TrimSpace(string(out))
		}
	}
	return info, nil
}

// Discover probes target metadata, skills, configured agents, and installed runner plugins.
func Discover(ctx context.Context, cfg config.Resolved, targetDir string) (DiscoverResult, error) {
	target, err := ResolveTarget(ctx, targetDir)
	if err != nil {
		return DiscoverResult{}, err
	}
	wd, _ := os.Getwd()

	var skillSummary *SkillsSummary
	if cfg.Skills.Enabled() {
		if avail, err := skills.DiscoverSourceSkills(cfg.Skills.Source); err == nil {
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

	agents := discoverAgents(cfg.Agents)
	installed := FindInstalled(cfg.PluginsDir, os.Getenv("PATH"))

	statusReq := StatusRequest{
		Dir:       target.Dir,
		IsGit:     target.IsGit,
		GitRoot:   target.GitRoot,
		GitBranch: target.GitBranch,
	}

	runners := make([]RunnerInfo, 0, len(installed)+1)
	for _, p := range installed {
		ri := RunnerInfo{
			ID:        p.Name,
			Kind:      "plugin",
			Path:      p.Path,
			Source:    p.Source,
			IsDefault: cfg.DefaultRunner == p.Name,
		}
		resp, err := callStatus(ctx, p.Path, statusReq)
		if err != nil {
			ri.Available = false
			ri.Reason = err.Error()
		} else {
			ri.Available = resp.Available
			ri.Active = resp.Active
			ri.SupportsReport = resp.SupportsReport
			ri.ParentTarget = resp.ParentTarget
			ri.Description = resp.Description
			ri.Reason = resp.Reason
			ri.NeedsAgent = resp.NeedsAgent
			ri.Options = resp.Options
			ri.Meta = resp.Meta
		}
		runners = append(runners, ri)
	}

	runners = append(runners, RunnerInfo{
		ID:          "manual",
		Kind:        "builtin",
		Available:   true,
		IsDefault:   cfg.DefaultRunner == "manual",
		Description: "Mount skills and print copy-pasteable launch commands",
	})

	resolved := ResolveDefaultRunner(cfg.DefaultRunner, runners)
	var activeParent *store.ParentRef
	for _, r := range runners {
		if r.Kind == "plugin" && r.Active {
			activeParent = &store.ParentRef{
				Runner: r.ID,
				Target: r.ParentTarget,
			}
			break
		}
	}

	return DiscoverResult{
		Target:         target,
		CurrentDir:     wd,
		DefaultRunner:  cfg.DefaultRunner,
		ResolvedRunner: resolved,
		ActiveParent:   activeParent,
		Skills:         skillSummary,
		Agents:         agents,
		Runners:        runners,
	}, nil
}

// ResolveDefaultRunner applies the runner selection priority:
//  1. Explicit defaultRunner (when not "" and not "auto") -> always wins.
//  2. "auto" -> active & available plugin, else sole available plugin, else "manual".
func ResolveDefaultRunner(defaultRunner string, runners []RunnerInfo) string {
	dr := strings.TrimSpace(defaultRunner)
	if dr != "" && dr != config.DefaultRunnerAuto {
		return dr
	}
	var availPlugins []string
	for _, r := range runners {
		if r.Kind != "plugin" || !r.Available {
			continue
		}
		if r.Active {
			return r.ID
		}
		availPlugins = append(availPlugins, r.ID)
	}
	if len(availPlugins) == 1 {
		return availPlugins[0]
	}
	return "manual"
}

// Launch executes prepare -> mount skills -> launch using the selected runner plugin (or manual).
func Launch(ctx context.Context, cfg config.Resolved, req LaunchRequest) (LaunchResult, error) {
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = strings.TrimSpace(req.Doc.TargetDir)
	}
	target, err := ResolveTarget(ctx, targetDir)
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

	reportMode, err := resolveEffectiveReportMode(req.ReportMode, req.Doc.ReportMode)
	if err != nil {
		return LaunchResult{}, err
	}
	req.ReportMode = reportMode

	parent := req.Doc.Parent
	var disc *DiscoverResult
	runnerID := strings.TrimSpace(req.Runner)
	if runnerID == "" || runnerID == config.DefaultRunnerAuto {
		d, err := Discover(ctx, cfg, target.Dir)
		if err != nil {
			return LaunchResult{}, err
		}
		disc = &d
		runnerID = d.ResolvedRunner
	}
	if !parent.Valid() {
		if disc != nil && disc.ActiveParent.Valid() {
			parent = disc.ActiveParent
		} else {
			parent = DetectParent(ctx, cfg, target)
		}
	}

	if runnerID == "manual" {
		return launchManual(cfg, target, req, parent)
	}

	installed := FindInstalled(cfg.PluginsDir, os.Getenv("PATH"))
	var chosen *InstalledPlugin
	for i := range installed {
		if installed[i].Name == runnerID {
			chosen = &installed[i]
			break
		}
	}
	if chosen == nil {
		return LaunchResult{}, fmt.Errorf("runner plugin %q is not installed (install with `hof install runner %s` or run `hof runner list`)", runnerID, runnerID)
	}

	// Probe status to know whether the plugin expects an agent command.
	statusResp, _ := callStatus(ctx, chosen.Path, StatusRequest{
		Dir:       target.Dir,
		IsGit:     target.IsGit,
		GitRoot:   target.GitRoot,
		GitBranch: target.GitBranch,
	})

	var agentID string
	var agentCmd []string
	if statusResp.NeedsAgent || strings.TrimSpace(req.Agent) != "" {
		id, bin, args, err := resolveAgentCommand(cfg.Agents, req.Agent, target, req)
		if err != nil {
			return LaunchResult{}, err
		}
		agentID = id
		agentCmd = append([]string{bin}, args...)
	}

	// Validate skill filter flags before calling `prepare` (prevents orphaned worktrees on bad --only).
	wantMount := cfg.Skills.Enabled() && !req.NoSkills
	if wantMount {
		if _, err := skills.Mount(cfg.Skills, target.Dir, skills.MountOptions{
			Ignore: req.IgnoreSkills,
			Only:   req.OnlySkills,
			DryRun: true,
		}); err != nil {
			return LaunchResult{}, err
		}
	}

	// Stage 1: Optional `prepare` step (e.g. creating a fresh git worktree).
	prepResp, err := callPrepare(ctx, chosen.Path, PrepareRequest{
		Dir:     target.Dir,
		IsGit:   target.IsGit,
		GitRoot: target.GitRoot,
		Title:   req.Title,
		Options: req.Options,
		DryRun:  req.DryRun,
	})
	if err != nil {
		return LaunchResult{}, fmt.Errorf("runner %q prepare failed: %w", runnerID, err)
	}

	workDir := target.Dir
	if strings.TrimSpace(prepResp.WorkDir) != "" {
		workDir = strings.TrimSpace(prepResp.WorkDir)
	}

	// Stage 2: Mount filtered skills into workDir (or preview on dry-run).
	var mountRep *skills.MountReport
	if wantMount {
		mountTarget := workDir
		if req.DryRun {
			mountTarget = target.Dir
		}
		rep, err := skills.Mount(cfg.Skills, mountTarget, skills.MountOptions{
			Ignore:   req.IgnoreSkills,
			Only:     req.OnlySkills,
			StateDir: cfg.StoreDir,
			DryRun:   req.DryRun,
		})
		if err != nil {
			return LaunchResult{}, fmt.Errorf("mount skills into %s: %w", mountTarget, err)
		}
		mountRep = &rep
	}

	// Stage 3: Call plugin `launch`.
	sourceDir := strings.TrimSpace(req.Doc.SourceDir)
	if sourceDir == "" {
		sourceDir, _ = os.Getwd()
	}

	var childEnv map[string]string
	if strings.TrimSpace(req.Doc.ID) != "" {
		childEnv = map[string]string{
			"HOF_HANDOFF_ID": strings.TrimSpace(req.Doc.ID),
		}
	}

	launchIn := LaunchInput{
		HandoffID:  strings.TrimSpace(req.Doc.ID),
		Dir:        target.Dir,
		WorkDir:    workDir,
		File:       req.Doc.File,
		Title:      req.Title,
		Prompt:     buildLaunchPrompt(req.Doc.File, req.Doc.ID, req.ReportMode),
		Body:       req.Doc.Body,
		SourceDir:  sourceDir,
		Parent:     parent,
		ReportMode: req.ReportMode,
		Env:        childEnv,
		Agent:      agentID,
		AgentCmd:   agentCmd,
		Options:    req.Options,
		State:      prepResp.State,
		DryRun:     req.DryRun,
	}

	launchOut, err := callLaunch(ctx, chosen.Path, launchIn)
	if err != nil {
		if mountRep != nil && !req.DryRun {
			_, _ = skills.Unmount(cfg.Skills, workDir, skills.UnmountOptions{StateDir: cfg.StoreDir})
		}
		return LaunchResult{}, fmt.Errorf("runner %q launch failed: %w", runnerID, err)
	}

	fullCmd := launchOut.Command
	if prepResp.Command != "" && fullCmd != "" {
		fullCmd = prepResp.Command + " && " + fullCmd
	} else if fullCmd == "" {
		fullCmd = prepResp.Command
	}

	ephemeralWorktree := strings.TrimSpace(prepResp.EnvironmentID) != "" ||
		(strings.TrimSpace(prepResp.WorkDir) != "" && canonicalPath(workDir) != canonicalPath(target.Dir))

	mountedSkillsDir := ""
	if mountRep != nil && len(mountRep.Mounted) > 0 && !ephemeralWorktree {
		mountedSkillsDir = workDir
	}

	if !req.DryRun && strings.TrimSpace(req.Doc.ID) != "" && strings.TrimSpace(cfg.StoreDir) != "" {
		_ = store.SaveLaunch(cfg.StoreDir, store.LaunchRecord{
			HandoffID:         strings.TrimSpace(req.Doc.ID),
			HandoffFile:       req.Doc.File,
			Title:             req.Title,
			Runner:            runnerID,
			TargetDir:         target.Dir,
			WorkDir:           workDir,
			EphemeralWorktree: ephemeralWorktree,
			MountedSkillsDir:  mountedSkillsDir,
			Parent:            parent,
			ReportMode:        req.ReportMode,
			Ref:               launchOut.Ref,
			Session:           launchOut.Session,
			ThreadID:          launchOut.ThreadID,
		})
	}

	unmountCmd := ""
	if mountRep != nil && len(mountRep.Mounted) > 0 {
		unmountCmd = "hof unmount --dir " + ShellQuote(workDir)
	}

	return LaunchResult{
		HandoffID:     strings.TrimSpace(req.Doc.ID),
		Runner:        runnerID,
		TargetDir:     target.Dir,
		WorkDir:       workDir,
		EnvironmentID: prepResp.EnvironmentID,
		File:          req.Doc.File,
		Title:         req.Title,
		Parent:        parent,
		ReportMode:    req.ReportMode,
		DryRun:        req.DryRun,
		Ref:           launchOut.Ref,
		ThreadID:      launchOut.ThreadID,
		Agent:         agentID,
		Session:       launchOut.Session,
		Command:       fullCmd,
		MountedSkills: mountRep,
		UnmountCmd:    unmountCmd,
		Output:        launchOut.Output,
		Meta:          launchOut.Meta,
	}, nil
}

func launchManual(cfg config.Resolved, target TargetInfo, req LaunchRequest, parent *store.ParentRef) (LaunchResult, error) {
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

	cmds := make(map[string]string)
	for _, ag := range discoverAgents(cfg.Agents) {
		if !ag.Available {
			continue
		}
		_, bin, args, err := resolveAgentCommand(cfg.Agents, ag.ID, target, LaunchRequest{
			Doc:        req.Doc,
			Title:      req.Title,
			ReportMode: req.ReportMode,
			DryRun:     true,
		})
		if err != nil {
			continue
		}
		envPrefix := ""
		if id := strings.TrimSpace(req.Doc.ID); id != "" {
			envPrefix = "HOF_HANDOFF_ID=" + ShellQuote(id) + " "
		}
		cmds[ag.ID] = fmt.Sprintf("cd %s && %s%s", ShellQuote(target.Dir), envPrefix, FormatCommand(bin, args))
	}

	mountedSkillsDir := ""
	if mountRep != nil && len(mountRep.Mounted) > 0 {
		mountedSkillsDir = target.Dir
	}

	if !req.DryRun && strings.TrimSpace(req.Doc.ID) != "" && strings.TrimSpace(cfg.StoreDir) != "" {
		_ = store.SaveLaunch(cfg.StoreDir, store.LaunchRecord{
			HandoffID:        strings.TrimSpace(req.Doc.ID),
			HandoffFile:      req.Doc.File,
			Title:            req.Title,
			Runner:           "manual",
			TargetDir:        target.Dir,
			WorkDir:          target.Dir,
			MountedSkillsDir: mountedSkillsDir,
			Parent:           parent,
			ReportMode:       req.ReportMode,
		})
	}

	unmountCmd := ""
	if mountRep != nil && len(mountRep.Mounted) > 0 {
		unmountCmd = "hof unmount --dir " + ShellQuote(target.Dir)
	}

	return LaunchResult{
		HandoffID:     strings.TrimSpace(req.Doc.ID),
		Runner:        "manual",
		TargetDir:     target.Dir,
		WorkDir:       target.Dir,
		File:          req.Doc.File,
		Title:         req.Title,
		Parent:        parent,
		ReportMode:    req.ReportMode,
		DryRun:        req.DryRun,
		Commands:      cmds,
		MountedSkills: mountRep,
		UnmountCmd:    unmountCmd,
	}, nil
}

func callStatus(ctx context.Context, pluginPath string, req StatusRequest) (StatusResponse, error) {
	var resp StatusResponse
	rawOut, err := execPluginJSON(ctx, pluginPath, "status", req)
	if err != nil {
		return resp, err
	}
	if len(bytes.TrimSpace(rawOut)) == 0 {
		return resp, errors.New("empty status output")
	}
	if err := json.Unmarshal(rawOut, &resp); err != nil {
		return resp, fmt.Errorf("invalid status JSON: %w", err)
	}
	return resp, nil
}

func callPrepare(ctx context.Context, pluginPath string, req PrepareRequest) (PrepareResponse, error) {
	var resp PrepareResponse
	rawOut, err := execPluginJSON(ctx, pluginPath, "prepare", req)
	if err != nil {
		return resp, err
	}
	if len(bytes.TrimSpace(rawOut)) == 0 {
		return resp, nil
	}
	if err := json.Unmarshal(rawOut, &resp); err != nil {
		return resp, fmt.Errorf("invalid prepare JSON: %w", err)
	}
	return resp, nil
}

func callLaunch(ctx context.Context, pluginPath string, req LaunchInput) (LaunchOutput, error) {
	var resp LaunchOutput
	rawOut, err := execPluginJSON(ctx, pluginPath, "launch", req)
	if err != nil {
		return resp, err
	}
	trimmed := bytes.TrimSpace(rawOut)
	if len(trimmed) == 0 {
		return resp, nil
	}
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		resp.Output = string(trimmed)
	}
	return resp, nil
}

func execPluginJSON(ctx context.Context, pluginPath, subcmd string, payload any) ([]byte, error) {
	inBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, pluginPath, subcmd)
	cmd.Stdin = bytes.NewReader(inBytes)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(errBuf.String())
		if detail == "" {
			detail = strings.TrimSpace(outBuf.String())
		}
		if detail != "" {
			return nil, fmt.Errorf("%s", detail)
		}
		return nil, err
	}
	return outBuf.Bytes(), nil
}

func discoverAgents(agents map[string]config.AgentSpec) []AgentInfo {
	names := make([]string, 0, len(agents))
	for k := range agents {
		names = append(names, k)
	}
	sort.Strings(names)

	res := make([]AgentInfo, 0, len(names))
	for _, n := range names {
		spec := agents[n]
		bin := strings.TrimSpace(spec.Binary)
		if bin == "" {
			bin = n
		}
		_, err := exec.LookPath(bin)
		res = append(res, AgentInfo{
			ID:        n,
			Binary:    bin,
			Available: err == nil,
		})
	}
	return res
}

type agentTemplateData struct {
	Dir       string
	File      string
	Title     string
	HandoffID string
	Prompt    string
}

func resolveAgentCommand(agents map[string]config.AgentSpec, agentName string, target TargetInfo, req LaunchRequest) (id, bin string, args []string, err error) {
	if len(agents) == 0 {
		return "", "", nil, errors.New("no CLI agents configured in ~/.config/hof/config.yaml under `agents:`")
	}

	name := strings.TrimSpace(agentName)
	if name == "" {
		for _, a := range discoverAgents(agents) {
			if a.Available {
				name = a.ID
				break
			}
		}
	}
	if name == "" {
		return "", "", nil, errors.New("no configured CLI agent found on PATH (pass --agent or update `agents:` in config.yaml)")
	}
	spec, ok := agents[name]
	if !ok {
		return "", "", nil, fmt.Errorf("unknown agent %q (configure it under `agents:` in config.yaml)", name)
	}
	bin = strings.TrimSpace(spec.Binary)
	if bin == "" {
		bin = name
	}
	if _, err := exec.LookPath(bin); err != nil && !req.DryRun {
		return "", "", nil, fmt.Errorf("agent %q binary %q not found on PATH", name, bin)
	}

	data := agentTemplateData{
		Dir:       target.Dir,
		File:      req.Doc.File,
		Title:     req.Title,
		HandoffID: strings.TrimSpace(req.Doc.ID),
		Prompt:    buildLaunchPrompt(req.Doc.File, req.Doc.ID, req.ReportMode),
	}

	args = make([]string, 0, len(spec.Args))
	for _, rawArg := range spec.Args {
		rendered, err := renderAgentArg(rawArg, data)
		if err != nil {
			return "", "", nil, err
		}
		args = append(args, rendered)
	}
	return name, bin, args, nil
}

func renderAgentArg(tmpl string, data agentTemplateData) (string, error) {
	t, err := template.New("agent").Funcs(template.FuncMap{
		"shellquote": ShellQuote,
	}).Parse(tmpl)
	if err != nil {
		return "", fmt.Errorf("parse agent arg template %q: %w", tmpl, err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute agent arg template %q: %w", tmpl, err)
	}
	return buf.String(), nil
}

func buildLaunchPrompt(filePath, handoffID, reportMode string) string {
	base := fmt.Sprintf("Read the handoff document at %s and continue the work described there. Verify the current workspace state before acting.", filePath)
	id := strings.TrimSpace(handoffID)
	mode := strings.ToLower(strings.TrimSpace(reportMode))
	if id == "" || mode == store.ReportModeNone {
		return base
	}
	quotedID := id
	if strings.ContainsAny(id, " \t\n'\"\\$`|&;<>()") {
		quotedID = ShellQuote(id)
	}
	switch mode {
	case store.ReportModeDetailed:
		return fmt.Sprintf("%s When finished or blocked, report back by running: hof report --id %s --status done|blocked --summary \"<one-line summary>\" --from-file - <<'EOF' (include changes, files, tests, decisions, follow-ups, or blockers).", base, quotedID)
	default:
		return fmt.Sprintf("%s When finished or blocked, report back by running: hof report --id %s --status done|blocked --summary \"<concise summary of changes, tests, or blockers>\".", base, quotedID)
	}
}

func resolveEffectiveReportMode(override, docMode string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return store.ValidateReportMode(override)
	}
	if strings.TrimSpace(docMode) != "" {
		return store.ValidateReportMode(docMode)
	}
	return store.ReportModeBrief, nil
}

func canonicalPath(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(real)
	}
	return clean
}

// ShellQuote wraps s in POSIX single quotes safely.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// FormatCommand renders an argv slice as a single shell-safe string.
func FormatCommand(bin string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, ShellQuote(bin))
	for _, a := range args {
		parts = append(parts, ShellQuote(a))
	}
	return strings.Join(parts, " ")
}
