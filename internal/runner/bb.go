package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ramory-l/hof/internal/config"
	"github.com/ramory-l/hof/internal/skills"
)

type bbProject struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Sources []struct {
		Path string `json:"path"`
	} `json:"sources"`
}

type bbProvider struct {
	ID        string `json:"id"`
	Available bool   `json:"available"`
}

type bbEnvironment struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

func discoverBB(ctx context.Context, ex Exec, target TargetInfo) RunnerInfo {
	info := RunnerInfo{
		ID:          "bb",
		Kind:        "builtin",
		Description: "Spawn a new BB thread in the target project",
	}

	if _, err := ex.LookPath("bb"); err != nil {
		info.Reason = "bb binary not found on PATH"
		return info
	}
	if _, stderr, err := ex.Run(ctx, "", "bb", "status", "--json"); err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = err.Error()
		}
		info.Reason = "bb daemon unavailable: " + msg
		return info
	}

	info.Available = true
	if strings.TrimSpace(ex.Getenv("BB_THREAD_ID")) != "" {
		info.Modes = []string{"root", "child"}
	} else {
		info.Modes = []string{"root"}
	}
	info.Envs = []string{"worktree", "checkout"}

	if proj, ok := matchBBProject(ctx, ex, target.Dir); ok {
		info.ProjectID = proj.ID
		info.ProjectName = proj.Name
	}

	if out, _, err := ex.Run(ctx, "", "bb", "provider", "list", "--json"); err == nil {
		var providers []bbProvider
		if json.Unmarshal(out, &providers) == nil {
			for _, p := range providers {
				if p.Available && p.ID != "" {
					info.Providers = append(info.Providers, p.ID)
				}
			}
		}
	}

	return info
}

func matchBBProject(ctx context.Context, ex Exec, targetDir string) (bbProject, bool) {
	out, _, err := ex.Run(ctx, "", "bb", "project", "list", "--json")
	if err != nil {
		return bbProject{}, false
	}
	var projects []bbProject
	if err := json.Unmarshal(out, &projects); err != nil {
		return bbProject{}, false
	}

	want := canonicalDir(targetDir)
	for _, p := range projects {
		for _, src := range p.Sources {
			if src.Path == "" {
				continue
			}
			if canonicalDir(src.Path) == want {
				return p, true
			}
		}
	}
	var best bbProject
	bestLen := -1
	for _, p := range projects {
		for _, src := range p.Sources {
			if src.Path == "" {
				continue
			}
			srcCanon := canonicalDir(src.Path)
			rel, err := filepath.Rel(srcCanon, want)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if len(srcCanon) > bestLen {
					best = p
					bestLen = len(srcCanon)
				}
			}
		}
	}
	if bestLen >= 0 {
		return best, true
	}
	return bbProject{}, false
}

func launchBB(ctx context.Context, ex Exec, cfg config.Resolved, target TargetInfo, req LaunchRequest) (LaunchResult, error) {
	if _, err := ex.LookPath("bb"); err != nil {
		return LaunchResult{}, errors.New("bb binary not found on PATH")
	}

	projectID := strings.TrimSpace(req.ProjectID)
	if projectID == "" {
		if proj, ok := matchBBProject(ctx, ex, target.Dir); ok {
			projectID = proj.ID
		}
	}
	if projectID == "" {
		return LaunchResult{}, fmt.Errorf("no BB project matches %s: register it with `bb project create --name %q --root %q` or pass --project <id>", target.Dir, target.Name, target.Dir)
	}

	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "root"
	}
	if mode != "root" && mode != "child" {
		return LaunchResult{}, fmt.Errorf("invalid --mode %q (expected root or child)", mode)
	}
	if mode == "child" && strings.TrimSpace(ex.Getenv("BB_THREAD_ID")) == "" {
		return LaunchResult{}, errors.New("--mode child requires running inside an active BB thread (BB_THREAD_ID is unset)")
	}

	envMode := strings.TrimSpace(req.Env)
	if envMode == "" {
		if target.IsGit {
			envMode = "worktree"
		} else {
			envMode = "checkout"
		}
	}
	if envMode != "worktree" && envMode != "checkout" {
		return LaunchResult{}, fmt.Errorf("invalid --env %q (expected worktree or checkout)", envMode)
	}

	wantMount := cfg.Skills.Enabled() && !req.NoSkills
	mountOpts := skills.MountOptions{
		Ignore:   req.IgnoreSkills,
		Only:     req.OnlySkills,
		StateDir: cfg.StoreDir,
		DryRun:   req.DryRun,
	}

	workDir := target.Dir
	envID := ""
	var envCreateCmd string
	var mountRep *skills.MountReport

	// When mounting skills into a fresh BB worktree, pre-create the worktree
	// environment so hof can mount the filtered skills directly into its path
	// before the thread starts.
	if envMode == "worktree" && wantMount {
		inputsJSON, err := buildBBWorktreeInputs(req.BaseBranch)
		if err != nil {
			return LaunchResult{}, err
		}
		createArgs := []string{
			"environment", "create",
			"--json",
			"--project", projectID,
			"--provider", "git-worktree",
			"--inputs", inputsJSON,
		}
		if req.Title != "" {
			createArgs = append(createArgs, "--name", req.Title)
		}
		envCreateCmd = formatCommand("bb", createArgs)

		if req.DryRun {
			rep, err := skills.Mount(cfg.Skills, target.Dir, mountOpts)
			if err != nil {
				return LaunchResult{}, err
			}
			mountRep = &rep
		} else {
			// Validate skill filters before creating a real worktree.
			if _, err := skills.Mount(cfg.Skills, target.Dir, skills.MountOptions{
				Ignore: req.IgnoreSkills,
				Only:   req.OnlySkills,
				DryRun: true,
			}); err != nil {
				return LaunchResult{}, err
			}

			stdout, stderr, err := ex.Run(ctx, "", "bb", createArgs...)
			if err != nil {
				detail := strings.TrimSpace(string(stderr))
				if detail == "" {
					detail = strings.TrimSpace(string(stdout))
				}
				return LaunchResult{}, fmt.Errorf("bb environment create failed: %w: %s", err, detail)
			}
			envObj, err := parseBBEnvironment(stdout)
			if err != nil {
				return LaunchResult{}, err
			}
			envID = envObj.ID
			workDir = envObj.Path

			rep, err := skills.Mount(cfg.Skills, workDir, mountOpts)
			if err != nil {
				return LaunchResult{}, fmt.Errorf("mount skills in worktree %s (%s): %w", envID, workDir, err)
			}
			mountRep = &rep
		}
	} else if envMode == "checkout" && wantMount {
		rep, err := skills.Mount(cfg.Skills, target.Dir, mountOpts)
		if err != nil {
			return LaunchResult{}, err
		}
		mountRep = &rep
	}

	sourceThread := strings.TrimSpace(req.Doc.SourceThread)
	if sourceThread == "" {
		sourceThread = strings.TrimSpace(ex.Getenv("BB_THREAD_ID"))
	}

	promptFile := req.Doc.File
	var cleanupPrompt func()
	if !req.DryRun && sourceThread != "" && !strings.Contains(req.Doc.Body, "@thread:"+sourceThread) {
		tmpFile, err := os.CreateTemp("", "hof-bb-prompt-*.md")
		if err != nil {
			rollbackMount(cfg, workDir, mountRep, req.DryRun)
			return LaunchResult{}, fmt.Errorf("create temp prompt file: %w", err)
		}
		tmpPath := tmpFile.Name()
		cleanupPrompt = func() { _ = os.Remove(tmpPath) }
		content := fmt.Sprintf("Continue from @thread:%s\n\n%s", sourceThread, strings.TrimLeft(req.Doc.Body, "\r\n"))
		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		if _, err := tmpFile.WriteString(content); err != nil {
			_ = tmpFile.Close()
			cleanupPrompt()
			rollbackMount(cfg, workDir, mountRep, req.DryRun)
			return LaunchResult{}, fmt.Errorf("write temp prompt file: %w", err)
		}
		_ = tmpFile.Close()
		promptFile = tmpPath
	}
	if cleanupPrompt != nil {
		defer cleanupPrompt()
	}

	args := []string{
		"thread", "spawn",
		"--json",
		"--project", projectID,
		"--prompt-file", promptFile,
	}
	if req.Title != "" {
		args = append(args, "--title", req.Title)
	}
	if mode == "child" {
		args = append(args, "--parent-self")
	}
	switch {
	case envID != "":
		args = append(args, "--environment", envID)
	case envMode == "worktree" && wantMount && req.DryRun:
		args = append(args, "--environment", "<created-worktree-env-id>")
	case envMode == "worktree":
		args = append(args, "--new-environment", "worktree")
		if strings.TrimSpace(req.BaseBranch) != "" {
			args = append(args, "--base-branch", strings.TrimSpace(req.BaseBranch))
		}
	default:
		args = append(args, "--environment", target.Dir)
	}
	if strings.TrimSpace(req.Provider) != "" {
		args = append(args, "--provider", strings.TrimSpace(req.Provider))
	}
	if strings.TrimSpace(req.Model) != "" {
		args = append(args, "--model", strings.TrimSpace(req.Model))
	}
	if strings.TrimSpace(req.ReasoningLevel) != "" {
		args = append(args, "--reasoning-level", strings.TrimSpace(req.ReasoningLevel))
	}
	if strings.TrimSpace(req.PermissionMode) != "" {
		args = append(args, "--permission-mode", strings.TrimSpace(req.PermissionMode))
	}

	cmdStr := formatCommand("bb", args)
	if envCreateCmd != "" {
		cmdStr = envCreateCmd + " && " + cmdStr
	}

	unmountCmd := ""
	if mountRep != nil && len(mountRep.Mounted) > 0 {
		unmountCmd = "hof unmount --dir " + ShellQuote(workDir)
	}

	if req.DryRun {
		return LaunchResult{
			Runner:        "bb",
			TargetDir:     target.Dir,
			WorkDir:       workDir,
			File:          req.Doc.File,
			Title:         req.Title,
			DryRun:        true,
			Command:       cmdStr,
			MountedSkills: mountRep,
			UnmountCmd:    unmountCmd,
		}, nil
	}

	stdout, stderr, err := ex.Run(ctx, "", "bb", args...)
	if err != nil {
		rollbackMount(cfg, workDir, mountRep, false)
		detail := strings.TrimSpace(string(stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(stdout))
		}
		return LaunchResult{}, fmt.Errorf("bb thread spawn failed: %w: %s", err, detail)
	}

	threadID := extractBBThreadID(stdout)
	ref := ""
	if threadID != "" {
		ref = "@thread:" + threadID
	}

	return LaunchResult{
		Runner:        "bb",
		TargetDir:     target.Dir,
		WorkDir:       workDir,
		EnvironmentID: envID,
		File:          req.Doc.File,
		Title:         req.Title,
		ThreadID:      threadID,
		Ref:           ref,
		Command:       cmdStr,
		MountedSkills: mountRep,
		UnmountCmd:    unmountCmd,
		Output:        strings.TrimSpace(string(stdout)),
	}, nil
}

func rollbackMount(cfg config.Resolved, workDir string, rep *skills.MountReport, dryRun bool) {
	if rep == nil || dryRun {
		return
	}
	_, _ = skills.Unmount(cfg.Skills, workDir, skills.UnmountOptions{StateDir: cfg.StoreDir})
}

func buildBBWorktreeInputs(baseBranch string) (string, error) {
	branch := map[string]string{"kind": "default"}
	if b := strings.TrimSpace(baseBranch); b != "" {
		branch = map[string]string{"kind": "named", "name": b}
	}
	payload := map[string]any{
		"branch":  branch,
		"folders": []string{},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func parseBBEnvironment(raw []byte) (bbEnvironment, error) {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return bbEnvironment{}, fmt.Errorf("parse bb environment create output: %w", err)
	}
	var env bbEnvironment
	if id, ok := top["id"].(string); ok {
		env.ID = id
	}
	if p, ok := top["path"].(string); ok {
		env.Path = p
	}
	if nested, ok := top["environment"].(map[string]any); ok {
		if env.ID == "" {
			if id, ok := nested["id"].(string); ok {
				env.ID = id
			}
		}
		if env.Path == "" {
			if p, ok := nested["path"].(string); ok {
				env.Path = p
			}
		}
	}
	if env.ID == "" || env.Path == "" {
		return bbEnvironment{}, fmt.Errorf("bb environment create response missing id or path: %s", strings.TrimSpace(string(raw)))
	}
	return env, nil
}

func extractBBThreadID(raw []byte) string {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return ""
	}
	if id, ok := top["id"].(string); ok && id != "" {
		return id
	}
	if id, ok := top["threadId"].(string); ok && id != "" {
		return id
	}
	if th, ok := top["thread"].(map[string]any); ok {
		if id, ok := th["id"].(string); ok && id != "" {
			return id
		}
	}
	return ""
}
