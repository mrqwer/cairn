# Workspace guide

Needs tmux 3.2 or newer. Check with `cairn doctor workspace`.

## Quickstart (1 minute)

```
cairn project add api --root ~/code/api --template dev
cairn up
cairn open api
```

The root directory must exist. `project add` writes `~/.config/cairn/projects/api.toml`. `up` creates every active
project's session. `open` switches to it (or attaches). Templates: `dev`, `service`, `shell`.

## After a reboot

Run `cairn up`. It rebuilds sessions from config, never replays old processes, never kills anything.

To do it at every login: `cairn tmux service install --socket <name>`. Nothing starts until
the next login. Remove with `cairn tmux service uninstall`. Check with `cairn tmux service status`.

Clipboard in panes: a tmux server started before the desktop session has no `WAYLAND_DISPLAY`,
`DISPLAY`, `XDG_SESSION_TYPE`, `XDG_CURRENT_DESKTOP` or `HYPRLAND_INSTANCE_SIGNATURE`, so `wl-copy`
and the clipboard of nvim or claude fail in its panes. Installed from a desktop session (an active
`graphical-session.target`), both units start after that target and are wanted by it; otherwise
(headless) by `default.target`. `cairn tmux sync-env` copies those variables, as set in the systemd
user manager, into the server's global environment; the tmux unit runs it at start and `cairn up`
does the same before it creates panes. Panes already running keep their old environment. Units
installed by an older cairn: run `cairn tmux service install --yes` again; it rewrites and re-enables them.

## Keep an existing tmux session

- `cairn capture --list` shows live sessions cairn does not manage.
- `cairn capture <session>` prints the config that recreates it. Add `--write` to save it.
- `cairn adopt <session>` manages it in place, without restarting it. Remove the markers with `cairn adopt --release <project>`.

## Windows and panes made by hand

A window you open by hand in a managed session, or a pane you split by hand in a managed window, is drift.
`cairn plan` lists it as `report-drift` (apply never runs it), `cairn doctor workspace` warns, and `cairn ui`/`cairn web`
show the project as "N made by hand" with a "Made by hand in a managed session" panel.

- `cairn capture <project>` (the project id, or the session name of a managed project) prints the lines it would add to the project file.
- `cairn capture <project> --write` adds them (comments kept, recorded in history) and marks the windows and panes as
  managed. Nothing is restarted, moved or resized. On a terminal it shows the proposal and asks first; `--yes` skips the
  question. The ui key is `c` ("Keep what was made by hand"): it hands the terminal over to that question. The web shows
  the proposal before its confirm button.
- `cairn undo` takes the config change back and removes the markers capture set, so the windows and panes are made by
  hand again (`apply --prune` never closes them). After any undo, redo or `cairn history restore`, the markers capture set
  follow the config: set again where its windows and panes are back in the file (only on the same windows and panes, still in the same session and window, and only when no other one carries that marker; the others are named), removed where they left it.
- A managed pane moved into a new window (`break-pane`) is refused: move it back (`join-pane`) or close the window first.
- Panes made by hand inside a managed window that is no longer in the config are not reported: that window is already
  listed as not in the config, and `apply --prune` never closes a window holding a pane it does not manage.
- To stop the report for a project, set `drift = "ignore"` in its file (default `"report"`; `"enforce"` is not built).
- There is no revert: cairn never kills what it does not manage. Close the window or pane yourself.

## Agent windows

Each agent conversation of a project has a window of its own, `✻ <name>`, after the configured
windows (key `agent-<id>` in the project file, written by `cairn agents new`/`resume`/`fork`, removed
by `archive`/`rm`). They are the agents layer's: `plan` never lists one as made by hand or not in the
config, and `apply --prune` never closes one; one left without a binding (an undone `new`) gets a
`note-conv-window` line naming it. The `agent-` key prefix is reserved for them (a config error in a
window of your own). A window with key `agents` (from older configs) still works; new conversations do
not go there, and `cairn agents migrate-windows` moves its conversations out. Inside tmux,
`cairn agents new` applies the project before it switches to the new window. See the
[agents guide](agents.md#conversations-in-panes).

## Change the layout

Edit with `cairn project edit <id>`. Then `cairn plan` to preview and `cairn apply` to apply.
`apply` only adds and fixes managed windows and panes. Hand-made windows are reported, not touched.
Hand-made panes inside a managed window are never killed or restarted; they only stop the layout from
being applied (a skip-layout note). One exception: when a managed pane has to be re-created and the
window has no managed pane left, `apply` splits a hand-made pane to make room (it shrinks, nothing is killed).
Only one `cairn up`, `apply`, `open` or `adopt` runs at a time; another one waits a few seconds for the lock
(`<state>/workspace/apply.lock`) and then fails.

## A project in several directories

A project has one `root`. When its code lives in sibling directories too, list them in `dirs`:

```toml
id = "qyzyk"
root = "~/projects/qyzyk_lesson_new_front"
dirs = ["~/projects/qyzyk-lesson", "../qyzyk_study_front_back"]
```

`~/` is your home; a relative path is against `root`. A dir may not repeat or equal `root`. A missing
dir does not stop loading; `cairn doctor workspace` warns about it. With dirs:

- every agent launch in the project (new, resume, fork, account switch) passes each existing dir to the
  tool with the adapter's `add_dir` (`--add-dir <dir>` for claude, codex and agy); a missing one is left
  out with a note;
- a directory inside a dir belongs to the project: `agents import`, `agents resume --cwd`, `project which`,
  `task new` and the knowledge scope. When roots and dirs of several projects nest, the deepest wins, and at
  equal depth a project's root beats another project's dir. Paths are compared as written (a symlinked dir
  is matched by the path in the config, except in `project which`, which resolves symlinks);
- `cairn project ls` (and `--json`, `dirs`) and the project details in `cairn ui` / `cairn web` list them;
- the WIP snapshots look for repositories in them as in project roots.

## The project's DevLog note

The home, `N` in `cairn ui`, the web's Note tab and `cairn open <project> --note` use the project's
cockpit note. Name it in the project file:

```toml
note = "~/DevLog/25_Projects/BinAI-ML.md"
```

Without `note`, cairn reads `devlog_note` from `~/DevLog/99_System/system/project_registry.json`
for the entry whose `tmux_session` is the project's session (else whose `id` is the project's id).
`cairn open <project> --note` opens it in `$VISUAL`/`$EDITOR`: in a tmux popup inside tmux, here on a
terminal, and from `cairn web` (no terminal) in a new window of the tmux client you used last.
`cairn doctor workspace` warns when the registry and cairn disagree (a registry project cairn does not
have, another tmux session, another primary repository) and names the fix. cairn never edits the
registry.

## Undo

Every config change is recorded: list with `cairn history`, inspect with `cairn history show <id>`.
`cairn undo` reverts the latest change that is not itself an undo or a restore (or `cairn undo <id>`), so after `cairn history restore <id>` a bare `cairn undo` goes to the change before the restore. It changes config only; run `cairn apply`
afterwards. If a file changed after the event, undo refuses and writes nothing.

## Try it beside your own tmux

Use a separate tmux server for every command:

```
mkdir -p /tmp/demo
cairn project add demo --root /tmp/demo
cairn --socket try up
cairn --socket try open demo
```

Or `export CAIRN_TMUX_SOCKET=try`. Your default server is never touched.
Clean up: `tmux -L try kill-server`, then `cairn project archive demo` and `cairn project rm demo`.
Without the last two, a later `cairn up` on the default server creates `demo` there.

## Check health

`cairn doctor workspace` is read-only. It checks the tmux version, config files, project roots,
drift from config (`cairn apply` fixes it; clashes need `cairn plan` and a manual fix; windows and panes made by hand need `cairn capture <project>`) and the optional service.

## Playbook

| Question | Rule |
|---|---|
| How many sessions? | One session per project. Name it after the project (`session` in the config). |
| When does a window get its own entry? | When it runs a long process (server, watcher, logs) or needs its own layout. Everything else is a pane in an existing window. |
| Which restart policy? | `never` for shells and editors (default). `on-failure` for services (default for `role = "service"`); it also respawns a pane killed by a signal (Ctrl-C, SIGTERM, OOM). `always` only for processes that must never stay dead. |
| What does `apply --prune` kill? | Managed windows and panes that left the config, and only when they are idle shells. Busy panes, hand-made windows and other sessions are kept. It asks first; `--yes` skips the question. |
| A root directory is gone? | `cairn doctor workspace` warns. Fix the path with `cairn project edit <id>`, or `cairn project archive <id>`. |
| A project spans several directories? | Keep one `root` and list the others in `dirs`. |
| An editor pane after the editor quits? | A pane with `run` and the default restart `never` (shell, editor, command) continues with your `$SHELL` (`/bin/sh` when `$SHELL` is not an executable file) in the same directory, as if you had typed the command in a shell, also after Ctrl-C. When you exit that shell the pane closes and the next `apply` creates it again with its program. Only service panes, agent panes and panes with a restart policy keep a dead pane (remain-on-exit) for `apply` to restart or report. A single-string `run` (`run = ["npm run dev"]`) is run by `/bin/sh`, not tmux's default-shell, so write it in POSIX sh. Ctrl-Z in such a program leaves it stopped in the background while the shell starts (that shell cannot `fg` it); quit the program instead. Panes created before this behaviour keep the old one (a dead pane on quit) until they are created again, for example by `cairn up` after a reboot. |
