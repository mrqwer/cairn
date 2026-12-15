# Migration guide: from a hand-made tmux setup to cairn

For a setup like this: one long-lived tmux server, a session per project (and maybe one per AI
tool and project), popups on Alt keys that call your own scripts, tmux-resurrect/continuum for
restore, and Claude Code, Codex or agy configured by hand.

Rules for every step:

- Do the steps in order, one at a time. Stop after any step; what is done keeps working.
- Each step has a **Check** (run it, compare) and an **Undo** (run it to go back).
- **live** marks a step that changes your running tmux server, systemd, an AI tool's files or a
  system file. Everything else only writes cairn's own files below `~/.config/cairn`,
  `~/.local/state/cairn` and `~/.local/share/cairn`.
- cairn never edits your `~/.tmux.conf` or dotfiles. Lines you add there are yours to remove.

## 0. Before you start

```
cp ~/.tmux.conf ~/.tmux.conf.before-cairn
tmux ls > ~/tmux-sessions.before-cairn
```

**Check:** `tmux ls | wc -l` equals `wc -l < ~/tmux-sessions.before-cairn`. Repeat this check
after every step: no step below creates or kills a session on your server unless it says so.
One exception: from the first login after step 4 on, expect the count **+1** (the `cairn-base`
session the service adds).

## 1. Install

```
git clone <cairn repository> ~/src/cairn && cd ~/src/cairn
go build -o ~/.local/bin/cairn ./cmd/cairn      # or: just build && just install (to /usr/local/bin, sudo)
```

**Check:** `cairn --version`, then `cairn doctor` (read-only; a missing optional part is a `warn`
or `skip`, not an error).
**Undo:** `rm ~/.local/bin/cairn`.

## 2. First configuration

cairn works with no config file at all. Two optional starts:

- **Host values** (only if you will use the host module, step 8): `cairn system init --host` writes
  `~/.config/cairn/cairn.toml` with the detected hibernation swap. It never overwrites an existing
  file and applies nothing.
- **Settings from an example profile** (`profiles/examples/` in the repository). Try the whole
  example in a throwaway config, then copy only its `cairn.toml`, without overwriting:

  ```
  TRY=$(mktemp -d); mkdir -p $TRY/cairn && cp -r profiles/examples/solo-ai/. $TRY/cairn/
  XDG_CONFIG_HOME=$TRY cairn config validate
  XDG_CONFIG_HOME=$TRY cairn --socket try plan
  mkdir -p ~/.config/cairn && cp -n profiles/examples/solo-ai/cairn.toml ~/.config/cairn/cairn.toml
  ```

  Do not copy the example's `projects/`: step 3 creates your projects from your live sessions,
  and an example project would show up in `cairn sync --plan` and `cairn project ls`. If `init --host`
  already wrote a `cairn.toml`, `cp -n` keeps it: merge the example's lines by hand.

**Check:** `cairn config validate` prints `configuration ok`; `cairn config explain` lists every
key and the layer that set it.
**Undo:** delete the files you copied, or `rm -r ~/.config/cairn` (nothing else exists yet).

## 3. Adopt your sessions, one at a time (live: tmux user options only)

```
cairn project import --list                 # live sessions cairn does not manage
cairn project import api --dry-run            # the project config and the markers it would set
cairn project import api                      # writes projects/api.toml, sets @cairn_* options on the session
cairn sync api --plan                       # must print: nothing to do
```

`project import` keeps every program running; nothing is renamed, moved, resized or restarted. It only
sets cairn's `@cairn_*` user options on the session, its windows and panes. Pass `--root DIR`
when the guess (the directory most panes are in) is wrong, `--id` for another project id.
A busy pane (an editor, a server) is recorded as a plain shell: after adopting, set its `run`
and `role` with `cairn project edit api`, then `cairn sync api --plan` shows the difference.

Do one session, live with it for a while, then the next. Sessions that exist only to hold one AI
tool (`claude-api`, `codex-api`): do not adopt them; import their conversations instead (step 6).

**Check:** `cairn sync <id> --plan` prints `nothing to do`; `cairn project ls` shows the project
`running`; `tmux ls | wc -l` is unchanged.
**Undo:** `cairn project import --release <id>` (removes the markers; programs untouched), then
`cairn undo` (removes the saved config; `cairn history` shows which event it reverts).

## 4. The tmux service (live: systemd --user units)

So the server survives logout and your projects come back after a reboot (`cairn sync` rebuilds
the sessions from config; it never replays old processes):

```
cairn system tmux service install           # your default server; or --socket NAME for a separate one
cairn system tmux service status
```

`install` writes and enables `cairn-tmux.service` and `cairn-up.service` in your user systemd;
nothing starts until the next login. Then the unit adds one empty session, `cairn-base`, to the
server (starting the server with your own `tmux.conf` if none runs) and `cairn sync` creates the
sessions of active projects that are not running; running ones are left alone. On the default
socket the unit never runs `kill-server`, but if it started the server itself, stopping the unit
or logging out ends that server.

Install it from your desktop session: the units then start after `graphical-session.target`, and
the display variables (`WAYLAND_DISPLAY`, `DISPLAY`, ...) are copied into the tmux server, so the
clipboard works in its panes (see the workspace guide). Units installed by an older cairn are
fixed by running `cairn system tmux service install --yes` again. Installed that way, the units start only with a desktop login: a login over SSH or a text console does not restore the workspaces, and re-running install from such a login switches them back to `default.target`.

**Check:** `cairn system tmux service status`; after the next login `tmux ls` shows `cairn-base`,
`cairn sync --plan` prints `nothing to do` and `cairn doctor workspace` is all `ok`.
**Undo:** `cairn system tmux service uninstall` (disables the units and removes exactly the files cairn
recorded), then `tmux kill-session -t cairn-base` if you do not want the holder session.

### The web UI as a service (optional)

To work from the browser, keep `cairn web` running beside the tmux service:

```
cairn web service install     # cairn-web.service on 127.0.0.1:7878 (ui.web.port), started now
cairn web --url               # open this once; the token is kept across restarts
```

**Check:** `cairn web service status` shows it `active`; the page lists your projects.
**Undo:** `cairn web service uninstall` (stops it and removes exactly its unit file; on macOS its launch agent, unloaded with `launchctl bootout`).

## 5. AI tool settings: CLAUDE.md, AGENTS.md, MCP (no tool file written)

```
cairn config init                    # empty hub in ~/.config/cairn/hub/
cairn config adopt                   # what each tool has, with a verdict per item
cairn config adopt --show claude:mcp.github     # one item, redacted
cairn config adopt                   # on a terminal: accept item by item
cairn config diff                    # must be empty for every adopted item
```

`adopt` copies items into the hub and records their bytes as cairn's; it opens no tool file for
writing. An MCP server that uses env references (`${VAR}`) is not adopted: declare it in
`hub.toml` by hand (see the [config hub guide](config.md#secrets)). Only later, when you change
the hub, does `cairn config apply` write (**live**: it shows the plan and asks first).

**Check:** `cairn config status` shows adopted items `in-sync`; `cairn config diff` is empty.
**Undo:** `cairn undo` (reverts the adopt event; the tool files were never changed).

## 6. Your AI conversations: agent import (records only)

```
cairn agent doctor                  # which tools are installed and indexable
cairn agent import --tool claude --dry-run
cairn agent import --tool claude
cairn agent import --tool codex --dry-run && cairn agent import --tool codex
cairn agent import --tool agy --dry-run && cairn agent import --tool agy
cairn agent find <words>            # search them; open one with: cairn agent open <id>
```

`import` creates cairn records only, never touches transcripts or project files, and is safe to
run again. From v3 the terminal UI and `cairn web` also run it in the background, so transcripts you
have not imported yet are adopted the first time you open them; those outside your project roots
appear collapsed under `~ other repos (n)` after your projects. A conversation whose directory lies inside a project root belongs to that project;
`cairn agent open <id>` opens it in a window of its own (`✻ <name>`) in that project's session. When a per-tool session
(`claude-api`) has nothing left you need, close it yourself.

Project files made before conversations had windows of their own keep an `agents` window; move its
conversations out with `cairn agent migrate-windows` (running tools keep running; see
`docs/guide/agents.md`).

**Check:** `cairn agent ls` lists the imported conversations as `stopped`.
**Undo:** `cairn agent rm <id>` per conversation (undoable; it touches only cairn's record, never the
transcript; never pass `--native`, which deletes the tool's own data).

## 7. Replace popups and scripts, one key at a time (live: your tmux.conf)

For each key: add the new line to `~/.tmux.conf`, `tmux source-file ~/.tmux.conf`, use it for a
while. Your old script stays on disk until you no longer want it.

| Old (hand-made) | cairn | Line for `~/.tmux.conf` |
|---|---|---|
| Alt-p: fzf project switcher script | the picker: home in filter mode, type, `Enter` switches | `bind -n M-p display-popup -E -w 90% -h 85% -d "#{pane_current_path}" "cairn ui --pick --popup"` |
| Alt-n: open the project's note | Knowledge screen; inside Neovim, `:Cairn note` opens the note anchored to the current file (see `docs/guide/nvim.md`) | `bind -n M-n display-popup -E -w 85% -h 85% -d "#{pane_current_path}" "cairn ui --screen knowledge"` |
| Alt-u / Alt-c / Alt-i: a session per AI tool and project, a tab per conversation | a new conversation in a window of its own (`✻ <name>`) in this project's session; the tool starts at once and the client switches to it | `bind -n M-u run-shell -b -c "#{pane_current_path}" "cairn agent new claude --client '#{client_name}' >/dev/null"` (same with `codex` on M-c, `agy` on M-i: the tool is `agy` in cairn, not `antigravity`) |
| Neovim `<leader>tu` / `<leader>tc` / `<leader>ti`: a new conversation from the editor | `:Cairn agent claude` (`codex`, `agy`) from Neovim's directory, same result as Alt-u | in your Neovim config: `vim.keymap.set("n", "<leader>tu", "<cmd>Cairn agent claude<cr>")` (see `docs/guide/nvim.md`) |
| Alt-f: cross-tool session picker script | Tasks screen, Conversations tab (`/` filters, `R` resumes); or `cairn agent find` | `bind -n M-f display-popup -E -w 90% -h 85% "cairn ui --screen tasks"` |
| Alt-q: usage report script | `cairn account usage --popup`: plan limits of every account of every tool, from a cache (instant), `r` refreshes | `bind-key -n M-q display-popup -E -w 84 -h 80% "cairn account usage --popup"` |
| status-right usage script | who is waiting or working, beside the script (keep it) | `set -g status-right "#(cairn status --tmux)   #(ai_usage_report.py --tmux-right '#{session_name}') "` (your line with the badge prepended) |
| (none) | the whole terminal UI | the line `cairn ui --tmux-binding` prints |
| Alt-g lazygit, Alt-t scratch shell, Alt-l pane to lnav, C-g pane history search, vim-tmux-navigator | no cairn equivalent | keep as they are |

In the `|` row of Alt-q, write a plain `|` in your tmux.conf (it is escaped here for the table).
`profiles/examples/tmux-heavy/tmux.conf.example` holds all these lines in one file.

tmux-resurrect and tmux-continuum stay until step 9.

**Check:** press the key; `tmux list-keys -n | grep M-p` shows the new binding.
**Undo:** delete the line (or `cp ~/.tmux.conf.before-cairn ~/.tmux.conf`), then
`tmux source-file ~/.tmux.conf`; a key you unbound stays unbound until you restart tmux or
re-add your old line.

## 8. Host module, optional (live: system files through sudo)

Sleep and hibernate settings, disk limits and cleanup, backups and WIP snapshots of uncommitted
work, all as files cairn marks as its own. Opt-in: nothing happens until you apply. Settings
and examples: `docs/guide/host.md`.

```
cairn host plan                      # every file it would write, user-level and needs-root
cairn host apply                     # asks, then runs the root part through sudo once
```

`disk-clean`, `disk-watch`, `backup run` and `backup verify` print their plan first; add `--run`
to act now (the timers pass it themselves):

```
cairn host disk-clean                # what the cache, container and trash cleanup would free
cairn host disk-watch                # free space on each real filesystem
cairn host backup init <name>        # after adding a [[host.backup.target]]: password and repository
cairn host backup run                # what each target would back up
cairn host backup verify             # the check and sample restore that would run
cairn wip ls                       # WIP snapshots of the current repository
cairn wip restore <id>               # a snapshot into a new branch
```

If you had a hand-made backup timer or cron job, keep it until `cairn doctor host` shows a
successful backup and verification for the target that replaces it, then remove yours.

**Check:** `cairn doctor host`.
**Undo:** `cairn host uninstall` (removes everything it manages and restores what it replaced;
`refs/wip/*`, backup repositories and mirrors stay).

## 9. Retire tmux-resurrect and tmux-continuum, last (live: your tmux.conf and scripts)

Only after one reboot restored everything through step 4. Two restore systems on one server
fight each other. Back up first, outside anything you might delete later:

```
B=~/.local/share/cairn/migration-backup; mkdir -p $B
cp ~/.tmux.conf $B/tmux.conf
cp -r ~/.tmux/resurrect $B/ 2>/dev/null       # resurrect's saved snapshots, if any
cp <each save/restore script your tmux.conf names> $B/
```

Then in `~/.tmux.conf`: `set -g @continuum-restore 'off'`, remove the `tmux-resurrect` and
`tmux-continuum` `@plugin` lines, the `@resurrect-*`/`@continuum-*` options and any hook or key
that runs a save script; `tmux source-file ~/.tmux.conf`. Delete the scripts only when you no
longer want them (they are in the backup).

**Check:** reboot (or log out and in); `tmux ls` shows your projects and `cairn-base`,
`cairn sync --plan` prints `nothing to do`, `cairn doctor workspace` is all `ok`.
**Undo:** `cp $B/tmux.conf ~/.tmux.conf`, copy the scripts back from `$B`, then
`tmux source-file ~/.tmux.conf`. Note that the full uninstall below removes
`~/.local/share/cairn`: move `$B` elsewhere first if you still want it.

## 10. Roll back or uninstall

In reverse order of what you did; each line is optional:

```
# 9: the Undo of step 9 (restore tmux.conf and scripts from the backup)
# 8: cairn host uninstall
# 7: cp ~/.tmux.conf.before-cairn ~/.tmux.conf && tmux source-file ~/.tmux.conf
# 5: cairn config rm <item> for items cairn wrote; cairn config release <item> to keep the bytes
# 4: cairn web service uninstall; cairn system tmux service uninstall
# 3: cairn project import --release <id> for each project (sessions keep running)
#    cairn system tmux hooks off   (the runtime hooks cairn sync set at index 77)
rm -r ~/.config/cairn ~/.local/state/cairn ~/.local/share/cairn ~/.cache/cairn
rm ~/.local/bin/cairn
```

Run the module commands before deleting the directories: they read what to remove from
cairn's state. There is no single `cairn uninstall` command yet.

**Check:** `tmux ls` matches `~/tmux-sessions.before-cairn` (minus sessions you closed
yourself); `systemctl --user list-unit-files 'cairn-*'` lists nothing; `cairn` is not found.

## New verbs

cairn's commands were renamed to a few daily verbs and singular nouns. Every old spelling still
works as a hidden alias; run from a terminal it prints one line on stderr naming the new one
(scripts, tmux bindings, hooks and `--json` output get no note). Update your scripts at your pace.

| Old | New |
|---|---|
| `cairn up`, `cairn apply` | `cairn sync` |
| `cairn plan` | `cairn sync --plan` |
| `cairn adopt <session>` | `cairn project import <session>` |
| `cairn capture <session>` (`--list`) | `cairn project import <session> --print` (`cairn project import --list`) |
| `cairn capture <project> --write` | `cairn project import <project> --keep` |
| `cairn agents …`, `agents jump`, `agents resume` | `cairn agent …`, `agent open` |
| `cairn accounts …` | `cairn account …` |
| `cairn knowledge …`, `cairn kb …` | `cairn note …` |
| `cairn project resume` | `cairn project unarchive` |
| `cairn wip list` | `cairn wip ls` |
| `cairn event`, `nvim`, `tmux`, `init` | `cairn system event`, `system nvim`, `system tmux`, `system init` |
| `cairn version` | `cairn --version` |

`cairn --help` shows only the daily set (open, ui, web, status, undo, doctor, agent, account);
`cairn agent --help` its eight daily verbs, `cairn agent more` the rest, and
`cairn system --help` every other command.
