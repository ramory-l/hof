package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ramory-l/hof/internal/config"
)

func discoverZellij(ctx context.Context, ex Exec) RunnerInfo {
	info := RunnerInfo{
		ID:          "zellij",
		Kind:        "builtin",
		Description: "Open a new Zellij tab in the target directory running a CLI coding agent",
	}
	if _, err := ex.LookPath("zellij"); err != nil {
		info.Reason = "zellij binary not found on PATH"
		return info
	}
	inSession := strings.TrimSpace(ex.Getenv("ZELLIJ")) != ""
	info.InSession = &inSession

	var sessions []string
	if out, _, err := ex.Run(ctx, "", "zellij", "list-sessions", "--short", "--no-formatting"); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			s := strings.TrimSpace(line)
			if s != "" {
				sessions = append(sessions, s)
			}
		}
	}
	info.Sessions = sessions
	info.Available = inSession || len(sessions) > 0
	if !info.Available {
		info.Reason = "zellij is installed, but no active Zellij session was found"
	}
	return info
}

func discoverTmux(ctx context.Context, ex Exec) RunnerInfo {
	info := RunnerInfo{
		ID:          "tmux",
		Kind:        "builtin",
		Description: "Open a new tmux window/session in the target directory running a CLI coding agent",
	}
	if _, err := ex.LookPath("tmux"); err != nil {
		info.Reason = "tmux binary not found on PATH"
		return info
	}
	inSession := strings.TrimSpace(ex.Getenv("TMUX")) != ""
	info.InSession = &inSession
	info.Available = true
	return info
}

func resolveAgentCommand(ex Exec, cfg config.Resolved, agentName string, target TargetInfo, req LaunchRequest) (id, bin string, args []string, err error) {
	all := mergedAgents(cfg.Agents)
	name := strings.TrimSpace(agentName)
	if name == "" {
		for _, a := range discoverAgents(ex, cfg.Agents) {
			if a.Available {
				name = a.ID
				break
			}
		}
	}
	if name == "" {
		return "", "", nil, errors.New("no CLI agent found on PATH (pass --agent or configure agents in config.yaml)")
	}
	spec, ok := all[name]
	if !ok {
		return "", "", nil, fmt.Errorf("unknown agent %q", name)
	}
	bin = strings.TrimSpace(spec.Binary)
	if bin == "" {
		bin = name
	}
	if _, err := ex.LookPath(bin); err != nil && !req.DryRun {
		return "", "", nil, fmt.Errorf("agent %q binary %q not found on PATH", name, bin)
	}

	data := templateData{
		Dir:          target.Dir,
		File:         req.Doc.File,
		Title:        req.Title,
		Agent:        name,
		Prompt:       defaultPromptText(req.Doc.File),
		SourceThread: req.Doc.SourceThread,
	}

	args = make([]string, 0, len(spec.Args))
	for _, rawArg := range spec.Args {
		rendered, err := renderTemplate(rawArg, data)
		if err != nil {
			return "", "", nil, err
		}
		args = append(args, rendered)
	}
	return name, bin, args, nil
}

func launchZellij(ctx context.Context, ex Exec, cfg config.Resolved, target TargetInfo, req LaunchRequest) (LaunchResult, error) {
	if _, err := ex.LookPath("zellij"); err != nil {
		return LaunchResult{}, errors.New("zellij binary not found on PATH")
	}

	agentID, agentBin, agentArgs, err := resolveAgentCommand(ex, cfg, req.Agent, target, req)
	if err != nil {
		return LaunchResult{}, err
	}

	inSession := strings.TrimSpace(ex.Getenv("ZELLIJ")) != ""
	session := strings.TrimSpace(req.Session)

	var zArgs []string
	if !inSession {
		if session == "" {
			zInfo := discoverZellij(ctx, ex)
			if len(zInfo.Sessions) == 1 {
				session = zInfo.Sessions[0]
			} else if len(zInfo.Sessions) > 1 {
				return LaunchResult{}, fmt.Errorf("multiple Zellij sessions active (%s); pass --session <name>", strings.Join(zInfo.Sessions, ", "))
			} else {
				return LaunchResult{}, errors.New("no active Zellij session found; start Zellij first or use --runner manual")
			}
		}
		zArgs = append(zArgs, "--session", session)
	}

	zArgs = append(zArgs, "action", "new-tab", "--cwd", target.Dir, "--name", req.Title, "--", agentBin)
	zArgs = append(zArgs, agentArgs...)
	cmdStr := formatCommand("zellij", zArgs)

	if req.DryRun {
		return LaunchResult{
			Runner:    "zellij",
			TargetDir: target.Dir,
			File:      req.Doc.File,
			Title:     req.Title,
			Agent:     agentID,
			Session:   session,
			DryRun:    true,
			Command:   cmdStr,
		}, nil
	}

	stdout, stderr, err := ex.Run(ctx, target.Dir, "zellij", zArgs...)
	if err != nil {
		return LaunchResult{}, fmt.Errorf("zellij new-tab failed: %w: %s", err, strings.TrimSpace(string(stderr)))
	}

	return LaunchResult{
		Runner:    "zellij",
		TargetDir: target.Dir,
		File:      req.Doc.File,
		Title:     req.Title,
		Agent:     agentID,
		Session:   session,
		Command:   cmdStr,
		Output:    strings.TrimSpace(string(stdout)),
	}, nil
}

func launchTmux(ctx context.Context, ex Exec, cfg config.Resolved, target TargetInfo, req LaunchRequest) (LaunchResult, error) {
	if _, err := ex.LookPath("tmux"); err != nil {
		return LaunchResult{}, errors.New("tmux binary not found on PATH")
	}

	agentID, agentBin, agentArgs, err := resolveAgentCommand(ex, cfg, req.Agent, target, req)
	if err != nil {
		return LaunchResult{}, err
	}

	inSession := strings.TrimSpace(ex.Getenv("TMUX")) != ""
	session := strings.TrimSpace(req.Session)
	var tArgs []string
	if inSession {
		tArgs = []string{"new-window", "-c", target.Dir, "-n", req.Title, "--", agentBin}
		tArgs = append(tArgs, agentArgs...)
	} else {
		if session == "" {
			session = "hof-" + sanitizeSessionName(target.Name)
		}
		tArgs = []string{"new-session", "-d", "-s", session, "-c", target.Dir, "--", agentBin}
		tArgs = append(tArgs, agentArgs...)
	}

	cmdStr := formatCommand("tmux", tArgs)
	if req.DryRun {
		return LaunchResult{
			Runner:    "tmux",
			TargetDir: target.Dir,
			File:      req.Doc.File,
			Title:     req.Title,
			Agent:     agentID,
			Session:   session,
			DryRun:    true,
			Command:   cmdStr,
		}, nil
	}

	stdout, stderr, err := ex.Run(ctx, target.Dir, "tmux", tArgs...)
	if err != nil {
		return LaunchResult{}, fmt.Errorf("tmux launch failed: %w: %s", err, strings.TrimSpace(string(stderr)))
	}

	return LaunchResult{
		Runner:    "tmux",
		TargetDir: target.Dir,
		File:      req.Doc.File,
		Title:     req.Title,
		Agent:     agentID,
		Session:   session,
		Command:   cmdStr,
		Output:    strings.TrimSpace(string(stdout)),
	}, nil
}

func launchManual(ctx context.Context, ex Exec, cfg config.Resolved, target TargetInfo, req LaunchRequest) (LaunchResult, error) {
	cmds := make(map[string]string)
	for _, a := range discoverAgents(ex, cfg.Agents) {
		if !a.Available {
			continue
		}
		_, bin, args, err := resolveAgentCommand(ex, cfg, a.ID, target, LaunchRequest{
			Doc:    req.Doc,
			Title:  req.Title,
			DryRun: true,
		})
		if err != nil {
			continue
		}
		cmds[a.ID] = fmt.Sprintf("cd %s && %s", ShellQuote(target.Dir), formatCommand(bin, args))
	}

	bbInfo := discoverBB(ctx, ex, target)
	if bbInfo.Available && bbInfo.ProjectID != "" {
		cmds["bb"] = formatCommand("bb", []string{
			"thread", "spawn",
			"--project", bbInfo.ProjectID,
			"--title", req.Title,
			"--prompt-file", req.Doc.File,
		})
	}

	return LaunchResult{
		Runner:    "manual",
		TargetDir: target.Dir,
		File:      req.Doc.File,
		Title:     req.Title,
		DryRun:    req.DryRun,
		Commands:  cmds,
	}, nil
}

func sanitizeSessionName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "session"
	}
	return b.String()
}
