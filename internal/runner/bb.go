package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	// Prefer exact match first.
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
	// Fallback: longest matching parent source directory.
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

func launchBB(ctx context.Context, ex Exec, target TargetInfo, req LaunchRequest) (LaunchResult, error) {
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

	sourceThread := strings.TrimSpace(req.Doc.SourceThread)
	if sourceThread == "" {
		sourceThread = strings.TrimSpace(ex.Getenv("BB_THREAD_ID"))
	}

	promptFile := req.Doc.File
	var cleanupPrompt func()
	if sourceThread != "" && !strings.Contains(req.Doc.Body, "@thread:"+sourceThread) {
		tmpFile, err := os.CreateTemp("", "hof-bb-prompt-*.md")
		if err != nil {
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
	if envMode == "worktree" {
		args = append(args, "--new-environment", "worktree")
		if strings.TrimSpace(req.BaseBranch) != "" {
			args = append(args, "--base-branch", strings.TrimSpace(req.BaseBranch))
		}
	} else {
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
	if req.DryRun {
		return LaunchResult{
			Runner:    "bb",
			TargetDir: target.Dir,
			File:      req.Doc.File,
			Title:     req.Title,
			DryRun:    true,
			Command:   cmdStr,
		}, nil
	}

	stdout, stderr, err := ex.Run(ctx, "", "bb", args...)
	if err != nil {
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
		Runner:    "bb",
		TargetDir: target.Dir,
		File:      req.Doc.File,
		Title:     req.Title,
		ThreadID:  threadID,
		Ref:       ref,
		Command:   cmdStr,
		Output:    strings.TrimSpace(string(stdout)),
	}, nil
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
