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
	case "list", "ls":
		return a.runList(cfg, cmdArgs)
	case "show":
		return a.runShow(cfg, cmdArgs)
	case "clean":
		return a.runClean(cfg, cmdArgs)
	case "skills":
		return a.runSkills(cfg, cmdArgs)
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

type launchEnvelope struct {
	runner.LaunchResult
	SkillsSync *skills.Report `json:"skills_sync,omitempty"`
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
	noSync := fs.Bool("no-sync", false, "Skip automatic skills symlink sync before launch")
	dryRun := fs.Bool("dry-run", false, "Preview launch command without executing")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	doc, err := store.Load(cfg.StoreDir, *fileRef)
	if err != nil {
		return err
	}

	var syncRep *skills.Report
	if !*noSync && !*dryRun && cfg.Skills.ShouldAutoSyncOnLaunch() {
		rep, err := skills.Sync(cfg.Skills, skills.Options{})
		if err != nil {
			fmt.Fprintf(a.stderr(), "hof: warning: skills auto-sync failed: %v\n", err)
		} else {
			syncRep = &rep
		}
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
		DryRun:         *dryRun,
	})
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(a.stdout(), launchEnvelope{
			LaunchResult: res,
			SkillsSync:   syncRep,
		})
	}

	out := a.stdout()
	if res.DryRun {
		fmt.Fprintf(out, "[dry-run] runner=%s target=%s\n", res.Runner, res.TargetDir)
	} else {
		fmt.Fprintf(out, "Launched via %s in %s\n", res.Runner, res.TargetDir)
	}
	if res.Ref != "" {
		fmt.Fprintf(out, "Thread: %s\n", res.Ref)
	}
	if res.Agent != "" {
		fmt.Fprintf(out, "Agent:  %s\n", res.Agent)
	}
	if res.Session != "" {
		fmt.Fprintf(out, "Session: %s\n", res.Session)
	}
	fmt.Fprintf(out, "File:   %s\n", res.File)
	if res.Command != "" {
		fmt.Fprintf(out, "Cmd:    %s\n", res.Command)
	}
	if len(res.Commands) > 0 {
		fmt.Fprintln(out, "\nCommands:")
		for k, v := range res.Commands {
			fmt.Fprintf(out, "  [%s] %s\n", k, v)
		}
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

func (a *App) runSkills(cfg config.Resolved, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: hof skills <sync|status|clean> [options]")
	}
	sub := args[0]
	subArgs := args[1:]

	fs := newFlagSet("skills "+sub, a.stderr())
	target := fs.String("target", "", "Limit operation to one named target from config")
	dryRun := fs.Bool("dry-run", false, "Preview symlink changes without modifying disk")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(subArgs); err != nil {
		return err
	}

	opts := skills.Options{
		TargetFilter: *target,
		DryRun:       *dryRun,
	}

	var (
		rep skills.Report
		err error
	)
	switch sub {
	case "sync":
		rep, err = skills.Sync(cfg.Skills, opts)
	case "status":
		rep, err = skills.Status(cfg.Skills, opts)
	case "clean":
		rep, err = skills.Clean(cfg.Skills, opts)
	default:
		return fmt.Errorf("unknown skills subcommand %q (expected sync, status, or clean)", sub)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout(), rep)
	}

	out := a.stdout()
	fmt.Fprintf(out, "Source: %s (%d skills)\n", rep.Source, len(rep.Skills))
	for _, t := range rep.Targets {
		state := "enabled"
		if !t.Enabled {
			state = "disabled"
		}
		fmt.Fprintf(out, "  %-10s (%s) %s\n", t.Name, state, t.Dir)
		switch sub {
		case "sync":
			fmt.Fprintf(out, "    linked=%d ok=%d pruned=%d conflicts=%d\n", len(t.Linked), len(t.OK), len(t.Pruned), len(t.Conflicts))
		case "status":
			fmt.Fprintf(out, "    ok=%d missing=%d stale=%d conflicts=%d\n", len(t.OK), len(t.Missing), len(t.Stale), len(t.Conflicts))
		case "clean":
			fmt.Fprintf(out, "    removed=%d\n", len(t.Pruned))
		}
		if len(t.Conflicts) > 0 {
			fmt.Fprintf(out, "    conflicts: %s\n", strings.Join(t.Conflicts, ", "))
		}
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
	fmt.Fprint(a.stdout(), `hof - universal session handoff and skill symlink CLI

Usage:
  hof [-c <config.yaml>] <command> [options]

Commands:
  discover [--dir <path>] [--json]
      Inspect target directory, available runners (bb, zellij, tmux, custom, manual),
      and installed CLI coding agents.

  save [--dir <path>] [--title <title>] [--from-file <path|->] [--json]
      Save a handoff Markdown document with frontmatter into store_dir ($TMPDIR/hof).

  launch --runner <id> --file <id-or-path> [options] [--json]
      Launch a new session in the target directory via the selected runner.
      Auto-syncs configured skill symlinks unless --no-sync is set.

  list [--limit <n>] [--json]
      List saved handoff documents (newest first).

  show <id-or-path> [--raw] [--json]
      Display a saved handoff document.

  clean [--older-than <7d>] [--dry-run] [--json]
      Remove old temporary handoff documents.

  skills <sync|status|clean> [--target <name>] [--dry-run] [--json]
      Manage universal symlinks from skills.source into configured target directories.

  version
      Print hof version.
`)
}
