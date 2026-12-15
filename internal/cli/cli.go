package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ramory-l/hof/internal/config"
	"github.com/ramory-l/hof/internal/plugin"
	"github.com/ramory-l/hof/internal/skills"
	"github.com/ramory-l/hof/internal/store"
)

// BuildInfo holds version metadata injected at build time.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// ExitError signals a specific process exit code without printing a duplicate prefix.
type ExitError struct {
	Code int
}

func (e ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// stringListFlag collects comma-separated and/or repeated flag values.
type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		if t := strings.TrimSpace(part); t != "" {
			*s = append(*s, t)
		}
	}
	return nil
}

// kvFlag collects repeatable key=value pairs.
type kvFlag map[string]string

func (m *kvFlag) String() string {
	if *m == nil {
		return ""
	}
	parts := make([]string, 0, len(*m))
	for k, v := range *m {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ",")
}

func (m *kvFlag) Set(val string) error {
	k, v, ok := strings.Cut(val, "=")
	k = strings.TrimSpace(k)
	if !ok || k == "" {
		return fmt.Errorf("expected key=value, got %q", val)
	}
	if *m == nil {
		*m = make(map[string]string)
	}
	(*m)[k] = strings.TrimSpace(v)
	return nil
}

// App runs hof CLI commands.
type App struct {
	Build  BuildInfo
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Home   string
	Temp   string
	Getenv func(string) string
}

func (a *App) stdin() io.Reader {
	if a.Stdin != nil {
		return a.Stdin
	}
	return os.Stdin
}

func (a *App) stdout() io.Writer {
	if a.Stdout != nil {
		return a.Stdout
	}
	return os.Stdout
}

func (a *App) stderr() io.Writer {
	if a.Stderr != nil {
		return a.Stderr
	}
	return os.Stderr
}

func (a *App) getenv() func(string) string {
	if a.Getenv != nil {
		return a.Getenv
	}
	return os.Getenv
}

// Run dispatches CLI arguments.
func (a *App) Run(args []string) error {
	var flagConfig string
	i := 0
	for i < len(args) {
		arg := args[i]
		if arg == "-c" || arg == "--config" {
			if i+1 >= len(args) {
				return errors.New("flag --config requires a path")
			}
			flagConfig = args[i+1]
			i += 2
			continue
		}
		if strings.HasPrefix(arg, "--config=") {
			flagConfig = strings.TrimPrefix(arg, "--config=")
			i++
			continue
		}
		break
	}
	rest := args[i:]
	if len(rest) == 0 {
		a.printUsage()
		return nil
	}

	cmd := rest[0]
	cmdArgs := rest[1:]

	switch cmd {
	case "-h", "--help", "help":
		a.printUsage()
		return nil
	case "-v", "--version", "version":
		return a.runVersion()
	}

	cfg, err := config.Resolve(config.Options{
		FlagConfig: flagConfig,
		HomeDir:    a.Home,
		TempDir:    a.Temp,
		Getenv:     a.getenv(),
	})
	if err != nil {
		return err
	}

	ctx := context.Background()
	switch cmd {
	case "discover":
		return a.runDiscover(ctx, cfg, cmdArgs)
	case "save":
		return a.runSave(ctx, cfg, cmdArgs)
	case "launch":
		return a.runLaunch(ctx, cfg, cmdArgs)
	case "report":
		return a.runReport(ctx, cfg, cmdArgs)
	case "reports":
		return a.runReports(cfg, cmdArgs)
	case "install":
		return a.runInstall(ctx, cfg, cmdArgs)
	case "runner":
		return a.runRunner(ctx, cfg, cmdArgs)
	case "set":
		return a.runSet(cfg, cmdArgs)
	case "mount":
		return a.runMount(ctx, cfg, cmdArgs)
	case "unmount":
		return a.runUnmount(ctx, cfg, cmdArgs)
	case "mounts":
		return a.runMounts(cfg, cmdArgs)
	case "list", "ls":
		return a.runList(cfg, cmdArgs)
	case "show":
		return a.runShow(cfg, cmdArgs)
	case "clean":
		return a.runClean(cfg, cmdArgs)
	default:
		return fmt.Errorf("unknown command %q (run `hof --help`)", cmd)
	}
}

func (a *App) runVersion() error {
	ver := a.Build.Version
	if ver == "" {
		ver = "dev"
	}
	line := "hof " + ver
	if a.Build.Commit != "" {
		line += " (" + a.Build.Commit + ")"
	}
	if a.Build.Date != "" {
		line += " " + a.Build.Date
	}
	fmt.Fprintln(a.stdout(), line)
	return nil
}

func (a *App) runDiscover(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("discover", a.stderr())
	dir := fs.String("dir", "", "Target directory (defaults to current working directory)")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 && *dir == "" {
		*dir = fs.Arg(0)
	}

	res, err := plugin.Discover(ctx, cfg, *dir)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), res)
	}

	out := a.stdout()
	fmt.Fprintf(out, "Target:   %s", res.Target.Dir)
	if res.Target.IsGit {
		fmt.Fprintf(out, " (git: %s)", res.Target.GitBranch)
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "Default:  %s (resolved -> %s)\n", res.DefaultRunner, res.ResolvedRunner)
	if res.ActiveParent.Valid() {
		fmt.Fprintf(out, "Parent:   %s\n", res.ActiveParent.Runner)
	}
	if res.Skills != nil {
		fmt.Fprintf(out, "Skills:   %d available from %s (mounted=%d, default_ignore=%d)\n",
			len(res.Skills.Available), res.Skills.Source, len(res.Skills.Mounted), len(res.Skills.DefaultIgnore))
	}
	fmt.Fprintln(out, "\nRunners:")
	for _, r := range res.Runners {
		state := "unavailable"
		if r.Available {
			state = "available"
		}
		var tags []string
		if r.Active {
			tags = append(tags, "active")
		}
		if r.SupportsReport {
			tags = append(tags, "report")
		}
		if r.IsDefault {
			tags = append(tags, "default")
		}
		if r.ID == res.ResolvedRunner {
			tags = append(tags, "resolved")
		}
		extra := ""
		if len(tags) > 0 {
			extra = " [" + strings.Join(tags, ", ") + "]"
		}
		if !r.Available && r.Reason != "" {
			extra += " (" + r.Reason + ")"
		}
		fmt.Fprintf(out, "  %-10s %-11s%s\n", r.ID, state, extra)
	}
	if len(res.Agents) > 0 {
		fmt.Fprintln(out, "\nCLI Agents:")
		for _, ag := range res.Agents {
			state := "missing"
			if ag.Available {
				state = "available"
			}
			fmt.Fprintf(out, "  %-10s %s\n", ag.ID, state)
		}
	}
	return nil
}

func (a *App) runSave(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("save", a.stderr())
	dir := fs.String("dir", "", "Target directory for the handoff (defaults to current working directory)")
	title := fs.String("title", "", "Short descriptive title for the handoff")
	reportMode := fs.String("report", store.ReportModeBrief, "Child report mode: brief, detailed, or none")
	fromFile := fs.String("from-file", "-", "Read handoff markdown from path or '-' for stdin")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	validMode, err := store.ValidateReportMode(*reportMode)
	if err != nil {
		return err
	}

	target, err := plugin.ResolveTarget(ctx, *dir)
	if err != nil {
		return err
	}

	var bodyBytes []byte
	if *fromFile == "" || *fromFile == "-" {
		bodyBytes, err = io.ReadAll(a.stdin())
	} else {
		bodyBytes, err = os.ReadFile(*fromFile)
	}
	if err != nil {
		return fmt.Errorf("read handoff body: %w", err)
	}
	if strings.TrimSpace(string(bodyBytes)) == "" {
		return errors.New("handoff body is empty")
	}

	sourceDir, _ := os.Getwd()
	parent := plugin.DetectParent(ctx, cfg, target)
	doc, err := store.Save(cfg.StoreDir, store.SaveInput{
		Title:      *title,
		TargetDir:  target.Dir,
		SourceDir:  sourceDir,
		Parent:     parent,
		ReportMode: validMode,
		Body:       string(bodyBytes),
	})
	if err != nil {
		return err
	}
	doc.Body = ""

	if *asJSON {
		return writeJSON(a.stdout(), doc)
	}
	fmt.Fprintf(a.stdout(), "Saved handoff %s\nFile:   %s\nTarget: %s\n", doc.ID, doc.File, doc.TargetDir)
	if doc.Parent.Valid() {
		fmt.Fprintf(a.stdout(), "Parent: %s\n", doc.Parent.Runner)
	}
	if doc.ReportMode != "" {
		fmt.Fprintf(a.stdout(), "Report: %s\n", doc.ReportMode)
	}
	return nil
}

func (a *App) runLaunch(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("launch", a.stderr())
	runnerID := fs.String("runner", "", "Runner plugin ID (defaults to default_runner / auto)")
	fileRef := fs.String("file", "", "Handoff file path or saved handoff ID")
	dir := fs.String("dir", "", "Target directory override (defaults to handoff target_dir or cwd)")
	title := fs.String("title", "", "Session title override")
	agent := fs.String("agent", "", "Configured CLI agent ID for terminal runner plugins")
	reportMode := fs.String("report", "", "Child report mode override: brief, detailed, or none")
	var opts kvFlag
	fs.Var(&opts, "opt", "Runner option as key=value (repeatable)")
	fs.Var(&opts, "var", "Alias for --opt")
	var ignoreSkills, onlySkills stringListFlag
	fs.Var(&ignoreSkills, "ignore", "Skills to ignore when mounting (comma-separated or repeatable)")
	fs.Var(&onlySkills, "only", "Mount only these skills (comma-separated or repeatable)")
	noSkills := fs.Bool("no-skills", false, "Skip mounting skills into the target project")
	dryRun := fs.Bool("dry-run", false, "Preview launch command and skill mounts without modifying disk")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	doc, err := store.Load(cfg.StoreDir, *fileRef)
	if err != nil {
		return err
	}

	res, err := plugin.Launch(ctx, cfg, plugin.LaunchRequest{
		Runner:       *runnerID,
		Doc:          doc,
		TargetDir:    *dir,
		Title:        *title,
		Agent:        *agent,
		ReportMode:   *reportMode,
		Options:      opts,
		IgnoreSkills: ignoreSkills,
		OnlySkills:   onlySkills,
		NoSkills:     *noSkills,
		DryRun:       *dryRun,
	})
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(a.stdout(), res)
	}

	out := a.stdout()
	if res.DryRun {
		fmt.Fprintf(out, "[dry-run] runner=%s target=%s\n", res.Runner, res.TargetDir)
	} else {
		fmt.Fprintf(out, "Launched via %s in %s\n", res.Runner, res.WorkDir)
	}
	if res.HandoffID != "" {
		fmt.Fprintf(out, "Handoff: %s\n", res.HandoffID)
	}
	if res.Parent.Valid() {
		fmt.Fprintf(out, "Parent:  %s\n", res.Parent.Runner)
	}
	if res.ReportMode != "" {
		fmt.Fprintf(out, "Report:  %s\n", res.ReportMode)
	}
	if res.Ref != "" {
		fmt.Fprintf(out, "Ref:     %s\n", res.Ref)
	}
	if res.EnvironmentID != "" {
		fmt.Fprintf(out, "Env:     %s (%s)\n", res.EnvironmentID, res.WorkDir)
	}
	if res.Agent != "" {
		fmt.Fprintf(out, "Agent:   %s\n", res.Agent)
	}
	if res.Session != "" {
		fmt.Fprintf(out, "Session: %s\n", res.Session)
	}
	if res.MountedSkills != nil {
		fmt.Fprintf(out, "Skills:  mounted=%d ignored=%d skipped_existing=%d\n",
			len(res.MountedSkills.Mounted), len(res.MountedSkills.Ignored), len(res.MountedSkills.SkippedExisting))
	}
	if res.UnmountCmd != "" {
		fmt.Fprintf(out, "Cleanup: %s\n", res.UnmountCmd)
	}
	fmt.Fprintf(out, "File:    %s\n", res.File)
	if res.Command != "" {
		fmt.Fprintf(out, "Cmd:     %s\n", res.Command)
	}
	if len(res.Commands) > 0 {
		fmt.Fprintln(out, "\nCommands:")
		for k, v := range res.Commands {
			fmt.Fprintf(out, "  [%s] %s\n", k, v)
		}
	}
	return nil
}

func (a *App) runReport(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("report", a.stderr())
	handoffID := fs.String("id", "", "Handoff ID (defaults to $HOF_HANDOFF_ID or latest handoff matching cwd)")
	status := fs.String("status", "", "Report status: done or blocked (required)")
	summary := fs.String("summary", "", "Concise summary of work completed or blocker")
	fromFile := fs.String("from-file", "", "Read detailed report markdown from path or '-' for stdin")
	dir := fs.String("dir", "", "Working directory override for auto-resolving --id (defaults to cwd)")
	keepSkills := fs.Bool("keep-skills", false, "Do not automatically unmount skills on --status done")
	noDeliver := fs.Bool("no-deliver", false, "Persist report file only without notifying parent runner")
	dryRun := fs.Bool("dry-run", false, "Preview report persistence, skill cleanup, and delivery without side effects")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if strings.TrimSpace(*status) == "" {
		return errors.New("flag --status is required (done or blocked)")
	}

	var body string
	if strings.TrimSpace(*fromFile) != "" {
		var bodyBytes []byte
		var err error
		if *fromFile == "-" {
			bodyBytes, err = io.ReadAll(a.stdin())
		} else {
			bodyBytes, err = os.ReadFile(*fromFile)
		}
		if err != nil {
			return fmt.Errorf("read report body: %w", err)
		}
		body = string(bodyBytes)
	}

	res, err := plugin.Report(ctx, cfg, plugin.ReportRequest{
		HandoffID:  *handoffID,
		Status:     *status,
		Summary:    *summary,
		Body:       body,
		WorkDir:    *dir,
		KeepSkills: *keepSkills,
		NoDeliver:  *noDeliver,
		DryRun:     *dryRun,
		Getenv:     a.getenv(),
	})
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(a.stdout(), res)
	}

	out := a.stdout()
	rep := res.Report
	if res.DryRun {
		fmt.Fprintf(out, "[dry-run] report status=%s handoff=%s\n", rep.Status, rep.HandoffID)
	} else {
		fmt.Fprintf(out, "Reported %s for handoff %s\n", rep.Status, rep.HandoffID)
	}
	fmt.Fprintf(out, "Report:   %s\n", rep.ID)
	fmt.Fprintf(out, "File:     %s\n", rep.File)
	if rep.Delivered {
		method := rep.DeliveryMethod
		if method == "" {
			method = "report"
		}
		fmt.Fprintf(out, "Delivery: delivered via %s (%s)\n", rep.DeliveryRunner, method)
	} else {
		reason := rep.DeliveryReason
		if reason == "" {
			reason = "file-only"
		}
		fmt.Fprintf(out, "Delivery: not delivered (%s)\n", reason)
	}
	if len(rep.UnmountedSkills) > 0 {
		fmt.Fprintf(out, "Cleanup:  unmounted %d skill(s) (%s)\n", len(rep.UnmountedSkills), strings.Join(rep.UnmountedSkills, ", "))
	}
	if res.UnmountError != "" {
		fmt.Fprintf(out, "Cleanup:  warning: %s\n", res.UnmountError)
	}
	return nil
}

func (a *App) runReports(cfg config.Resolved, args []string) error {
	fs := newFlagSet("reports", a.stderr())
	handoffID := fs.String("id", "", "Filter reports by handoff ID")
	limit := fs.Int("limit", 20, "Maximum number of reports to list (0 = all)")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	reports, err := store.ListReports(cfg.StoreDir, *handoffID, *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		if reports == nil {
			reports = []store.Report{}
		}
		return writeJSON(a.stdout(), reports)
	}
	if len(reports) == 0 {
		fmt.Fprintln(a.stdout(), "No saved reports.")
		return nil
	}
	for _, r := range reports {
		delivery := "saved"
		if r.Delivered {
			delivery = "delivered"
		}
		fmt.Fprintf(a.stdout(), "%s  %-7s  %-9s  %s  %s\n", r.ID, r.Status, delivery, r.HandoffID, r.Summary)
	}
	return nil
}

// runInstall handles `hof install runner <source> ...` as a natural alias for `hof runner install`.
func (a *App) runInstall(ctx context.Context, cfg config.Resolved, args []string) error {
	if len(args) == 0 || args[0] != "runner" {
		return errors.New("usage: hof install runner <name|path|url> [--name <id>] [--ref <branch>] [--json]")
	}
	return a.runRunnerInstall(ctx, cfg, args[1:])
}

func (a *App) runRunner(ctx context.Context, cfg config.Resolved, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: hof runner <install|list|remove> [options]")
	}
	switch args[0] {
	case "install":
		return a.runRunnerInstall(ctx, cfg, args[1:])
	case "list", "ls":
		return a.runRunnerList(ctx, cfg, args[1:])
	case "remove", "rm", "uninstall":
		return a.runRunnerRemove(cfg, args[1:])
	default:
		return fmt.Errorf("unknown runner subcommand %q (expected install, list, or remove)", args[0])
	}
}

func (a *App) runRunnerInstall(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("runner install", a.stderr())
	name := fs.String("name", "", "Explicit runner plugin name override")
	ref := fs.String("ref", "main", "Git branch or tag when installing from the official registry repo")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hof install runner <name|path|url> [--name <id>] [--ref <branch>] [--json]")
	}

	res, err := plugin.Install(ctx, cfg, plugin.InstallOptions{
		Source: fs.Arg(0),
		Name:   *name,
		Ref:    *ref,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), res)
	}
	avail := "unavailable"
	if res.Status.Available {
		avail = "available"
	}
	fmt.Fprintf(a.stdout(), "Installed runner %q (%s)\nPath: %s\nFrom: %s\n", res.Name, avail, res.Path, res.From)
	if !res.Status.Available && res.Status.Reason != "" {
		fmt.Fprintf(a.stdout(), "Note: %s\n", res.Status.Reason)
	}
	return nil
}

func (a *App) runRunnerList(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("runner list", a.stderr())
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	disc, err := plugin.Discover(ctx, cfg, "")
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), map[string]any{
			"default_runner":  disc.DefaultRunner,
			"resolved_runner": disc.ResolvedRunner,
			"plugins_dir":     cfg.PluginsDir,
			"runners":         disc.Runners,
		})
	}
	out := a.stdout()
	fmt.Fprintf(out, "Default: %s (resolved -> %s)\nPlugins: %s\n\n", disc.DefaultRunner, disc.ResolvedRunner, cfg.PluginsDir)
	for _, r := range disc.Runners {
		state := "unavailable"
		if r.Available {
			state = "available"
		}
		var tags []string
		if r.Active {
			tags = append(tags, "active")
		}
		if r.IsDefault {
			tags = append(tags, "default")
		}
		tagStr := ""
		if len(tags) > 0 {
			tagStr = " [" + strings.Join(tags, ", ") + "]"
		}
		loc := r.Path
		if loc == "" {
			loc = "(builtin)"
		}
		fmt.Fprintf(out, "  %-10s %-11s%s  %s\n", r.ID, state, tagStr, loc)
	}
	return nil
}

func (a *App) runRunnerRemove(cfg config.Resolved, args []string) error {
	fs := newFlagSet("runner remove", a.stderr())
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hof runner remove <name>")
	}
	name := fs.Arg(0)
	removed, err := plugin.Remove(cfg, name)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), map[string]string{
			"removed": name,
			"path":    removed,
		})
	}
	fmt.Fprintf(a.stdout(), "Removed runner %q (%s)\n", name, removed)
	return nil
}

func (a *App) runSet(cfg config.Resolved, args []string) error {
	if len(args) != 2 || args[0] != "runner" {
		return errors.New("usage: hof set runner <name|auto|manual>")
	}
	target := strings.TrimSpace(args[1])
	if target == "" {
		return errors.New("runner name is required")
	}
	if target != config.DefaultRunnerAuto && target != "manual" {
		installed := plugin.FindInstalled(cfg.PluginsDir, os.Getenv("PATH"))
		found := false
		for _, p := range installed {
			if p.Name == target {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("runner plugin %q is not installed (run `hof install runner %s` first, or choose `auto` / `manual`)", target, target)
		}
	}
	if err := config.SetDefaultRunner(cfg.WritablePath, target); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout(), "Default runner set to %q in %s\n", target, cfg.WritablePath)
	return nil
}

func (a *App) runMount(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("mount", a.stderr())
	dir := fs.String("dir", "", "Target project directory (defaults to current working directory)")
	var ignoreSkills, onlySkills stringListFlag
	fs.Var(&ignoreSkills, "ignore", "Skills to ignore (comma-separated or repeatable)")
	fs.Var(&onlySkills, "only", "Mount only these skills (comma-separated or repeatable)")
	dryRun := fs.Bool("dry-run", false, "Preview mount changes without modifying disk")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 && *dir == "" {
		*dir = fs.Arg(0)
	}

	target, err := plugin.ResolveTarget(ctx, *dir)
	if err != nil {
		return err
	}
	rep, err := skills.Mount(cfg.Skills, target.Dir, skills.MountOptions{
		Ignore:   ignoreSkills,
		Only:     onlySkills,
		StateDir: cfg.StoreDir,
		DryRun:   *dryRun,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), rep)
	}
	out := a.stdout()
	fmt.Fprintf(out, "Mounted %d skill(s) into %s (%s)\n", len(rep.Mounted), rep.TargetDir, strings.Join(rep.Dests, ", "))
	if len(rep.Ignored) > 0 {
		fmt.Fprintf(out, "  ignored: %s\n", strings.Join(rep.Ignored, ", "))
	}
	if len(rep.SkippedExisting) > 0 {
		fmt.Fprintf(out, "  skipped existing (project-owned): %s\n", strings.Join(rep.SkippedExisting, ", "))
	}
	if len(rep.Removed) > 0 {
		fmt.Fprintf(out, "  removed stale: %s\n", strings.Join(rep.Removed, ", "))
	}
	return nil
}

func (a *App) runUnmount(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("unmount", a.stderr())
	dir := fs.String("dir", "", "Target project directory (defaults to current working directory)")
	all := fs.Bool("all", false, "Unmount hof-managed skills from all tracked directories")
	dryRun := fs.Bool("dry-run", false, "Preview removals without modifying disk")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 && *dir == "" {
		*dir = fs.Arg(0)
	}

	if *all {
		reports, err := skills.UnmountAll(cfg.Skills, cfg.StoreDir, *dryRun)
		if err != nil {
			return err
		}
		if *asJSON {
			if reports == nil {
				reports = []skills.UnmountReport{}
			}
			return writeJSON(a.stdout(), reports)
		}
		if len(reports) == 0 {
			fmt.Fprintln(a.stdout(), "No active skill mounts.")
			return nil
		}
		for _, r := range reports {
			fmt.Fprintf(a.stdout(), "%s: removed %d skill(s)\n", r.TargetDir, len(r.Removed))
		}
		return nil
	}

	target, err := plugin.ResolveTarget(ctx, *dir)
	if err != nil {
		return err
	}
	rep, err := skills.Unmount(cfg.Skills, target.Dir, skills.UnmountOptions{
		StateDir: cfg.StoreDir,
		DryRun:   *dryRun,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), rep)
	}
	fmt.Fprintf(a.stdout(), "Unmounted %d skill(s) from %s\n", len(rep.Removed), rep.TargetDir)
	return nil
}

func (a *App) runMounts(cfg config.Resolved, args []string) error {
	fs := newFlagSet("mounts", a.stderr())
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	records, err := skills.ListMounts(cfg.StoreDir)
	if err != nil {
		return err
	}
	if *asJSON {
		if records == nil {
			records = []skills.MountRecord{}
		}
		return writeJSON(a.stdout(), records)
	}
	if len(records) == 0 {
		fmt.Fprintln(a.stdout(), "No active skill mounts.")
		return nil
	}
	for _, r := range records {
		fmt.Fprintf(a.stdout(), "%s  (%d skills, mounted %s)\n", r.TargetDir, len(r.Skills), r.MountedAt.Format(time.RFC3339))
	}
	return nil
}

func (a *App) runList(cfg config.Resolved, args []string) error {
	fs := newFlagSet("list", a.stderr())
	limit := fs.Int("limit", 20, "Maximum number of handoffs to list (0 = all)")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	docs, err := store.List(cfg.StoreDir, *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		if docs == nil {
			docs = []store.Document{}
		}
		return writeJSON(a.stdout(), docs)
	}
	if len(docs) == 0 {
		fmt.Fprintln(a.stdout(), "No saved handoffs.")
		return nil
	}
	for _, d := range docs {
		target := filepath.Base(d.TargetDir)
		if target == "" || target == "." {
			target = "-"
		}
		fmt.Fprintf(a.stdout(), "%s  %-16s  %s\n", d.ID, target, d.Title)
	}
	return nil
}

func (a *App) runShow(cfg config.Resolved, args []string) error {
	fs := newFlagSet("show", a.stderr())
	raw := fs.Bool("raw", false, "Print raw body only")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hof show <id-or-path>")
	}

	doc, err := store.Load(cfg.StoreDir, fs.Arg(0))
	if err != nil {
		return err
	}
	reports, _ := store.ListReports(cfg.StoreDir, doc.ID, 0)
	if *asJSON {
		type showJSON struct {
			store.Document
			Reports []store.Report `json:"reports,omitempty"`
		}
		return writeJSON(a.stdout(), showJSON{Document: doc, Reports: reports})
	}
	if *raw {
		fmt.Fprint(a.stdout(), doc.Body)
		return nil
	}
	out := a.stdout()
	fmt.Fprintf(out, "ID:     %s\nFile:   %s\nTarget: %s\nTitle:  %s\n", doc.ID, doc.File, doc.TargetDir, doc.Title)
	if doc.Parent.Valid() {
		fmt.Fprintf(out, "Parent: %s\n", doc.Parent.Runner)
	}
	if doc.ReportMode != "" {
		fmt.Fprintf(out, "Report: %s\n", doc.ReportMode)
	}
	fmt.Fprintf(out, "\n%s", doc.Body)
	if len(reports) > 0 {
		fmt.Fprintln(out, "\nReports:")
		for _, r := range reports {
			delivery := "saved"
			if r.Delivered {
				delivery = "delivered"
			}
			fmt.Fprintf(out, "  [%s/%s] %s (%s)\n", r.Status, delivery, r.Summary, r.File)
		}
	}
	return nil
}

func (a *App) runClean(cfg config.Resolved, args []string) error {
	fs := newFlagSet("clean", a.stderr())
	olderThan := fs.String("older-than", "7d", "Delete handoffs older than duration (e.g. 7d, 24h, 0s for all)")
	dryRun := fs.Bool("dry-run", false, "Show files that would be removed")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	dur, err := store.ParseDuration(*olderThan)
	if err != nil {
		return err
	}
	removed, err := store.Clean(cfg.StoreDir, dur, *dryRun, time.Now())
	if err != nil {
		return err
	}
	if *asJSON {
		if removed == nil {
			removed = []string{}
		}
		return writeJSON(a.stdout(), map[string]any{
			"dry_run": *dryRun,
			"removed": removed,
		})
	}
	if len(removed) == 0 {
		fmt.Fprintln(a.stdout(), "Nothing to clean.")
		return nil
	}
	verb := "Removed"
	if *dryRun {
		verb = "Would remove"
	}
	for _, p := range removed {
		fmt.Fprintf(a.stdout(), "%s %s\n", verb, p)
	}
	return nil
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	// Separate flags (with their values) from positional args so users can write
	// either `hof install runner --json rex` or `hof install runner rex --json`.
	var flagsPart, posPart []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posPart = append(posPart, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			posPart = append(posPart, arg)
			continue
		}
		flagsPart = append(flagsPart, arg)
		trimmed := strings.TrimLeft(arg, "-")
		if strings.Contains(trimmed, "=") {
			continue
		}
		if f := fs.Lookup(trimmed); f != nil {
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flagsPart = append(flagsPart, args[i])
			}
		}
	}
	return fs.Parse(append(flagsPart, posPart...))
}

func newFlagSet(name string, errOut io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("hof "+name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	return fs
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func (a *App) printUsage() {
	fmt.Fprint(a.stdout(), `hof - plugin-driven session handoff CLI with on-demand project skill mounting

Usage:
  hof [-c <config.yaml>] <command> [options]

Runner Plugins:
  install runner <name|path|url> [--name <id>] [--ref <branch>] [--json]
      Install a runner plugin (hof-runner-<name>) into ~/.config/hof/plugins/.
      Official runners: bb, rex, zellij, tmux.

  runner <install|list|remove> [options]
      Manage installed runner plugins.

  set runner <name|auto|manual>
      Set default_runner in ~/.config/hof/config.yaml.
      Explicit runner wins over active environment; "auto" follows the active runner.

Handoff:
  discover [--dir <path>] [--json]
      Inspect target directory, configured skills, CLI agents, and installed runner plugins.

  save [--dir <path>] [--title <title>] [--report <brief|detailed|none>] [--from-file <path|->] [--json]
      Save a handoff Markdown document with frontmatter (including active parent session) into store_dir ($TMPDIR/hof).

  launch [--runner <id>] --file <id-or-path> [--agent <id>] [--report <brief|detailed|none>] [--opt k=v]... [--ignore a,b | --only a,b | --no-skills] [--dry-run] [--json]
      Prepare environment, mount filtered skills, and launch a new session via the runner plugin.

  report [--id <id>] --status <done|blocked> [--summary <text>] [--from-file <path|->] [--keep-skills] [--no-deliver] [--dry-run] [--json]
      Persist a child-to-parent report, auto-unmount persistent skills on done, and deliver to the parent runner.

  reports [--id <handoff-id>] [--limit <n>] [--json]
  list [--limit <n>] [--json]
  show <id-or-path> [--raw] [--json]
  clean [--older-than <7d>] [--dry-run] [--json]

Skills:
  mount [--dir <path>] [--ignore a,b | --only a,b] [--dry-run] [--json]
  unmount [--dir <path>] [--all] [--dry-run] [--json]
  mounts [--json]

  version
`)
}
