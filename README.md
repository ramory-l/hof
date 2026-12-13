# hof

Universal, tool-agnostic CLI for handing off coding agent sessions across directories and runners (`bb`, `zellij`, `tmux`, `manual`, or custom YAML runners) with on-demand, project-scoped skill mounting and clean unmounting.

## Install

### Homebrew

```bash
brew install ramory-l/tap/hof
```

### From source

```bash
go install github.com/ramory-l/hof/cmd/hof@latest
```

## Configuration

`hof` resolves its configuration file in order:

1. `-c` / `--config <path>` flag
2. `$HOF_CONFIG`
3. `$XDG_CONFIG_HOME/hof/config.yaml` (default `~/.config/hof/config.yaml`)

`hof` works with zero configuration (using `$TMPDIR/hof` and built-in runners/agents). Add `~/.config/hof/config.yaml` to configure your master skills directory, default ignored skills, custom runners, or custom CLI agents:

```yaml
# Optional directory for temporary handoff documents (default: $TMPDIR/hof)
store_dir: ""

# On-demand project-scoped skill mounting (hidden in git info/exclude, removed by `hof unmount`)
skills:
  source: ~/path/to/skills
  dests:
    - .agents/skills
  ignore: []

# Optional custom launch runners (automatically exposed in `hof discover` & `hof launch`)
runners:
  rex:
    description: Launch via rex
    detect: "command -v rex"
    launch: "rex start --cwd {{shellquote .Dir}} --prompt-file {{shellquote .File}}"

# Optional custom CLI agents for terminal runners (zellij, tmux, manual)
agents: {}
```

## Commands

```bash
# Discover target git metadata, available skills, runners, and CLI agents
hof discover --dir /path/to/repo --json

# Save a handoff Markdown document from stdin
hof save --dir /path/to/repo --title "Implement auth" --json <<'EOF'
# Handoff: Implement auth
...
EOF

# Launch a new session (mounts filtered skills into the target project or fresh BB worktree)
hof launch --runner bb --file <id-or-path> --env worktree --mode root --ignore higgsfield,cloudflare --json
hof launch --runner zellij --file <id-or-path> --agent pi --only tdd,code-review --json
hof launch --runner manual --file <id-or-path> --json

# Mount / inspect / remove project-scoped skills directly
hof mount --dir /path/to/repo --ignore higgsfield
hof mounts
hof unmount --dir /path/to/repo
hof unmount --all

# Inspect and clean saved handoff documents
hof list
hof show <id-or-path>
hof clean --older-than 7d
```

## License

MIT
