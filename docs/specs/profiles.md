# Spec: profiles — example profiles and the migration guide

Status: **done** · Module dir: `profiles/` · Depends on: workspace, agents, confighub, host
· Date: 2026-12-11

## 1. Intent

cairn is generic (D6): one person's projects, keys and tools are a profile, not the product. A
new user needs two things to start without risk (D7): a working example close to their own
setup, and a reversible path from the hand-made tmux setup they already rely on. This module
ships both, and a test that keeps the examples loading as the config schema changes.

## 2. Goals

1. Three example profiles a user copies and edits: `minimal`, `solo-ai` (one developer with AI
   agents), `tmux-heavy` (many projects, three AI tools, popups on Alt keys). The existing
   host example `arch-nvidia-laptop` stays.
2. Every example loads with the real loaders (config layers, projects, agent profiles, hub)
   and `cairn plan` runs on it against a temp HOME without errors. A test enforces this.
3. `docs/guide/migration.md`: step by step from a hand-made tmux setup to cairn. Every step is
   reversible, has a verification command, and is marked when it touches live state.
4. The guide names only commands that exist (checked with `cairn <cmd> --help`).

## 3. Non-goals and anti-goals

- Non-goal: a profile installer command. Copying files is the whole install (§4).
- Non-goal: new config keys. Where the guide meets a gap, it says so (§7).
- Anti-goal: a real person's setup in the repository: no names, hosts, e-mail addresses,
  tokens or home paths. Project roots are `~/projects/<name>` (principle 13).
- Anti-goal: a migration step that changes the user's tmux server, dotfiles or AI tool files
  without a dry run first and a named way back.

## 4. What an example profile is

A directory that mirrors the part of `~/.config/cairn/` it sets. Copying it there is the
install; every file is optional.

| Path in the example | Read by | Layer |
|---|---|---|
| `cairn.toml` | `config.Load` | user |
| `profiles/<name>.toml` | `config.Load` when `profile = "<name>"` or `CAIRN_PROFILE` | profile |
| `projects/<id>.toml` | `workspace.Load` | projects |
| `agents/profiles.toml` | `profile.Load` | agent profiles |
| `hub/hub.toml`, `hub/context/*.md` | `confighub.Load` | user hub |
| `tmux.conf.example` | nobody; lines to copy into your own `tmux.conf` | — |

Install without overwriting anything: `cp -rn profiles/examples/<name>/. ~/.config/cairn/`.
Try first in a throwaway config: `XDG_CONFIG_HOME=$(mktemp -d) …` then `cairn plan`.

## 5. The examples

| Example | Shows |
|---|---|
| `minimal` | one project file, one window; nothing else |
| `solo-ai` | `tasks.default_isolation = "worktree"`, `pr_tool = "gh"`, `agents.max_running = 3`; two projects with service panes and `default_profile`; agent profiles `careful`/`fast`; a hub with one context file and the knowledge MCP server |
| `tmux-heavy` | five projects (one `paused`), a machine profile layer (`laptop`/`desktop` set `agents.max_running`), agent profiles `deep`/`quick`, hub for claude, codex and agy, and `tmux.conf.example` mapping each Alt-key popup to its cairn command |
| `arch-nvidia-laptop` | host sleep settings only (existing) |

`tmux-heavy` is modelled on a real hand-made setup (Alt-key popups for a project switcher,
project notes, one tmux session per AI tool and project, a cross-tool session picker, a usage
report in the status line, tmux-resurrect with per-tool restore scripts, vim-tmux-navigator).
Only the shape is kept; every name and path is generic.

## 6. Test

`profiles/examples_test.go` (package `profiles_test`, runs under plain `go test ./...`). Per
example directory, in a fresh temp HOME with every `XDG_*` and `TMUX_TMPDIR` below it, `TMUX`
unset and `CAIRN_TMUX_SOCKET` a private name:

1. copy the example into `$XDG_CONFIG_HOME/cairn`; create each project root (roots must start
   with `~/`);
2. `config.Load` + `Validate`, `workspace.Load`, `profile.Load` return no error; every
   `default_profile` names a defined profile;
3. in process: `cairn config validate` (also loads the hub), `cairn agents profile ls`,
   `cairn plan --json` with no load errors, no destructive op and one `create-session` per
   active project (skipped only when tmux is not installed);
4. the private server is killed in cleanup.

For `tmux-heavy`, `agents.max_running` must be 2 and come from the `profile` layer (laptop).
A second test scans `examples/` for home paths, e-mail addresses and token prefixes. A third
parses every `cairn …` command in each `tmux.conf.example` and checks it against the real
command tree: subcommand, flags, argument count and `--screen` values.

## 7. Gaps the guide documents instead of hiding

- `cairn init` exists only as `cairn init --host` (host values). Workspace onboarding is
  `cairn capture`/`adopt` or `cairn project add`; the hub starts with `cairn config init`.
- There is no single `cairn uninstall`. Rollback is per part: `tmux service uninstall`,
  `host uninstall`, `adopt --release`, `config rm`/`release`, `undo`, then removing cairn's
  XDG directories.
- No per-project note command (the old Alt-n): the closest is the Knowledge screen.
- No quota view (the old usage popup showed limits): `agents usage` shows tokens and cost.
- Agent conversations live in windows of their own in the project's session (`✻ <name>`), not in one session per tool.
  Sessions such as `claude-<project>` are not adopted (adopt records a busy pane as a plain
  shell); their conversations come in through `cairn agents import`, and the user closes the
  old session when done.

## 8. Milestones

- P1 spec and plan · P2 examples and their test · P3 migration guide · P4 `program.md` row 7.
