package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ramory-l/hof/internal/config"
	"github.com/ramory-l/hof/internal/skills"
	"github.com/ramory-l/hof/internal/store"
)

// ReportPluginInput is sent as JSON on stdin to `<parent-runner> report`.
type ReportPluginInput struct {
	HandoffID  string         `json:"handoff_id"`
	Title      string         `json:"title,omitempty"`
	Status     string         `json:"status"`
	Summary    string         `json:"summary,omitempty"`
	ReportFile string         `json:"report_file"`
	WorkDir    string         `json:"work_dir,omitempty"`
	Target     map[string]any `json:"target,omitempty"`
	DryRun     bool           `json:"dry_run,omitempty"`
}

// ReportPluginOutput is read as JSON from stdout of `<parent-runner> report`.
type ReportPluginOutput struct {
	Delivered bool           `json:"delivered"`
	Method    string         `json:"method,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Command   string         `json:"command,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
}

// ReportRequest configures `hof report`.
type ReportRequest struct {
	HandoffID  string
	Status     string
	Summary    string
	Body       string
	WorkDir    string
	KeepSkills bool
	NoDeliver  bool
	DryRun     bool
	Getenv     func(string) string
}

// ReportResult is returned by `hof report`.
type ReportResult struct {
	Report          store.Report          `json:"report"`
	DryRun          bool                  `json:"dry_run,omitempty"`
	DeliveryCommand string                `json:"delivery_command,omitempty"`
	DeliveryMeta    map[string]any        `json:"delivery_meta,omitempty"`
	UnmountReport   *skills.UnmountReport `json:"unmount_report,omitempty"`
	UnmountError    string                `json:"unmount_error,omitempty"`
}

// DetectParent probes installed runner plugins in parallel and returns the
// active parent session descriptor, or nil if none report active: true.
func DetectParent(ctx context.Context, cfg config.Resolved, target TargetInfo) *store.ParentRef {
	installed := FindInstalled(cfg.PluginsDir, os.Getenv("PATH"))
	if len(installed) == 0 {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	statusReq := StatusRequest{
		Dir:       target.Dir,
		IsGit:     target.IsGit,
		GitRoot:   target.GitRoot,
		GitBranch: target.GitBranch,
	}

	results := make([]*store.ParentRef, len(installed))
	var wg sync.WaitGroup
	for i, p := range installed {
		wg.Add(1)
		go func(idx int, plug InstalledPlugin) {
			defer wg.Done()
			resp, err := callStatus(probeCtx, plug.Path, statusReq)
			if err != nil || !resp.Active {
				return
			}
			results[idx] = &store.ParentRef{
				Runner: plug.Name,
				Target: resp.ParentTarget,
			}
		}(i, p)
	}
	wg.Wait()

	for _, r := range results {
		if r != nil {
			return r
		}
	}
	return nil
}

// Report persists a child-to-parent report, optionally unmounts skills on `done`,
// and attempts delivery via the handoff's parent runner plugin (falling back cleanly
// to file-only if delivery is unsupported or fails).
func Report(ctx context.Context, cfg config.Resolved, req ReportRequest) (ReportResult, error) {
	status, err := store.ValidateReportStatus(req.Status)
	if err != nil {
		return ReportResult{}, err
	}

	summary := strings.TrimSpace(req.Summary)
	body := strings.TrimLeft(req.Body, "\r\n")
	if summary == "" && strings.TrimSpace(body) == "" {
		return ReportResult{}, errors.New("either --summary or --from-file report content is required")
	}

	getenv := req.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	workDir := strings.TrimSpace(req.WorkDir)
	if workDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return ReportResult{}, fmt.Errorf("get working directory: %w", err)
		}
		workDir = wd
	}
	workDir = canonicalPath(workDir)

	handoffID := strings.TrimSpace(req.HandoffID)
	var launchRec *store.LaunchRecord
	if handoffID == "" {
		handoffID = strings.TrimSpace(getenv("HOF_HANDOFF_ID"))
	}
	if handoffID == "" {
		resolvedID, rec, err := store.ResolveHandoffForDir(cfg.StoreDir, workDir)
		if err != nil {
			return ReportResult{}, err
		}
		handoffID = resolvedID
		launchRec = rec
	} else {
		if rec, err := store.LoadLaunch(cfg.StoreDir, handoffID); err == nil {
			launchRec = &rec
		}
	}

	var doc *store.Document
	if loaded, err := store.Load(cfg.StoreDir, handoffID); err == nil {
		doc = &loaded
	} else if launchRec != nil && strings.TrimSpace(launchRec.HandoffFile) != "" {
		if loaded, err := store.Load(cfg.StoreDir, launchRec.HandoffFile); err == nil {
			doc = &loaded
		}
	}

	title := ""
	var parent *store.ParentRef
	if launchRec != nil {
		title = strings.TrimSpace(launchRec.Title)
		if launchRec.Parent.Valid() {
			parent = launchRec.Parent
		}
	}
	if doc != nil {
		if title == "" {
			title = strings.TrimSpace(doc.Title)
		}
		if !parent.Valid() && doc.Parent.Valid() {
			parent = doc.Parent
		}
	}

	// Step 1: Always persist the report file first so delivery can reference report_file.
	saveIn := store.SaveReportInput{
		HandoffID: handoffID,
		Title:     title,
		Status:    status,
		Summary:   summary,
		Body:      body,
		WorkDir:   workDir,
		Parent:    parent,
	}
	var rep store.Report
	if req.DryRun {
		preview, err := store.PreviewReport(cfg.StoreDir, saveIn)
		if err != nil {
			return ReportResult{}, err
		}
		rep = preview
	} else {
		saved, err := store.SaveReport(cfg.StoreDir, saveIn)
		if err != nil {
			return ReportResult{}, err
		}
		rep = saved
	}

	res := ReportResult{
		Report: rep,
		DryRun: req.DryRun,
	}

	// Step 2: Automatically unmount skills on `done` for persistent checkouts mounted by this launch.
	if status == store.ReportStatusDone && !req.KeepSkills && launchRec != nil &&
		!launchRec.EphemeralWorktree && strings.TrimSpace(launchRec.MountedSkillsDir) != "" {
		if st, err := os.Stat(launchRec.MountedSkillsDir); err == nil && st.IsDir() {
			unmountRep, unmountErr := skills.Unmount(cfg.Skills, launchRec.MountedSkillsDir, skills.UnmountOptions{
				StateDir: cfg.StoreDir,
				DryRun:   req.DryRun,
			})
			if unmountErr != nil {
				res.UnmountError = unmountErr.Error()
			} else {
				res.UnmountReport = &unmountRep
				rep.UnmountedSkills = unmountRep.Removed
			}
		}
	}

	// Step 3: Attempt delivery via parent runner plugin (graceful fallback on any failure).
	if req.NoDeliver {
		rep.Delivered = false
		rep.DeliveryReason = "delivery skipped (--no-deliver)"
	} else if !parent.Valid() {
		rep.Delivered = false
		rep.DeliveryReason = "no parent runner recorded on handoff"
	} else {
		rep.DeliveryRunner = parent.Runner
		deliverOut := attemptParentDelivery(ctx, cfg, parent, ReportPluginInput{
			HandoffID:  handoffID,
			Title:      title,
			Status:     status,
			Summary:    rep.Summary,
			ReportFile: rep.File,
			WorkDir:    workDir,
			Target:     parent.Target,
			DryRun:     req.DryRun,
		})
		rep.Delivered = deliverOut.Delivered
		rep.DeliveryMethod = deliverOut.Method
		rep.DeliveryReason = deliverOut.Reason
		res.DeliveryCommand = deliverOut.Command
		res.DeliveryMeta = deliverOut.Meta
	}

	if !req.DryRun {
		if err := store.UpdateReport(rep); err != nil {
			return ReportResult{}, err
		}
	}
	res.Report = rep
	return res, nil
}

func attemptParentDelivery(ctx context.Context, cfg config.Resolved, parent *store.ParentRef, in ReportPluginInput) ReportPluginOutput {
	deliverCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	installed := FindInstalled(cfg.PluginsDir, os.Getenv("PATH"))
	var plug *InstalledPlugin
	for i := range installed {
		if installed[i].Name == parent.Runner {
			plug = &installed[i]
			break
		}
	}
	if plug == nil {
		return ReportPluginOutput{
			Delivered: false,
			Reason:    fmt.Sprintf("parent runner plugin %q is not installed", parent.Runner),
		}
	}

	statusResp, err := callStatus(deliverCtx, plug.Path, StatusRequest{Dir: in.WorkDir})
	if err != nil {
		return ReportPluginOutput{
			Delivered: false,
			Reason:    fmt.Sprintf("parent runner %q status failed: %v", parent.Runner, err),
		}
	}
	if !statusResp.SupportsReport {
		return ReportPluginOutput{
			Delivered: false,
			Reason:    fmt.Sprintf("parent runner %q does not support report delivery", parent.Runner),
		}
	}
	if !statusResp.Available {
		reason := statusResp.Reason
		if reason == "" {
			reason = fmt.Sprintf("parent runner %q is unavailable", parent.Runner)
		}
		return ReportPluginOutput{
			Delivered: false,
			Reason:    reason,
		}
	}

	out, err := callReport(deliverCtx, plug.Path, in)
	if err != nil {
		return ReportPluginOutput{
			Delivered: false,
			Reason:    fmt.Sprintf("parent runner %q report failed: %v", parent.Runner, err),
		}
	}
	return out
}

func callReport(ctx context.Context, pluginPath string, req ReportPluginInput) (ReportPluginOutput, error) {
	var resp ReportPluginOutput
	rawOut, err := execPluginJSON(ctx, pluginPath, "report", req)
	if err != nil {
		return resp, err
	}
	trimmed := bytes.TrimSpace(rawOut)
	if len(trimmed) == 0 {
		return ReportPluginOutput{Delivered: true}, nil
	}
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return resp, fmt.Errorf("invalid report JSON: %w", err)
	}
	return resp, nil
}
