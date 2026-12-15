# `hof` Runner Plugin Protocol

`hof` discovers runner plugins as standalone executables named `hof-runner-<name>` located in:

1. `~/.config/hof/plugins/` (managed by `hof install runner` / `hof runner remove`)
2. Any directory on `$PATH` (`plugins_dir` takes precedence on name collisions)

A runner plugin can be written in any language (Go, Python, Bash, TypeScript, Rust). It communicates with `hof` via JSON over stdin/stdout across up to 4 subcommands (`status` and `launch` required; `prepare` and `report` optional).

## Subcommands

### 1. `hof-runner-<name> status` (required)

Called by `hof discover`, `hof runner list`, `hof save`, and `hof report`. Must be read-only (no side effects).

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
    "active": true,
    "supports_report": true,
    "parent_target": {
      "block_id": "block:01a2...",
      "session_id": "sess_1"
    },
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

- Set `"active": true` when the caller is currently running inside this runner (used when `default_runner: auto` and to identify the parent session).
- Set `"supports_report": true` when the plugin implements the optional `report` subcommand.
- Set `"parent_target"` (opaque JSON object) when `"active": true` so `hof` can persist it on the handoff and pass it back to `<parent-runner> report` later.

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
    "handoff_id": "20261213-120000-task",
    "dir": "/abs/path/to/target",
    "work_dir": "/abs/path/to/worktree-or-target",
    "file": "/tmp/hof/20261213-120000-task.md",
    "title": "Task title",
    "prompt": "Read the handoff document at ...",
    "body": "# Handoff...",
    "source_dir": "/abs/path/to/caller",
    "parent": {
      "runner": "rex",
      "target": {"block_id": "block:01a2..."}
    },
    "report_mode": "brief",
    "env": {
      "HOF_HANDOFF_ID": "20261213-120000-task"
    },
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

Runners that support forwarding environment variables to child sessions should pass through `env` (for example `HOF_HANDOFF_ID`). Non-zero exit status signals an error (error message read from stderr) and causes `hof` to roll back any skills mounted for this launch.

### 4. `hof-runner-<name> report` (optional)

Called by `hof report` on the **parent runner** (the runner captured in `parent.runner` when the handoff was saved/launched — which may differ from the child launch runner) when `status` reported `"supports_report": true`.

- **stdin:**
  ```json
  {
    "handoff_id": "20261213-120000-task",
    "title": "Task title",
    "status": "done",
    "summary": "Implemented feature and verified all tests",
    "report_file": "/tmp/hof/reports/20261213-130000-20261213-120000-task-done.md",
    "work_dir": "/abs/path/to/worktree-or-target",
    "target": {
      "block_id": "block:01a2..."
    },
    "dry_run": false
  }
  ```
- **stdout:**
  ```json
  {
    "delivered": true,
    "method": "rex-send",
    "reason": "",
    "command": "rex send --submit -b block:01a2...",
    "meta": {}
  }
  ```

Guidelines for `report` implementations:
- Check that the target session/pane/thread is still reachable before sending.
- Guard against self-delivery (if the caller is running inside the same target pane/thread, return `"delivered": false` with a clear `reason`).
- Delivery failure is always non-fatal to `hof report`: the report is already persisted to `report_file` before `report` is called.
