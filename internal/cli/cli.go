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
	"github.com/ramory-l/hof/internal/runner"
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

// App runs hof CLI commands.
type App struct {
	Build  BuildInfo
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Exec   runner.Exec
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

func (a *App) exec() runner.Exec {
	if a.Exec != nil {
		return a.Exec
	}
	return runner.OSExec{}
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 && *dir == "" {
		*dir = fs.Arg(0)
	}

	res, err := runner.Discover(ctx, a.exec(), cfg, *dir)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), res)
	}

	out := a.stdout()
	fmt.Fprintf(out, "Target:  %s", res.Target.Dir)
	if res.Target.IsGit {
		fmt.Fprintf(out, " (git: %s)", res.Target.GitBranch)
	}
	fmt.Fprintln(out)
	if res.Current.BBThreadID != "" {
		fmt.Fprintf(out, "Thread:  @thread:%s\n", res.Current.BBThreadID)
	}
	if res.Skills != nil {
		fmt.Fprintf(out, "Skills:  %d available from %s (mounted=%d, default_ignore=%d)\n",
			len(res.Skills.Available), res.Skills.Source, len(res.Skills.Mounted), len(res.Skills.DefaultIgnore))
	}
	fmt.Fprintln(out, "\nRunners:")
	for _, r := range res.Runners {
		mark := "unavailable"
		if r.Available {
			mark = "available"
		}
		extra := ""
		if r.ProjectID != "" {
			extra = fmt.Sprintf(" [project=%s (%s)]", r.ProjectName, r.ProjectID)
		} else if !r.Available && r.Reason != "" {
			extra = " (" + r.Reason + ")"
		}
		fmt.Fprintf(out, "  %-10s %-11s%s\n", r.ID, mark, extra)
	}
	fmt.Fprintln(out, "\nCLI Agents:")
	for _, ag := range res.Agents {
		mark := "missing"
		if ag.Available {
			mark = "available"
		}
		fmt.Fprintf(out, "  %-10s %s\n", ag.ID, mark)
	}
	return nil
}

func (a *App) runSave(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("save", a.stderr())
	dir := fs.String("dir", "", "Target directory for the handoff (defaults to current working directory)")
	title := fs.String("title", "", "Short descriptive title for the handoff")
	fromFile := fs.String("from-file", "-", "Read handoff markdown from path or '-' for stdin")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	target, err := runner.ResolveTarget(ctx, a.exec(), *dir)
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
	doc, err := store.Save(cfg.StoreDir, store.SaveInput{
		Title:        *title,
		TargetDir:    target.Dir,
		SourceDir:    sourceDir,
		SourceThread: strings.TrimSpace(a.exec().Getenv("BB_THREAD_ID")),
		Body:         string(bodyBytes),
	})
	if err != nil {
		return err
	}
	doc.Body = ""

	if *asJSON {
		return writeJSON(a.stdout(), doc)
	}
	fmt.Fprintf(a.stdout(), "Saved handoff %s\nFile: %s\nTarget: %s\n", doc.ID, doc.File, doc.TargetDir)
	return nil
}

func (a *App) runLaunch(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("launch", a.stderr())
	runnerID := fs.String("runner", "", "Runner ID (bb, zellij, tmux, manual, or custom runner from config)")
	fileRef := fs.String("file", "", "Handoff file path or saved handoff ID")
	dir := fs.String("dir", "", "Target directory override (defaults to handoff frontmatter target_dir or cwd)")
	title := fs.String("title", "", "Session title override")
	agent := fs.String("agent", "", "CLI agent for terminal runners (pi, codex, claude, agy, or custom)")
	mode := fs.String("mode", "", "BB thread mode: root (default) or child")
	envMode := fs.String("env", "", "BB environment: worktree (default for git) or checkout")
	baseBranch := fs.String("base-branch", "", "BB worktree base branch")
	projectID := fs.String("project", "", "Explicit BB project ID override")
	provider := fs.String("provider", "", "BB provider override")
	model := fs.String("model", "", "BB model override")
	reasoning := fs.String("reasoning-level", "", "BB reasoning level override")
	permission := fs.String("permission-mode", "", "BB permission mode (accept-edits, auto, full)")
	session := fs.String("session", "", "Zellij or tmux session name override")
	var ignoreSkills, onlySkills stringListFlag
	fs.Var(&ignoreSkills, "ignore", "Skills to ignore when mounting (comma-separated or repeatable)")
	fs.Var(&onlySkills, "only", "Mount only these skills (comma-separated or repeatable)")
	noSkills := fs.Bool("no-skills", false, "Skip mounting skills into the target project")
	dryRun := fs.Bool("dry-run", false, "Preview launch command and skill mounts without modifying disk")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	doc, err := store.Load(cfg.StoreDir, *fileRef)
	if err != nil {
		return err
	}

	res, err := runner.Launch(ctx, a.exec(), cfg, runner.LaunchRequest{
		Runner:         *runnerID,
		Doc:            doc,
		TargetDir:      *dir,
		Title:          *title,
		Agent:          *agent,
		Mode:           *mode,
		Env:            *envMode,
		BaseBranch:     *baseBranch,
		ProjectID:      *projectID,
		Provider:       *provider,
		Model:          *model,
		ReasoningLevel: *reasoning,
		PermissionMode: *permission,
		Session:        *session,
		IgnoreSkills:   ignoreSkills,
		OnlySkills:     onlySkills,
		NoSkills:       *noSkills,
		DryRun:         *dryRun,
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
	if res.Ref != "" {
		fmt.Fprintf(out, "Thread:  %s\n", res.Ref)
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

func (a *App) runMount(ctx context.Context, cfg config.Resolved, args []string) error {
	fs := newFlagSet("mount", a.stderr())
	dir := fs.String("dir", "", "Target project directory (defaults to current working directory)")
	var ignoreSkills, onlySkills stringListFlag
	fs.Var(&ignoreSkills, "ignore", "Skills to ignore (comma-separated or repeatable)")
	fs.Var(&onlySkills, "only", "Mount only these skills (comma-separated or repeatable)")
	dryRun := fs.Bool("dry-run", false, "Preview mount changes without modifying disk")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 && *dir == "" {
		*dir = fs.Arg(0)
	}

	target, err := runner.ResolveTarget(ctx, a.exec(), *dir)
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
	if err := fs.Parse(args); err != nil {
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

	target, err := runner.ResolveTarget(ctx, a.exec(), *dir)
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
	if err := fs.Parse(args); err != nil {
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
	if err := fs.Parse(args); err != nil {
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: hof show <id-or-path>")
	}

	doc, err := store.Load(cfg.StoreDir, fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), doc)
	}
	if *raw {
		fmt.Fprint(a.stdout(), doc.Body)
		return nil
	}
	fmt.Fprintf(a.stdout(), "ID:     %s\nFile:   %s\nTarget: %s\nTitle:  %s\n\n%s", doc.ID, doc.File, doc.TargetDir, doc.Title, doc.Body)
	return nil
}

func (a *App) runClean(cfg config.Resolved, args []string) error {
	fs := newFlagSet("clean", a.stderr())
	olderThan := fs.String("older-than", "7d", "Delete handoffs older than duration (e.g. 7d, 24h, 0s for all)")
	dryRun := fs.Bool("dry-run", false, "Show files that would be removed")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args); err != nil {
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
	fmt.Fprint(a.stdout(), `hof - universal session handoff CLI with on-demand project skill mounting

Usage:
  hof [-c <config.yaml>] <command> [options]

Commands:
  discover [--dir <path>] [--json]
      Inspect target directory, configured skills, available runners
      (bb, zellij, tmux, custom, manual), and installed CLI coding agents.

  save [--dir <path>] [--title <title>] [--from-file <path|->] [--json]
      Save a handoff Markdown document with frontmatter into store_dir ($TMPDIR/hof).

  launch --runner <id> --file <id-or-path> [options] [--json]
      Mount filtered skills into the target project (or fresh BB worktree)
      and launch a new session via the selected runner.
      Skill filters: --ignore a,b | --only a,b | --no-skills

  mount [--dir <path>] [--ignore a,b] [--only a,b] [--dry-run] [--json]
      Mount filtered skills from skills.source into <dir>/.agents/skills/
      (hidden via git info/exclude).

  unmount [--dir <path>] [--all] [--dry-run] [--json]
      Remove hof-mounted skills and git exclude entries from <dir> (or all tracked mounts).

  mounts [--json]
      List active project directories with hof-mounted skills.

  list [--limit <n>] [--json]
      List saved handoff documents (newest first).

  show <id-or-path> [--raw] [--json]
      Display a saved handoff document.

  clean [--older-than <7d>] [--dry-run] [--json]
      Remove old temporary handoff documents.

  version
      Print hof version.
`)
}
