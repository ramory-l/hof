# `hof` Runner Plugin Protocol

`hof` discovers runner plugins as standalone executables named `hof-runner-<name>` located in:

1. `~/.config/hof/plugins/` (managed by `hof install runner` / `hof runner remove`)
2. Any directory on `$PATH` (`plugins_dir` takes precedence on name collisions)

A runner plugin can be written in any language (Go, Python, Bash, TypeScript, Rust). It communicates with `hof` via JSON over stdin/stdout across 3 subcommands.

## Subcommands

### 1. `hof-runner-<name> status` (required)

Called by `hof discover` and `hof runner list`. Must be read-only (no side effects).

- **stdin:**
  ```json
  {
    "dir": "/abs/path/to/target",
    "is_git": true,
    "git_root": "/abs/path/to/target",
    "git_branch": "main"
  }
  ```
- **stdout:**
  ```json
  {
    "available": true,
    "active": false,
    "description": "Short human description",
    "reason": "",
    "needs_agent": true,
    "options": [
      {
        "name": "session",
        "description": "Optional existing session",
        "default": "",
        "choices": ["main"]
      }
    ],
    "meta": {}
  }
  ```

Set `"active": true` when the caller is currently running inside this runner (used when `default_runner: auto`).

### 2. `hof-runner-<name> prepare` (optional — may output `{}`)

Called by `hof launch` **before** mounting skills. Use this only if the runner provisions a fresh working directory (such as a Git worktree) where skills should be mounted before the session starts.

- **stdin:**
  ```json
  {
    "dir": "/abs/path/to/target",
    "is_git": true,
    "git_root": "/abs/path/to/target",
    "title": "Task title",
    "options": {"env": "worktree"},
    "dry_run": false
  }
  ```
- **stdout:**
  ```json
  {
    "work_dir": "/abs/path/to/new/worktree",
    "environment_id": "env_123",
    "command": "optional command preview",
    "state": {"any": "opaque data passed back to launch"}
  }
  ```

Return `{}` (or empty stdout) when no separate work directory is created; `hof` will mount skills into `dir`.

### 3. `hof-runner-<name> launch` (required)

Called by `hof launch` **after** `prepare` and skill mounting.

- **stdin:**
  ```json
  {
    "dir": "/abs/path/to/target",
    "work_dir": "/abs/path/to/worktree-or-target",
    "file": "/tmp/hof/20261213-120000-task.md",
    "title": "Task title",
    "prompt": "Read the handoff document at ...",
    "body": "# Handoff...",
    "source_dir": "/abs/path/to/caller",
    "source_thread": "optional-source-thread-id",
    "agent": "pi",
    "agent_cmd": ["pi", "--name", "Task title", "@/tmp/hof/...", "..."],
    "options": {},
    "state": {},
    "dry_run": false
  }
  ```
- **stdout:**
  ```json
  {
    "ref": "clickable reference or ID",
    "thread_id": "optional thread ID",
    "session": "optional session name/ID",
    "command": "shell-quoted command executed",
    "output": "raw stdout summary",
    "meta": {}
  }
  ```

Non-zero exit status signals an error (error message read from stderr) and causes `hof` to roll back any skills mounted for this launch.
