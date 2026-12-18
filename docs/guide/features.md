# What cairn does, feature by feature

cairn is one binary that finds every claude and codex (and agy) conversation on your machine, shows
which ones need you, and lets you resume, approve, reply and move them between accounts from a
terminal UI, a browser or a phone. This page is the map: per area, what it is, why you would use it,
the commands, and what it does not do. Each area links to its detailed guide.

Two rules hold everywhere and are worth knowing first:

- **Every action is a `cairn` command.** A key in the terminal UI, a button in the browser and a tap
  on the phone all run the same argv, and the screen shows it before it runs. Anything you can click
  you can also type or script.
- **Your data stays plain files.** No database and no server of cairn's own: records are append-only
  JSONL, projects are TOML, the tools' transcripts are read and never changed.

## History and search

**What.** cairn reads the transcripts claude, codex and agy already keep on disk, titles them, groups
them by repository (the git root of the directory they ran in) and keeps them searchable. Nothing to
set up: the first `cairn` imports them in the background.

**Why.** Hundreds of conversations across repositories are hard to find again with each tool's own
`--resume` list. Here `Enter` resumes any of them in the right directory.

```
cairn                          # home: Needs you, Working, then one row per repo
cairn find login cookie        # conversations and notes; every word must match
cairn agent find login --since 7d --project api
cairn agent show "fix login"   # the last lines of its transcript (redacted)
```

**Limits.** cairn reads the tools' file formats, which can change between tool versions; the adapter
per tool says how, and `cairn doctor` checks it. Tags, names and archive marks are cairn's own records;
the transcripts are never edited. Guide: [agents.md](agents.md#finding-and-importing-conversations).

## Needs you and approvals

**What.** One list, across tools and accounts, of the conversations waiting for you: permission prompts
first (with the command the tool wants to run), then questions, then turns that ended since you last
looked. You can approve once, deny or reply without opening the pane.

**Why.** With several agents running you otherwise poll tmux windows to see which one is stuck on a
prompt.

```
cairn status                                  # who waits, who works
cairn agent approve fix-login                 # shows the prompt and the two answering commands
cairn agent approve fix-login --prompt <token>
cairn agent send fix-login -- 'use the second approach'
```

In the TUI: `y` approve, `!` deny (both confirm with `Y`), `R` reply, `g i` jumps to the first row.

**Limits.** An approval is bound to the exact prompt on screen: if it changed, nothing is sent (exit 3,
"prompt changed — open it"). There is no "always allow" and no auto-approve. Approving works for
claude conversations cairn started (its hooks report the pending call); codex prompts can be shown and
denied, approve is off by default; agy has none. Guide: [agents.md](agents.md#approvals).

## Accounts and limits

**What.** Several logged-in accounts per tool (claude, codex). Each conversation runs on one; one
command continues the same conversation on another account, in the same pane. A usage view shows every
account's 5-hour and weekly windows.

**Why.** When one plan hits its limit mid-task, you keep the conversation and its context instead of
starting over.

```
cairn account add claude work                 # makes the account, then runs the tool's login
cairn account usage                           # limits per account, from a cache
cairn agent switch "fix login" --account work # or --account auto: the one with most headroom
```

In the TUI: `a` on a conversation. `cairn settings agents.auto_switch true` moves a conversation by
itself when the tool prints its limit message (off by default).

**Limits.** Accounts share settings and history through links; only the login is private. Login files
are never copied or printed. Moving work between paid logins of one vendor may be against its terms;
read them before turning on auto-switch. Guide: [agents.md](agents.md#accounts).

## Tasks and worktrees

**What.** A task is a branch, optionally its own git worktree, and a window with an agent in it. cairn
shows the diff, then merges, opens a pull request or abandons it, and never removes uncommitted or
unpushed work silently.

**Why.** Several agents can work on one repository without stepping on each other's files.

```
cairn task new "Fix login" --worktree         # branch task/fix-login + worktree + agent window
cairn task review fix-login                   # the diff (tasks.diff_viewer, default git diff)
cairn task finish fix-login --merge           # or --pr (gh or glab), or --abandon
```

**Limits.** Merge, push and pull request cannot be undone and ask first. `--pr` needs
`tasks.pr_tool = "gh"` or `"glab"`. Guide: [agents.md](agents.md#tasks).

## Project board: tasks and notes

**What.** Per project, a short task list (todo, doing, done, each with its dates and an optional
conversation) and one Markdown notes file. The project's preview in the terminal UI and its Board tab
in the browser show what is in progress, what is next, the last five done and the notes.

**Why.** "Where was I on this project, what is left, where do things live" in one place, next to the
project's conversations, without another tool.

```
cairn todo add "write the docs"      # the project of the current directory
cairn todo start 3 && cairn todo done 3
cairn todo ls --all                  # outside a project: every board
cairn note --append "- pool size is 20"
cairn note                           # the notes in $EDITOR
```

**Limits.** One-line titles up to 200 characters; notes up to 256 KiB (the browser edits up to 48 KiB).
No due dates, assignees or sync between machines: the files are plain JSON and Markdown under cairn's
state directory. Guide: [board.md](board.md).

## Declared projects and sync

**What.** Optional: a project is one TOML file (`~/.config/cairn/projects/<id>.toml`) with its root,
directories, tmux windows and defaults. `cairn sync` makes tmux match; agent conversations get windows
of their own that come back too.

**Why.** After a reboot or a tmux crash, one command brings every window and agent back, in the right
directories, without replaying old processes.

```
cairn project add api --root ~/code/api --template dev
cairn sync                                    # --plan shows what would change first
cairn open api
cairn project import work                     # adopt a live tmux session as it is
```

**Limits.** Needs tmux 3.2 or newer. `sync` never kills anything unless you pass `--prune`. Running
on login is `cairn system tmux service install` (systemd units on Linux, launch agents on macOS).
Guide: [workspace.md](workspace.md).

## The terminal UI

**What.** `cairn` (or `cairn ui`) on a terminal: home with Needs you and Working, then projects and
their conversations, plus screens for tasks, history, doctor, settings and more. `:` opens a palette of
every action with its command; `?` shows what each key runs.

**Why.** The daily loop (find, resume, approve, switch account) without leaving the keyboard, also over
`ssh host cairn`.

```
cairn                          # Enter resumes · / filter · y approve · a account · n u new claude
cairn ui --tmux-binding        # prints the tmux.conf lines for a popup (cairn never edits it)
cairn status --tmux            # "● 2 ◐ 3" for your tmux status line
```

**Limits.** Needs 80×24. Reading works without tmux; opening windows needs it. Guide: [ui.md](ui.md).

## cairn web

**What.** The same home in a browser, live: Needs you cards, conversations, projects, accounts with
their limits, history, the harness (what each tool is set up with). A **Commands** panel shows the
exact `cairn …` argv of every action, then its output and exit status.

**Why.** A bigger view of many agents, and the base for the phone.

```
cairn web                       # serves 127.0.0.1 and opens the browser
cairn web service install       # keep it running (systemd user unit, or a launch agent on macOS)
cairn web --url                 # the URL with the login token
cairn web --read-only           # look, never act
```

**Limits.** It listens on loopback only. Commands that need a terminal (an editor, a login) open in
your tmux client instead, or print what to run. Trust, `--force`, `sudo` and `--prune` are never run
from the browser. Guide: [web.md](web.md).

## The phone

**What.** cairn web, reached from your phone over Tailscale and signed in with a one-time pairing code.
On a narrow screen it becomes a one-column app with a bottom bar (Home with the Needs you count,
Conversations, More).

**Why.** Answer a prompt, read what an agent did and give it the next instruction while away from the
desk, without opening anything to the internet.

- **Tailscale and pairing.** `cairn web phone` runs `tailscale serve` to the web port, sets
  `ui.web.origin`, restarts the web service and prints an `https://<machine>.<tailnet>.ts.net` address
  and a code (6 digits, one use, 5 minutes, 5 tries). `cairn web pair` prints a new code;
  `cairn web phone --off` undoes it.
- **Chat with full history.** A conversation's chat shows its whole transcript: your prompts on the
  right, replies on the left, each tool call folded into one row. Scrolling up loads older messages;
  new ones arrive live.
- **Sending prompts.** The composer pastes a prompt, several lines too, into the conversation's pane
  (`cairn agent send --stdin`), also while the agent works. Ctrl/Cmd-Enter sends.
- **Screen tab with keys.** The last 60 lines of the live pane, refreshed about once a second, with
  keys 1-9, Enter, Escape, Up, Down, Tab, Shift-Tab and Ctrl-C (`cairn agent keys`), for a menu the
  chat cannot answer.
- **Changes review.** Per project, what its work trees changed: status, then each file's diff.
  **Reply about this** on a diff line sends it to a conversation as a prompt.
- **Installable app.** "Add to Home Screen" gives an icon that opens full screen and reopens the last
  screen. The service worker caches nothing.
- **Notifications.** With `notify.url` set and `cairn agent watch` running, a push arrives when a
  conversation waits, finishes or fails; tapping it opens that conversation's chat.

```
cairn web service install
cairn web phone                 # tailscale serve + origin + restart + pairing code
cairn web pair                  # a new code
```

**Limits, and why a prompt may not send.** Send is refused, with the reason, when:

- the conversation has no live pane (it is not running in a tmux pane cairn knows): the button becomes
  **Resume**; resume it first;
- a permission prompt is on screen: answer it first;
- a menu or picker is on screen, or the tool's input box is not visible ("no prompt box"): open the
  **Screen** tab, close the menu (Escape) or pick an option, then send;
- the server runs `--read-only`, or the tool is agy (no approval table, so no send).

A prompt can be at most 32 KiB (about 10 000 characters in Cyrillic). On an iPhone, add the page to
the Home Screen *before* pairing and enter the code inside the app: the icon does not share Safari's
cookies. A sleeping laptop cannot answer. Changes needs git 2.36 or newer to list worktrees.
Guides: [phone.md](phone.md), [web.md](web.md#on-a-phone), and for a Mac [macos.md](macos.md).

## Notifications and watch

**What.** `cairn agent watch` turns state changes (waiting, done, failed) into desktop notifications
(`notify-send` on Linux; `terminal-notifier` or `osascript` on macOS) and, with `notify.url`, a push
to an ntfy topic or any webhook.

**Why.** You learn that an agent needs you without watching it.

```
cairn settings notify.url https://ntfy.sh/<topic>
cairn agent watch                 # runs until Ctrl-C
cairn agent watch install         # Linux: a systemd user unit that starts at login
cairn agent open                  # jump to the conversation waiting longest
```

**Limits.** Transitions only, de-duplicated and rate-limited (`agents.notify.min_interval`,
`agents.notify.max_per_minute`). A push holds labels only (conversation, state, project), never the
transcript or a command. A topic URL is a secret. `watch install` is systemd only: on macOS run
`cairn agent watch` in a tmux window. Guide: [agents.md](agents.md#notifications-and-jump).

## Modules

**What.** Optional parts, off until turned on or detected: `host` (sleep, disk, backups, WIP
snapshots), `notes` (DevLog notes), `hub` (one config rendered into each tool), `knowledge`
(notes anchored to code), `servers`, `nvim`.

**Why.** The core stays small; you add a layer only when you want it.

```
cairn doctor --all                       # which modules are on, and why
cairn settings modules.knowledge true
```

**Limits.** `host` is Linux only. Guides: [modules.md](modules.md), [config.md](config.md),
[knowledge.md](knowledge.md).

## Neovim

**What.** A plugin: pick projects, tasks and conversations, start an agent from Neovim's directory,
open the note anchored to the code you are reading, show the task and branch in the statusline.

```
cairn system nvim install        # writes the plugin to ~/.local/share/cairn/nvim, prints the line to add
cairn doctor nvim
```

**Limits.** Neovim 0.10 or newer; no keymaps are set for you. Guide: [nvim.md](nvim.md).

## VPS and host

**What.** cairn runs the same on a server: read over `ssh host cairn`, keep agents in tmux there, and
with the `host` module keep the disk from filling, back up chosen directories and snapshot uncommitted
work.

```
ssh my-vps cairn                 # the TUI over ssh
cairn host plan                  # what host apply would change
cairn host apply                 # asks, then runs the root part through sudo once
```

**Limits.** The host module is Linux and systemd only; every job prints its plan and acts only with
`--run`. Guide: [host.md](host.md).

## Doctor, system and demo

**What.** `cairn doctor` says what is wrong and how to fix it; `cairn doctor secrets` finds API keys
that leaked into transcripts (masked); `cairn system demo` opens a throw-away cairn with 150 made-up
conversations on its own tmux server.

```
cairn doctor                     # problems only; --all every check; exit 2 on a critical one
cairn agent doctor               # each tool's flags against its adapter
cairn doctor secrets             # read-only; exit 1 when a secret is found
cairn system demo                # leaving removes it
```

Guide: [commands.md](commands.md#cairn-doctor).

## Safety model

- **Every web action is a shown CLI argv.** The page has no logic of its own for an action: it runs
  the `cairn` binary with the argv it previewed, and only that. Copy a line from the Commands panel
  and it does the same in a terminal.
- **Checked requests.** Loopback only by default; a token per launch (or the kept one); every write
  checks Host, Origin, Sec-Fetch-Site and a CSRF field; `--read-only` refuses every action. Over
  Tailscale only `ui.web.origin` is added, and a phone signs in with the pairing code.
- **Plain files and undo.** Config changes are history events: `cairn history` lists them,
  `cairn undo` reverts the latest. Transcripts are never changed or removed, except by
  `cairn agent rm --purge`, which moves them to cairn's trash.
- **Redaction.** Transcripts, diffs, history and job output pass a redactor before they are shown;
  an approval whose command holds a masked value is refused.
- **What it does not protect against:** programs running as you can run `cairn` themselves.

More: [ui.md](ui.md#security-in-short), [SECURITY.md](../../SECURITY.md).

## For developers

**Architecture.**

- One static Go binary (`cmd/cairn`); every command is a cobra command in `internal/cli`.
- Each AI tool is described by an adapter, a TOML file: `internal/agents/adapter/builtin/{claude,codex,agy}.toml`
  (binary, commands, capabilities, history, hooks, approval and account tables). Your own or an
  override goes in `~/.config/cairn/tools/<name>.toml`.
- The history readers only read the tools' transcripts; cairn's own records are append-only files
  under `~/.local/state/cairn`.
- The web is the CLI: `internal/web` serves the page and runs the `cairn` binary with the previewed
  argv; the app is ES modules in `internal/web/static/` with one file per screen.
- tmux is the process layer: agents run in tmux panes; approve, send and keys are tmux key presses
  checked against a capture of the pane.

**Build and test.** You need Go (the version in `go.mod`) and tmux 3.2 or newer.

```
go build ./...
go vet ./...
go test -p 4 ./...                         # unit tests
go test -p 4 -tags e2e ./internal/e2e/     # end-to-end, real tmux on private sockets
golangci-lint run
```

Tests get a temporary `HOME` and their own tmux socket; AI tools are stand-ins
(`internal/agents/testtool`). Run them outside tmux, or unset `TMUX`, `TMUX_PANE`,
`CLAUDE_CONFIG_DIR` and `CODEX_HOME` first. CI runs both suites on Linux and macOS.

**Adding an adapter.** Copy `internal/agents/adapter/builtin/codex.toml` to
`~/.config/cairn/tools/<name>.toml`, adjust the binary, commands and capabilities, and run
`cairn doctor agents` (it checks every flag the adapter uses against the tool's `--help`). Send it as a
built-in once it works. Adding a web screen: [web.md](web.md#adding-a-screen-developers). More in
[CONTRIBUTING.md](../../CONTRIBUTING.md).
