# hof

Universal, tool-agnostic CLI for handing off coding agent sessions across directories and runners (`bb`, `zellij`, `tmux`, `manual`, or custom YAML runners) with declarative skill symlink distribution.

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

`hof` works with zero configuration (using `$TMPDIR/hof` and built-in runners/agents). Add `~/.config/hof/config.yaml` to configure skill symlink targets, custom runners, or custom CLI agents:

```yaml
# Optional directory for temporary handoff documents (default: $TMPDIR/hof)
store_dir: ""

# Universal symlink-based skill sync: source/<skill> -> target.dir/<skill>
skills:
  source: ~/path/to/skills
  auto_sync_on_launch: true
  targets:
    - name: bb
      dir: ~/.bb/skills
    - name: codex
      dir: $CODEX_HOME/skills
    - name: agents
      dir: ~/.agents/skills

# Optional custom launch runners (available automatically in `hof discover` & `hof launch`)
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
# Discover target git metadata, available runners, and installed CLI agents
hof discover --dir /path/to/repo --json

# Save a handoff Markdown document from stdin
hof save --dir /path/to/repo --title "Implement auth" --json <<'EOF'
# Handoff: Implement auth
...
EOF

# Launch a new session in the target directory
hof launch --runner bb --file <id-or-path> --env worktree --mode root --provider codex --json
hof launch --runner zellij --file <id-or-path> --agent pi --json
hof launch --runner tmux --file <id-or-path> --agent codex --json
hof launch --runner manual --file <id-or-path> --json

# Inspect and clean saved handoff documents
hof list
hof show <id-or-path>
hof clean --older-than 7d

# Manage universal skill symlinks (never touches unmanaged/third-party skills)
hof skills status
hof skills sync
hof skills clean --target bb
```

## License

MIT
