package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ramory-l/hof/internal/config"
)

func discoverCustom(ctx context.Context, ex Exec, name string, spec config.RunnerSpec) RunnerInfo {
	info := RunnerInfo{
		ID:          name,
		Kind:        "custom",
		Description: spec.Description,
	}
	detect := strings.TrimSpace(spec.Detect)
	if detect == "" {
		info.Available = strings.TrimSpace(spec.Launch) != ""
		if !info.Available {
			info.Reason = "runner launch command is empty"
		}
		return info
	}
	if _, stderr, err := ex.Run(ctx, "", "sh", "-c", detect); err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = "detect command failed"
		}
		info.Reason = msg
		return info
	}
	info.Available = true
	return info
}

func launchCustom(ctx context.Context, ex Exec, name string, spec config.RunnerSpec, target TargetInfo, req LaunchRequest) (LaunchResult, error) {
	if strings.TrimSpace(spec.Launch) == "" {
		return LaunchResult{}, fmt.Errorf("custom runner %q has empty launch template", name)
	}

	data := templateData{
		Dir:          target.Dir,
		File:         req.Doc.File,
		Title:        req.Title,
		Agent:        req.Agent,
		Prompt:       defaultPromptText(req.Doc.File),
		SourceThread: req.Doc.SourceThread,
		Mode:         req.Mode,
		Env:          req.Env,
		Provider:     req.Provider,
		Model:        req.Model,
	}

	rendered, err := renderTemplate(spec.Launch, data)
	if err != nil {
		return LaunchResult{}, err
	}
	if strings.TrimSpace(rendered) == "" {
		return LaunchResult{}, errors.New("rendered custom runner command is empty")
	}

	if req.DryRun {
		return LaunchResult{
			Runner:    name,
			TargetDir: target.Dir,
			File:      req.Doc.File,
			Title:     req.Title,
			Agent:     req.Agent,
			DryRun:    true,
			Command:   rendered,
		}, nil
	}

	stdout, stderr, err := ex.Run(ctx, target.Dir, "sh", "-c", rendered)
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(stdout))
		}
		return LaunchResult{}, fmt.Errorf("runner %q failed: %w: %s", name, err, detail)
	}

	return LaunchResult{
		Runner:    name,
		TargetDir: target.Dir,
		File:      req.Doc.File,
		Title:     req.Title,
		Agent:     req.Agent,
		Command:   rendered,
		Output:    strings.TrimSpace(string(stdout)),
	}, nil
}
