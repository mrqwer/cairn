# cairn v4: focus — design

Owner request (2026-12-18): "too much, a bit hacky, scattered; fewer dependencies; easy control of
windows and sessions through cairn (delete, edit, …); remove everything that distracts, keep only the
most useful; install on any host and use without installing extra things. Also: a project manager
with tasks and notes per project (where things are, which tasks I did last on each project), the
agent harness and the AI tooling view stay. Reliable and stable." Approved approach: cut to the
core, release as v4.0.0.

## Goals

1. **Cut** what is not about agents, sessions and projects: the config hub, the host/VPS/laptop
   module, the knowledge (Markdown notes) module, the Neovim plugin and the module system itself.
2. **Project board**: per project, a task list (todo / doing / done, with times and an optional
   conversation link) and one Markdown notes file; "what did I do last here" at a glance.
3. **Control surface**: every session/window/conversation action is one key in the TUI and one
   button in the web (phone included): open, new, rename, restart, close window, stop session,
   archive, delete.
4. Keep: history and search, needs-you and approvals, accounts and limits, tasks (worktrees),
   declared projects and sync, the web and phone, notifications/watch, the agent harness (hooks;
   skills, MCP servers, plugins, memory per tool), doctor, demo, undo.

## Non-goals / anti-goals

- No new runtime dependency. Still one static binary; tmux the only external program for windows.
- No database: plain files under cairn's state/config dirs, written atomically.
- Do not break an upgrading user: a cairn.toml or state left over from a removed module must load
  (unknown removed sections are ignored with one `cairn doctor` note), and nothing in the user's
  own files is deleted by the upgrade.
- Do not touch the user's live tmux server or real tool configs in tests (fakes only).

## Decisions (controller's calls)

- **Remove**: `internal/confighub`, `internal/host` (and subpackages), `internal/knowledge`,
  `internal/modules`, `internal/nvim` and the top-level `nvim/` runtime, their commands, doctor
  checks, settings, web/TUI screens, docs (`modules.md`, `host.md`, `knowledge.md`, `nvim.md`) and
  profile examples. `internal/plan` and `internal/inventory` stay only as far as `workspace` needs
  them; anything left with no caller goes.
- **Board storage**: `<state>/board/<project-id>.json` (tasks) and `<state>/board/<project-id>.md`
  (notes), 0600, atomic write, every change recorded in the existing config-change history so
  `cairn undo` reverts it. Task: `id` (short, unique per project), `title`, `status`
  (`todo|doing|done`), `created`, `updated`, `done_at`, optional `conv` (conversation id).
  The project id is the one cairn already groups conversations by (declared project id, else the
  repo key the views use).
- **Board CLI**: `cairn task add [project] <title> [--conv id]`, `cairn task ls [project] [--all]
  [--json]`, `cairn task start|done|reopen|rm <id>`, `cairn task edit <id> <title>`;
  `cairn note [project]` opens `$VISUAL/$EDITOR`, `--print`, `--append <text>`, `--stdin`
  (replace). Project defaults to the one containing the current directory.
- **Board in views**: the project screen (web and TUI) shows doing, next todos, the last 5 done
  with dates, the last conversations, and the notes; add / start / done / edit inline. Web writes
  go through the fixed-argv runner like every other web action.
- **Control surface**: reuse the existing commands (`agent new|open|name|archive|rm`,
  `project window add|remove|rename`, …); add only what is missing (e.g. stop a project's session,
  restart a conversation). The `:` palette and the web More menu list these first.

## Delivery

Three parallel tracks in separate worktrees (cut, board, control), then an integration merge,
one whole-branch review, one fix wave, CI on Linux and macOS, release v4.0.0.
