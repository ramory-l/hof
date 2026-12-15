# hof

Universal, plugin-driven CLI for handing off coding agent sessions across directories and tools with on-demand, project-scoped skill mounting and clean unmounting.

The `hof` core has **zero hardcoded runners or agents** — runners are standalone executables (`hof-runner-<name>`) speaking a simple JSON stdin/stdout protocol (see [docs/PLUGIN-PROTOCOL.md](docs/PLUGIN-PROTOCOL.md)).

## Install

### Homebrew

```bash
brew install ramory-l/tap/hof
```

### From source

```bash
go install github.com/ramory-l/hof/cmd/hof@latest
```

## Runner Plugins

Install official runners from `runners/` in this repository, or any local executable / URL / `$PATH` plugin named `hof-runner-<name>`:

```bash
# Install official plugins (bb, rex, zellij, tmux)
hof install runner rex
hof install runner bb

# Or install a local / third-party plugin
hof install runner ./my-plugin/hof-runner-custom

# Inspect installed plugins and choose default selection policy
hof runner list
hof set runner auto   # follow active environment (e.g. bb inside BB, rex inside Rex)
hof set runner rex    # always prefer rex unless --runner overrides it
hof runner remove bb
```

## Configuration

`hof` reads `~/.config/hof/config.yaml` (override with `-c` / `$HOF_CONFIG`):

```yaml
# "auto" follows the active runner; or set an explicit plugin name ("rex", "bb", "manual")
default_runner: auto

# Optional directory for temporary handoff documents & mount state (default: $TMPDIR/hof)
store_dir: ""

# On-demand project-scoped skill mounting (hidden in git info/exclude, removed by `hof unmount`)
skills:
  source: ~/path/to/skills
  dests:
    - .agents/skills
  ignore: []

# CLI coding agents used by terminal runner plugins (rex, zellij, tmux) and `manual`
agents:
  pi:
    binary: pi
    args: ["--name", "{{.Title}}", "@{{.File}}", "{{.Prompt}}"]
  codex:
    binary: codex
    args: ["{{.Prompt}}"]
  agy:
    binary: agy
    args: ["-i", "{{.Prompt}}"]
```

## Commands

```bash
# Discover target git metadata, skills, CLI agents, and installed runner plugins
hof discover --dir /path/to/repo --json

# Save a handoff Markdown document from stdin (captures active parent session; --report defaults to brief)
hof save --dir /path/to/repo --title "Implement auth" --report brief --json <<'EOF'
# Handoff: Implement auth
...
EOF

# Launch via default/active runner or explicit --runner (mounts filtered skills automatically)
hof launch --runner rex --agent pi --file <id> --ignore higgsfield,cloudflare --json
hof launch --runner rex --opt placement=right --agent pi --file <id> --json
hof launch --runner bb --opt env=worktree --opt mode=root --opt provider=codex --file <id> --json
hof launch --runner manual --file <id> --json

# Report completion or blockers back to the parent session (auto-resolves --id from $HOF_HANDOFF_ID or cwd,
# persists to store_dir/reports/, auto-unmounts persistent skills on done, and delivers via parent runner)
hof report --status done --summary "Implemented auth and tests" --json
hof report --status blocked --summary "Waiting for OAuth credentials" --from-file - <<'EOF'
...
EOF

# Mount / inspect / remove project-scoped skills directly
hof mount --dir /path/to/repo --ignore higgsfield
hof mounts
hof unmount --dir /path/to/repo
hof unmount --all

# Inspect saved reports and handoffs
hof reports --id <handoff-id> --json
hof list
hof show <id-or-path>
hof clean --older-than 7d
```

## License

MIT
