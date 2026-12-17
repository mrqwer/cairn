# Agents guide

## Quickstart

1. Check the tools: `cairn agent doctor` (a tool that is not installed is a skip, not a failure).
2. Optionally define profiles in `~/.config/cairn/agents/profiles.toml` and pick a project default:
   `cairn agent profile default careful --project api`.
3. Start a conversation: `cairn agent new claude --project api --name "fix login" [--profile careful]`.
4. Open it: `cairn open api` (the tool starts on first attach), or later `cairn agent open "fix login"`.
5. See who needs you: `cairn agent ls`, `cairn status` (`!` marks a conversation with risky flags).
6. Work in a task: `cairn task new "Fix login" --worktree`, then `cairn task review fix-login`.
7. Finish it: `cairn task finish fix-login --merge` (or `--pr`, `--abandon`), then
   `cairn task record fix-login --edit` (the record is a note, see the [knowledge guide](knowledge.md)).
8. Find old work: `cairn agent import`, then `cairn agent find login retry`.
9. See what it cost: `cairn agent usage --by project` (estimates; needs the optional `ccusage`), and
   how much of your plan is left: `cairn agent quota`.
10. Get told when an agent needs you: `cairn agent watch` (or `cairn agent watch install` once), then
    `cairn agent open` to go to it.
11. Run on several logged-in accounts: `cairn account add claude work`, then
    `cairn agent switch "fix login" --account work` when one hits its limit (see [Accounts](#accounts)).
12. Check that no API key leaked into a transcript: `cairn doctor secrets` (read-only; each key shown
    masked, see [commands](commands.md#cairn-doctor-secrets)).

Tools are described by adapters (`claude`, `codex`, `agy` built in; your own or overrides in
`~/.config/cairn/tools/<name>.toml`). Records are an append-only file,
`~/.local/state/cairn/agents/conversations.jsonl` (no database); the last line per id wins.

## Conversations in panes

```
cairn agent new claude --project api --name "fix login"
cairn agent ls
cairn agent open "fix login"
```

Each conversation gets a window of its own in the project's session, after the configured windows,
named `✻ <name>` (an unnamed one `✻ <tool>-<id suffix>`; `cairn agent name` renames the window too).
`new`, `resume` of a conversation without a pane, and `fork` add one; `switch` keeps it. The binding is
kept in the project file (a `[[windows]]` table with key `agent-<id>` and one agent pane), so after a
reboot `cairn sync` recreates one window per conversation that was open (not archived), and the tool
resumes on the first attach. `archive`, `rm`, and `x`/`a` in the pane's menu close the window (refused
while the tool runs, as before). A conversation of a task still goes to the task's window.

`sync --plan` and `sync` treat these windows as the agents layer's and never prune one. One still open after
its binding went (an undone `new`) shows in `sync --plan` as a `note-conv-window` line naming it; close it with
`x` in its menu or `tmux kill-window -t <id>`. Window keys starting with `agent-` are reserved for these
windows: a `[[windows]]` table of your own with such a key is a config error.

Outside tmux the tool starts the first time the session is attached, or at once with `--now`. Without
`--project` the project is the one containing the current directory (its root or one of its `dirs`)
and the tool starts in that directory.

Run inside tmux (`$TMUX` set: a shell in a pane, a key binding), `new` starts the tool at once, applies
the project (it opens the session and creates any missing configured window, as `cairn sync <project>`
would) and switches the client to the new window. `resume` switches too. To stay where you are:

- `--no-switch`: the window is made and the tool starts (`--now=false` makes it wait for an attach);
  `new` prints `cairn agent open <id>` to go there later.
- `CAIRN_NO_SWITCH=1` does the same for every `new` and `resume`. Agent panes export it to their tool,
  so an agent or a script running in a pane never moves your client.

Inside another tmux server than cairn's (`--socket`, `CAIRN_TMUX_SOCKET`), a switching `new` stops
before it creates anything and says so; `--no-switch` works there.

Key bindings for `~/.tmux.conf` (cairn does not write it):

```
bind -n M-u run-shell -b -c "#{pane_current_path}" "cairn agent new claude --client '#{client_name}' >/dev/null"
bind -n M-c run-shell -b -c "#{pane_current_path}" "cairn agent new codex --client '#{client_name}' >/dev/null"
bind -n M-i run-shell -b -c "#{pane_current_path}" "cairn agent new agy --client '#{client_name}' >/dev/null"
```

tmux expands `#{client_name}` when the key is pressed, so `--client` switches the terminal you pressed
it in, even with two clients on one session. `>/dev/null` hides the "created agent" line; an error
still shows. The tool is `agy` in cairn (an older script may call it `antigravity`). In Neovim,
`:Cairn agent claude` does the same from Neovim's directory (see the [Neovim guide](nvim.md)).

**Older configs.** Before this, `new` added a pane to one `agents` window per project. A project file
that still has that window keeps working: its conversations stay there (resume, jump, archive and rm
work as before) and only new ones get their own windows. To move them:

```
cairn agent migrate-windows [--project api]
```

It moves every conversation of the `agents` window into a window of its own, in the project file and
live: a running tool keeps running (tmux `break-pane` moves its pane). The `agents` window leaves the
file with its last conversation; comments in the file stay. It is one history event: `cairn undo`
restores the file, but the moved windows stay as they are (close them, then `cairn sync`).

A project with `dirs` (see the workspace guide) gives the tool its other directories at every launch,
resume, fork and switch: the adapter's `add_dir` (`add_dir = ["--add-dir", "{dir}"]` in the built-in
claude, codex and agy) is rendered once per existing dir and passed with the profile flags, at
`{profile_args...}`. A tool without `add_dir`, or a command without `{profile_args...}`, gets none.
`agent doctor` checks the flag against the tool's help like the others.

## Live state

States: `starting → working ⇄ waiting → idle → done | failed | stopped`. `waiting` means the tool needs
you (a permission prompt, or input).

- **From hooks.** At launch cairn passes its hooks to that one process; your own tool settings are
  never read or changed.
  - claude: a settings file `~/.local/state/cairn/agents/hooks/<id>.json` (0600) given with `--settings`.
  - codex: `-c notify=[...]`. This replaces a `notify` program from your codex config for that process.
  - The hooks run `cairn system event --conversation <id> --kind <kind>`. It appends to
    `~/.local/state/cairn/agents/events/<id>.jsonl` and updates the record. It always exits 0 and prints
    nothing to stdout, so a hook never breaks the tool.
- **From observation.** Tools without hooks (agy), or with hooks that never fire, get a lower-confidence
  state (`state_source = observed`). It comes from the pane: output means working, no output for 2
  minutes means idle, and the tool's exit means stopped or failed.

### Agents started by hand (opt-in hooks)

A claude or codex you start yourself, outside cairn, has no per-process hooks; cairn sees it only
by observation. To get exact states for those too, install cairn's hooks in the tool's own settings:

```sh
cairn agent hooks install --tool claude              # main: ~/.claude/settings.json
cairn agent hooks install --tool codex --plan        # show the diff only
cairn agent hooks install --tool claude --all-accounts
cairn agent hooks status                             # installed / outdated / broken per tool@account
cairn agent hooks uninstall --tool claude
cairn agent hooks install --tool claude --plan --json  # the diff as JSON (--json needs --yes or --plan)
```

- install prints the unified diff and writes after `y` (or `--yes`); both install and uninstall are
  history events, so `cairn undo` reverts them. Undoing an install after you edited the file since
  removes cairn's entries from the file as it is now and keeps your edit.
- claude: one hook group per event, `{"hooks": [{"type": "command", "command": "'<cairn>' system
  event --from-hook --tool claude", "timeout": 10}]}`. The command is the marker (no extra key a tool
  could reject or drop): a group of exactly that one hook, with any cairn path, is cairn's; a group
  with a matcher or a second hook of yours never is. uninstall removes exactly those groups, and an
  event list or `hooks` object left empty, even one that was empty before, and a file install
  created stays as `{}` (`cairn undo` restores exact bytes). Groups marked `"_cairn"` by an earlier
  cairn are removed too. codex: a top-level `notify = ["<cairn>", "system", "event",
  "--from-hook", "--tool", "codex"]`; codex runs one notify program, so a `notify` of your own is
  never replaced: install refuses and says so.
- The edit is surgical: comments (TOML), key order, formatting, line endings and unknown keys stay byte
  for byte. A settings.json that is not strict JSON (comments, trailing commas, duplicate keys) is
  refused, nothing written. An account whose settings file links to main's (accounts share by link)
  writes main's file, and the link stays a link. An account whose file cannot be resolved (no
  directory, a dangling link) is skipped and shown as broken; main and the others go on.
- The hook runs the `cairn` on your PATH when that is this binary (a package manager's stable link
  survives an upgrade), else the binary itself.
- `--from-hook` keys the event by the tool's session id: a conversation cairn does not know yet is
  recorded (unnamed, its working directory kept), one that had stopped and was resumed by hand comes
  back to life. Conversations cairn started (`CAIRN_CONVERSATION` set) are left to their own
  per-process hook, so nothing is counted twice. The command always exits 0.
- status: `outdated` when the hooks run another cairn path (it moved) or the event set changed,
  `broken` when the cairn they run is gone or the file cannot be read. `cairn doctor` warns only on
  installed hooks that are broken.

Which events map to which kind is adapter data (`[hooks]` in `tools/<name>.toml`). Besides the states, three
kinds exist: `tool` (a tool call is about to run: the conversation works, and the call is kept for
Approvals below), `ready` (the tool is up and waits for input; it only moves `starting` to `idle`, so a restart
signal in the middle of a turn changes nothing) and `activity` (only the time moves). When a tool's hooks
never report `working` (codex reports only finished turns), new output in the pane moves it from `idle`
back to `working`.

### Agents started by hand (observed, no install)

Without installing anything, cairn also notices a claude, codex or agy you started yourself in a
terminal. Every list that shows conversations (`cairn agent ls`, the TUI, the web) scans the tools'
running processes of your user (`/proc` on Linux; `ps` and `lsof` on macOS) and matches each to one
conversation:

1. the conversation cairn started it for (`CAIRN_CONVERSATION` in its environment, Linux only);
2. else the conversation whose tool id is one of its arguments (`claude --resume <id>`);
3. else the conversation of that tool in the process's directory that was most recently active
   since the process started. A brand-new conversation that is not imported yet matches nothing:
   an old one in the same directory is never claimed for it.

A matched conversation that cairn does not track (its record says stopped, done or failed) gets an
*observed* state: `working` when its transcript was written in the last minute, else `idle`. It is
a heuristic: it is never written to the record, shown with a lighter glyph (`◔` working, muted), as
`~working` / `~idle` in `cairn agent ls` and as `observed_state` in `cairn agent ls --json` (whose
`state` stays the recorded one), and it is never approvable or answerable: no hook told cairn about a
prompt. An observed idle conversation shows in Home's Needs you as a finished turn while unread.
For exact states (waiting, permission prompts), install the hooks above.

## Context health

How full each conversation's context window is, read from the tail of its transcript:

```sh
cairn agent ls --ctx                     # CTX and ⟲ columns
cairn agent ls --ctx --json              # "ctx": {model, tokens, window, pct, compactions, last_compact}
cairn agent show api-fix --compaction    # the last compaction summary, redacted, read-only
cairn settings notify.context true       # one notification when a conversation crosses 90 %
```

- **CTX** is the last turn's input divided by the model's context window: claude `input_tokens +
  cache_read_input_tokens + cache_creation_input_tokens`, codex `last_token_usage.input_tokens`.
  Blank when either is unknown, and right after a compaction until the next turn. Subagent
  (sidechain) turns do not count. Amber from 80 %, red from 95 % (TUI, web, `ls --ctx` on a
  terminal).
- **⟲n** counts the compactions (claude `compact_boundary`, or the summary alone in older
  transcripts; codex `compacted`); `--json` gives the last one's time. They are counted per
  conversation: when claude continues it under a new session id (on resume, so after `cairn up` or
  `agent switch`), the transcripts of its earlier ids count too, and a boundary the new transcript
  copied counts once (by its uuid).
- **Windows** come from the adapter: `[models."<id>"] context_window = …` in
  `tools/<tool>.toml`, by the model id the transcript names; a key ending in `*` is a prefix (the
  longest wins). The built-in claude table gives the opus-5 and sonnet-5 families
  (`claude-opus-5*`, `claude-sonnet-5*`) 1 000 000 tokens; other Claude models (`claude-*`) have
  200 000 with `max_context_window = 1000000`: a conversation whose input is over 200k runs in the 1M
  mode and is measured against 1M. An input over every window the table lists means a larger window
  than known: the cell shows at most 100 %. codex transcripts report their own window
  (`model_context_window`), used when the adapter lists none. agy has no window: blank.
- The TUI's Conversations (triage) screen and Home's Working rows show it (`ctx 73% ⟲2`); the
  web gets the same data in `/ui/state` (`ctx`, `ctxTone`, `compactions`).
- Transcripts are read incrementally: each look reads only what was appended (an unchanged file is
  not opened), and only lines that can matter are decoded. The cache is
  `~/.cache/cairn/agents/ctx.json`; delete it any time. A TUI or web refresh reads at most about
  64 MiB: with an empty cache (the first refresh after an upgrade), live and recent conversations are
  read first and old ones fill in over the next refreshes, blank until then. `agent ls --ctx` reads
  everything it shows.
- With `notify.context = true` (default off), `cairn agent watch` sends one notification per
  conversation when its context use crosses 90 %, through the desktop and `notify.url` like the
  others (same per-minute cap); it says to compact or `cairn agent fork <id>`. It checks every 15 s,
  only conversations active in the last hour. A compaction that brings it back under 90 % lets the
  next crossing notify again; the first check after the watcher starts only records.

## Approvals

When a conversation waits on a permission prompt you can answer it without opening the pane:

```
cairn agent approve fix-login              # what it asks and the two commands that answer it
cairn agent approve fix-login --prompt 3f9c2a1b7d4e5f60   # press the one-time yes
cairn agent deny fix-login --prompt 3f9c2a1b7d4e5f60      # press Escape
cairn agent send fix-login -- 'use the second approach'  # type a reply when it waits for input
```

How cairn knows what is asked:

- **claude** (hooks cairn passes at launch): `PreToolUse` records the pending call (its `tool_use_id`,
  the tool name and a redacted summary: the command of a Bash call, the path of an edit, the URL of a
  fetch). The `Notification` that follows, when it is a permission prompt, sets `waiting` /
  `waiting_for = permission`. A pending call without that notification is never used. A command longer
  than 200 characters cannot be approved from cairn (only its start is kept): open the pane.
- **codex**: no per-call hook, so the prompt on screen is the only source; the conversation must be
  running. The codex table is not verified against a real codex, so approve is **off**: cairn shows the
  prompt and can deny it. A user copy of the adapter can set `approve = true`.
- **agy**: no approvals; open the pane.

How the pane is read: the last 40 lines of scrollback plus the screen are captured
(`tmux capture-pane -p -J -S -40`), box borders and indentation stripped, and read from the bottom up:
only blank lines and the adapter's `footer_regex` lines may sit below the numbered options (`1.`, `2.`,
… without gaps); above them comes the `question_regex` line (claude: `Do you want to …?`), then the
lines up to the nearest `prompt_regex` header (`Bash command`, `Edit file`, …). Those lines are the
command, shown whole (lines joined with ` · `). A prompt with anything else below it (a composer, more
output) is not a prompt waiting now, and a command that holds a line looking like an option, a question
or a header can be shown but never answered, so text a tool prints cannot fake or shorten what you see.
This also refuses, safely, a claude edit whose diff holds a numbered-list line (`1. …`) or a line
starting `Allow `: open the pane for those. A command that cairn's redaction would change (it holds
something that looks like a password, token or key, e.g. `DB_PASSWORD="…"` or `--secret …`) is never
approved either ("the command holds a masked value — open it"): the masked part could hide what runs.

What must hold for keys to be sent, checked on a capture taken under the conversation's lock right
before the keys:

- the `--prompt` token is the one shown: a hash of the prompt bound to the pending call (claude) or a
  one-time token cairn issued when it showed the prompt (codex; it lives 2 minutes and is bound to
  that screen: any output printed above the prompt since makes it invalid);
- the token was never answered before. Answered tokens are kept, so a double click, a second page or
  a retry cannot answer the next prompt, even when it asks the identical thing; other tokens issued for
  the same prompt die with the answer;
- for approve, option 1 reads as a one-time yes;
- for claude, the record still waits on the same call and the command on screen is spelled exactly by
  the recorded one (line wraps aside; a path is compared whole, relative paths against the
  conversation's directory).

Anything else exits 3 ("prompt changed — open it") with zero keys sent. If the prompt is still showing
2 s after the keys, the command fails ("the keys were sent, but the prompt is still showing — open it")
and no history event is written.

What cairn cannot close: the milliseconds between the last capture and the keys (two tmux calls), and
keys you type into the pane yourself in that moment, which take no lock.

There is no "always allow": approve keys must be one option digit (optionally then `Enter`), the
`approve_option` regex may not match any standing-permission label ("don't ask again", "session",
"always", "permanently", "every time", "for all"), and such a label is refused on screen too; deny keys
must be `["Escape"]`, and any other key in `[approval]` is a load error. The built-in tables send `1`
without `Enter` (the digit chooses at once; a stray Enter could answer the next prompt). Answers are
history events (`agent.approve`, `agent.deny`, `agent.send`) and cannot be undone or restored; `send`
records the reply's length, not its text. The web runs these only on a server that is not
`--read-only`, from an allowed origin.

## Status line

```
cairn status            # projects, then "agents: 2 waiting · 3 working" and who waits
cairn status --json     # adds "agents": {"counts": {...}, "waiting": [...]}
cairn status --tmux     # just "● 2 ◐ 3" (waiting, working) in the palette colours, empty when quiet
```

`--tmux` reads cairn's records only and never calls tmux (under 50 ms), so it is fast enough for the
status line. Add it beside what is already there, for example your quota script:

```
set -g status-right "#(cairn status --tmux)   #(ai_usage_report.py --tmux-right '#{session_name}') "
```

A conversation whose tool is not running (after a crash or reboot) is counted as stopped.

## Notifications and jump

```
cairn agent watch                 # runs until stopped; Ctrl-C ends it
cairn agent watch --once          # check once (from a timer or a script)
cairn agent open                  # go to the conversation waiting for you longest
cairn agent open "fix login"      # go to this conversation's pane
```

`watch` reads the conversation records every 2 seconds (`--interval`) and runs `notify-send` when a
conversation's state changes to `waiting` (it needs your input or permission), `done` or `failed`. It
never calls tmux or a tool. The notification names the conversation, its project, why it waits, and the
`cairn agent open <id>` that takes you there; `failed` is sent as critical.

- **Transitions only.** The first run only records the current states, so starting `watch` after a reboot
  does not repeat old news. What it has seen is kept in `~/.local/state/cairn/agents/notify.json`.
- **De-duplicated and rate-limited.** The same state of one conversation notifies again only after
  `agents.notify.min_interval` (default `30s`), so a prompt that flaps between waiting and working
  notifies once. At most `agents.notify.max_per_minute` (default 6, at least 1) are sent per minute; the
  rest are dropped and `watch` prints how many.
- A conversation whose tool is not running (its pane crashed, or after a reboot) counts as `stopped`,
  as in `cairn status`: a stale `waiting` record never notifies.
- `agents.notify.enabled = false` keeps it quiet; the setting is read again on every check, so no restart
  is needed. A config that does not load, or an invalid `agents.notify` value (`min_interval` below 0,
  `max_per_minute` below 1), never turns notifications on: `watch` says so and keeps the last good
  settings, or stays quiet when it has none yet. Without `notify-send` (package `libnotify`) it says so once and goes on.
- On macOS it uses `terminal-notifier` when it is installed (`brew install terminal-notifier`; one
  notification per conversation, replaced by its next), else `osascript`, which macOS has: the text is
  passed as arguments of a fixed `display notification` script, never as AppleScript. `failed` plays
  a sound instead of the critical urgency. The text is plain (no markup escapes), redacted as on Linux.
- One watcher runs at a time (a lock in `~/.local/state/cairn/agents/watch.lock`).
- **Phone push.** `cairn settings notify.url https://ntfy.sh/<topic>` (an [ntfy](https://ntfy.sh) topic, or
  any webhook that takes a POST) also sends each notification there, with or without `notify-send`
  and even when `agents.notify.enabled = false`. The push holds labels only: the title names the
  conversation and its state, the body its project and `cairn agent open <id>`; never the
  transcript, why it waits, or a command. A topic URL is a secret: anyone who knows it can read the
  topic, so `cairn settings`, `config explain`, the history and the web show only its scheme and host
  (`https://ntfy.sh/…`); `cairn settings notify.url` prints it whole. It must be `https://` (plain
  `http://` only to localhost). Pushes go after the desktop notifications, all at once, 5 s at most
  in all; a failed one is printed and the watch goes on.

```toml
# ~/.config/cairn/cairn.toml
[agents.notify]
enabled = true
min_interval = "30s"
max_per_minute = 6

[notify]
context = false   # true: one notification when a conversation's context crosses 90 % (Context health)
```

To run it in the background, install the opt-in user unit:

```
cairn agent watch install         # writes and enables cairn-agents-watch.service (nothing is started)
systemctl --user start cairn-agents-watch.service
cairn agent watch uninstall       # disables it and removes exactly the file cairn wrote
```

The unit runs `cairn agent watch` and restarts it if it fails. It is a systemd unit (Linux only for
now); on macOS run `cairn agent watch` in a tmux window. Its file is recorded in its own inventory
(`~/.local/state/cairn/agents/managed.json`), so `cairn system tmux service uninstall` does not touch it.

`jump` selects the conversation's pane and switches your tmux client to its session (outside tmux it
attaches, or prints the attach command when there is no terminal). Without an argument it picks the
waiting conversation (tool running) that has waited longest. A conversation without a pane is refused
with the `cairn agent open` that opens one. Run it from a shell in tmux; a ready-made key binding is not
provided yet (one through `run-shell` or `display-popup` is not verified).

Not built: quiet hours and a per-project mute.

## Removing a conversation and the trash

```
cairn agent rm <id>              # cairn's record only (undoable)
cairn agent rm <id> --purge      # also moves the transcript to cairn's trash (typed confirm; undoable)
cairn system trash ls [--json]   # what is in the trash
cairn system trash restore <entry>...
cairn system trash empty [<entry>...] [--yes]   # the only delete; asks; not undoable
```

- **`rm`** changes only cairn's record: it is hidden and its pane binding removed (the pane closes), but
  kept as a tombstone, so a later import does not bring the conversation back. The transcript stays byte
  for byte as it was. `cairn undo` brings the record and its binding back. `--expect-rev` makes it act
  only when the conversation is as the UI showed it (else exit 3).
- **`--purge`** first shows the transcript's path and size, then asks you to type the end of the
  conversation's id (the six characters `agent ls` shows for an untitled one; the whole id works too).
  Off a terminal it needs `--yes`. The transcript is then **moved** to
  `~/.local/state/cairn/trash/<date>/<entry>/` next to a `manifest.json` (where it was, its size and
  sha256, the conversation, the history event; manifest and directories are fsynced). Across
  filesystems it is copied, synced and compared before the original is removed. Files the tool's parser
  reads beside the transcript (agy's `transcript_full.jsonl`) move with it, each in its own entry of the
  same event. `cairn undo` puts the record and the transcript back. When the transcript cannot come
  back (the trash was emptied, or another file is now at its path) the whole undo is refused and the
  conversation stays removed: free the path and undo again. A conversation without a known transcript
  is refused with nothing removed, and so is one whose transcript looks in use by a tool cairn did not
  start (a process holds it open, seen in `/proc`, on macOS with `lsof -t`, or it was written in the
  last 10 seconds): exit the tool, or pass
  `--force`. A running cairn pane is refused before the confirmation is asked.
- **`--transcript`** is the old spelling of `--purge`: it no longer deletes anything.
- **`--native`** (CLI only, never offered in the web) needs `--purge`: after the transcript is in the
  trash it runs the adapter's `delete` command, which is **not undoable**. It always asks for the typed
  confirmation on a terminal; `--yes` does not skip it.
- **`trash restore`** moves an entry back to where it was (making its directory if needed), never over
  another file; the conversation stays removed and the command prints the `cairn undo <event>` that
  brings its record back. `cairn undo` of a restore moves the file back to the trash, unless its
  conversation is back (then it is refused: the conversation would lose its transcript).
- **`trash empty`** lists what it deletes and asks (off a terminal: `--yes`). It is the only command that
  deletes a transcript and it cannot be undone; the `agent find` index forgets their text too. An entry
  whose manifest cannot be read is listed by `trash ls` as `damaged` (its files stay in the entry
  directory), shown by doctor as a warning, and never emptied. Nothing empties the trash on its own: there is no
  expiry. `cairn doctor --all` shows how much the trash holds whenever it holds anything.
- A purge is never done again from history: `cairn history restore` of it, or `cairn undo` of its undo,
  is refused; run `agent rm --purge` again.

## Conversation settings

```
cairn agent set <id> --profile <p>     # '' : back to the task's or project's default
cairn agent set <id> --model <m>       # '' : back to the profile's model
```

`set` keeps the conversation's own profile and model in its curated record (one history event, `cairn
undo` reverts, `--expect-rev` as above). They apply from the next launch or resume (`cairn agent open
<id>`); a running tool is not restarted. The model goes to the tool through its adapter's `model`
profile flag, over the profile's; a tool whose adapter maps no model flag, an unknown profile and a value
starting with `-` are refused. Changing the directory is not offered: claude resumes by directory, so a
moved conversation would not resume; renaming is `agent name`.

## Forking a conversation

```
cairn agent fork "fix login" --name "fix login, plan b" [--now] [--profile p]
```

`fork` starts a new conversation from the history of an existing one, with the tool's own fork, in a new
window of its own (a task's conversation: the task's window) in the same project, task, directory and branch. The new record keeps its lineage:
`forked_from` (cairn's id of the original, shown by `agent ls --json`) and the tool's id it was forked
from. The first launch runs the adapter's `fork` command; later launches resume the fork's own id.

- claude: `claude --resume <id> --fork-session --session-id <new id> --name <name>`; the new id is
  assigned by cairn.
- codex: `codex fork -- <id>`; the new id is discovered after launch, as for a start. **Not yet verified
  against a real codex fork.** When the new id is not found, the fork is marked pending
  (`fork_pending_since`): the next launch looks for it again instead of forking a second time, and if it
  is still not found it says `fork created but id unknown; run cairn agent import`.
- agy, and any tool whose adapter does not set `capabilities.fork`: refused (`agy has no native fork`).
  cairn never copies a conversation itself.

A conversation the tool has not saved yet (no transcript, or never started) and one without a project are
refused too. The profile is the original's unless `--profile` says otherwise. `cairn undo` removes the
fork's pane binding; its record stays listed.

## Tasks

```
cairn task new "Fix login" --worktree     # branch task/fix-login + worktree + window with an agent
cairn task new "Quick fix" --here         # branch in the main checkout, no worktree
cairn task ls [--project p] [--status open] [--json]
cairn task open fix-login                 # jump to the task's window (re-creating its pane if needed)
cairn agent new codex --task fix-login   # a second agent on the same task, in the same window
```

- Without `--worktree`/`--here`, `tasks.default_isolation` decides (`ask` asks on a terminal and
  fails on a pipe). `tasks.branch_prefix` (default `task`) and `tasks.worktree_root` (default
  `<state>/worktrees`, as `<root>/<project>/<slug>`) are configurable.
- `.worktreeinclude` in the repo lists files to copy into a new worktree (one path or glob per
  line, `#` comments), e.g. `.env`. Absolute paths, `..`, `.git` and symlinks out of the repo are
  refused; file modes are kept.
- A `.cairn.toml` in the repo may set `[task] setup = ["make", "deps"]` (an argv, not a shell
  line). It is shown with a hash of the file and runs only once approved: on a terminal, or with
  `--approve-setup=<hash>` (at least 8 digits of the hash shown). The approval is remembered per
  project until the file changes. Only the file is hashed: a script it runs (`./setup.sh`) can
  change without a new question, so review what it calls.
- A title without Latin letters or digits gets a slug `task-<hash>`; the window is named by the
  title.
- If `task new` fails before the task is recorded, it removes what it made (the worktree only when
  nothing in it is work, the branch only without new commits) and lists what remains; once the
  task is recorded, a later error (opening the window) leaves it for `cairn task open`. A crash in
  the middle is reported by `task ls`/`task open` and cleaned up by `cairn task recover` (or the
  next `task new`).
- `cairn undo` of a task removes its window binding and task file, archives its conversations,
  then removes its worktree and branch under the same rules. Ignored files (a local database,
  notes) count as work: the worktree is kept and they are listed; `cairn undo --force <id>` lets
  them go and lists them as lost. A worktree an agent still runs in is kept.

### Review and finish

```
cairn task review fix-login                      # the task's diff; status becomes review
cairn task review fix-login --viewer "delta --side-by-side"
cairn task finish fix-login --merge              # merge into the base locally (not undoable)
cairn task finish fix-login --pr                 # push + pull request via gh/glab (not undoable)
cairn task finish fix-login --abandon            # drop it
```

- The viewer is `tasks.diff_viewer` (default `git diff`). It is split on spaces and run without a
  shell. Arguments may contain `{base}`, `{branch}`, `{range}`, `{repo}`, `{worktree}`, replaced
  inside the argument. Without placeholders, git gets `<base>...<branch>` appended and any other
  viewer reads the diff on its input.
- `finish` needs exactly one mode and prints every step first; steps marked "not undoable"
  (merge, push, pull request) need `--yes` or a yes on a terminal.
  - `--merge` merges into the base branch where it is checked out (a fast-forward when possible).
    It refuses uncommitted changes there and ignored files the merge would overwrite; a conflict
    or an interrupted merge is rolled back and nothing changes. Then the worktree and the merged
    branch are removed. A base in the middle of a rebase or bisect blocks the merge.
  - The two merge paths differ: where the base is checked out, `git merge` runs there and follows
    your git config (`merge.ff`, hooks such as `pre-merge-commit`, `commit.gpgSign`). A base that
    is not checked out anywhere only moves as a ref: a fast-forward, or a merge commit made with
    `git merge-tree` and `git commit-tree`, which runs no hooks and is never signed. Check out the
    base first if you need hooks or signing.
  - `--pr` needs `tasks.pr_tool = "gh"` or `"glab"` (otherwise it stops and prints the commands to
    run yourself). It pushes to `tasks.pr_remote` (default `origin`) and opens the pull request in
    that remote's repository (`--repo`, when its URL names one), then removes the worktree; the
    branch stays. The tool is stopped after 2 minutes; a pull request that already exists for
    the branch counts as opened and its address is shown.
  - `--abandon` removes the worktree, and the branch when it has no commits beyond its base. A
    branch whose commits are all pushed is kept.
- Nothing that holds work is removed silently: uncommitted, changed or ignored files in the
  worktree and commits that exist nowhere else make `finish` refuse and list them. `--force --yes`
  lets exactly that list go and prints it as lost; work that appears after the list was shown is
  kept. A `--here` task's main checkout is only switched (back to what it had, or to the base
  after a merge), never cleaned: its uncommitted changes block the finish even with `--force`.
- The task's conversations are archived and its window removed; an agent still running in the
  task blocks the finish. `cairn undo` of a finish restores only the task's status.
- `review` never changes a task that was finished while the viewer was open.
- Once a finish has started its steps, Ctrl-C does not stop them (git is stopped only by a
  10-minute timeout per step, cleanly). A finish cut off anyway (a crash) is reported by
  `task ls` and `task recover`; run the same `finish` again to complete it: a merge already done
  is recognised, and what is left is removed under the same rules. A finished task whose worktree
  was kept is listed by `task recover`; `cairn task finish <task> --abandon` removes it then
  (the status and the branch stay). A branch deleted by hand can only be closed with `--abandon`.

### Finish record

After a merge or pull request, `task finish` prints a draft record (Goal, Changed, Decision,
Verify, Links) and saves it to `<State>/agents/drafts/<task>.md` (owner only). Changed lists the
real files of the diff and Links the branch and commit range; what cannot be known stays `TODO`.
Fill it in with `cairn task record <task> --edit` (or `--text-file FILE`, `-` for standard input).
The record is written to `<knowledge.root>/<project>/<slug>.md` (default `<Data>/knowledge`; an
existing `<State>/records` from before keeps being used while `<Data>/knowledge` does not exist) only
when the quality gate passes: at most 120 words, at least 2 distinct concrete references (paths,
7-hex commits, `go test`, `make <target>`, `pnpm`), no `TODO`, none of the filler phrases (robust,
seamless, leverage, cutting-edge, state-of-the-art, best practices, plus `tasks.gate_banned`).
Each check is printed as pass or fail. The record is a managed knowledge note (`cairn: 1`, `id`,
`title`, `type: record`, `project`, `task`, `conversations`, `anchors`), found by
`cairn note find` and `ls`. Its anchors are the files the text names, taken at the task's
finish commit: `task finish` stores it in the task as `finish_commit` (the commit the base points
at after `--merge`, the pushed branch tip for `--pr`). For a task finished before that field
existed, `task record` uses the branch tip while the branch exists, else the HEAD of the base
branch; it prints which one (`baseline: 3f2a9c1 (finish commit)`). Anchors belong to the
project's primary repository. A file the text names that does not exist at that commit is listed as
`not anchored` and left out. When no baseline can be taken at all (the project is not registered,
the task lives in a repository other than the project's primary one, the repository has no
commits, git fails) the record is still written: the anchors are kept as
bare paths, listed as `unbaselined`, and show as `unknown` until `cairn note confirm`.

Run `task record` again to redo it: the redo resets the record's `type` (record), `title` (the
task's title) and body, and keeps its `id`, its `created` time and keys you added yourself; the write is a `knowledge.record` event in history, so `cairn undo` restores the previous
record (records written by earlier versions as `task.record` events undo the same way). A file at
that path that is not the record of the same task (a `type: record` note of that task, or a record
written by an earlier version) is never overwritten, not even a note of the same task; a record written by an
earlier version (no `cairn:` key) is replaced in place. A configured `knowledge.root` that does not
exist (an unmounted vault) is refused, never created. The draft is private (0600); the record is a
note meant to be read by other tools and people (0644). `knowledge.root` may not be, or contain, your
home, state or config directory, nor lie inside `~/.ssh`, `~/.gnupg`, `~/.aws` or `~/.kube`.
`task record --edit` does not hold the task lock while the editor is open, and no lock is held while
any prompt or editor waits.

## Concurrency limit

At most `agents.max_running` (default 4, 0 = no limit) tools run at once: conversations in
`starting`, `working` or `waiting` whose pane runs the tool. A further start is `queued` and its
pane shows its position; when a running agent goes idle, finishes or stops, the oldest waiting one
starts. `cairn agent archive`/`rm` take a waiting pane out of the queue.

## Checking the installed tools

`cairn agent doctor [--tool <name>] [--json]` checks each tool against its adapter without starting a
conversation. It runs only three kinds of command:

- the version check, and only if it has a `--version`, `-v`, `-V` or `version` argument;
- the help commands listed in `probe_flags` (each must contain `--help`, `-h` or `help`);
- the `list` command, and only when the top-level help was read and lists its subcommand (an indented
  line starting with it, not a word in prose). Otherwise `list` is a `skip` naming the reason.

Each command runs directly (no shell) in an empty temp dir, in its own process group, which is killed
whole after 5 s. Its environment is only `PATH`, `HOME` and `LANG`. Tool output quoted in a finding is
cut short and masked by the same redactor as the search index (see below).

It reports:

- the binary and its version (a tool that is not installed is `skip`, not a failure);
- that every declared capability has its command;
- each flag and subcommand the commands use that is missing from the help of that version (`warn`).
  The hooks flag must be in the top-level help, because cairn passes it before any subcommand;
- that the `list` output parses as JSON (empty output is accepted);
- that the generated hook file (or `-c` override) is valid, in a temp dir that is removed;
- what it cannot check without a running conversation (`hooks.delivery`: whether the tool merges the
  settings file and which events fire) as `skip`.

The exit code is 1 only on a `fail`. `cairn doctor agents` shows the same findings (a skip is marked `–`
and never fails), and `cairn doctor` includes them.

## Finding and importing conversations

```
cairn agent import [--tool claude|codex|agy] [--dry-run] [--names FILE] [--reassign] [--json]
cairn agent find login retry [--project api --tool claude --tag x --since 7d --archived --json] [--reindex]
cairn agent index purge --project api      # delete its indexed text and keep it out
cairn agent index include --project api    # index it again
```

You rarely need to run `import` yourself: `cairn` (the terminal UI) runs it in the background each
time it opens, `cairn web` at start and on page loads (at most every 30 s), and on a first run
`cairn agent ls` runs it before it lists (`imported 3 conversations (claude 2 · codex 1)` on stderr;
nothing with `--json`). These background imports do not take names from `~/.local/share/ai-sessions.tsv`
(that is a recorded, undoable change): run `cairn agent import` once to apply those names. A
conversation of no project shows on home under its repository (an
*implicit* project, see the [UI guide](ui.md)); `cairn project ls` with no project file lists those
repositories with the command that promotes each.

`import` adopts the conversations a tool already has on disk (found through the adapter's
`history.locator`). It creates records only, never touches project files, and is safe to run again: a
native id already recorded (or removed with `rm`) is not imported again. Imported conversations are
unnamed, in state `stopped`, under the project whose root holds their working directory; `agent name`
names them and `agent open` opens them with the tool's resume command.

`import` then names unnamed conversations from the old session registry (`--names`, default
`~/.local/share/ai-sessions.tsv`) and gives a project to conversations without one, from their cwd
(the deepest project root, dir or pane cwd). `--reassign` re-derives the project of every conversation.
Conversations of a task, bound to a pane, running, or whose project was chosen explicitly (`agent new
--project`, `resume --cwd`) keep theirs; a name cleared after an import is not given again. Names and
project moves are one history event (`cairn undo` restores them); the output lists each move as
`old -> new` (`--json`: `reassigned: {id: {from, to}}`). Titles and transcript times shown by `agent ls`
are cached in `<Cache>/agents/titles.json` (0600), also by `cairn web`.

`find` brings the index up to date (only transcripts whose size or time changed are read again), then
shows the conversations whose name or text contains every word (case-insensitive, any script), most
recently active first. Open a hit with `cairn agent open <id>`. When another `find` is updating the
index, it says so and waits up to 30 s, then searches the index as it stands.

- **Index:** `<State>/agents/index/`, directory 0700, one text file per conversation plus
  `manifest.json` and `excluded.json`, all 0600. Only user and assistant text is indexed: not tool calls,
  tool output, file contents or pasted images. `--reindex` reads every transcript again.
- **Tools:** claude (`~/.claude/projects/*/<id>.jsonl`), agy (below) and codex (`~/.codex/sessions/YYYY/MM/DD/
  rollout-*-<id>.jsonl`). For codex the session id and working directory come from the file's
  `session_meta` record (`turn_context` gives the directory if it has none); the text is that of the
  user and assistant messages. Left out as well: developer/system instructions, the context codex
  injects into user messages (`AGENTS.md` instructions, `<environment_context>`, `<turn_aborted>`,
  skills, subagent reports; dropped per message part, and only when the part is that whole element, so
  a prompt that merely starts with `<skill>` is kept), reasoning, and the `event_msg` records that repeat the messages.
- **agy:** `~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl`, read together
  with `transcript_full.jsonl` beside it (each holds part of the steps; a step in both is kept once, its
  untruncated copy). The text is the user's request (`<USER_REQUEST>`, without the metadata and settings
  agy adds) and the model's responses; thinking, tool calls and output, system and ephemeral messages and
  the subagent reports agy passes as responses are left out. agy has no names, so imported conversations
  are unnamed until `agent name`. The working directory comes from `history.jsonl` (the conversation's
  `workspace`), else `cache/last_conversations.json`; without either the conversation is imported without
  a project. `agent open` runs `agy --conversation <id>`; `show --tail` merges both files like the index,
  and the index re-reads a conversation when either file changes. A conversation started from cairn is
  identified from agy's `cache/last_conversations.json` (the adapter's `state_file`).
- **No project:** `agent open <id> [--cwd DIR]` on a conversation without a project resumes it in
  `--cwd`, else its known directory, else your home directory, and says where: inside tmux in a new window
  of the current session, otherwise in this terminal. On a conversation with a project, `--cwd` does the
  same for this one resume and leaves its recorded directory unchanged.
  If that directory is inside a project's root, the conversation is attached to that project and opens in
  its pane as usual: add a project with `cairn project add <id> --root <dir>`, then resume with `--cwd`.
- **Purge:** `index purge` deletes a project's indexed text and records the project as excluded, so
  later updates leave it out until `index include`. The transcripts themselves are the tool's and are not
  touched.
- **Redaction** runs before anything is written: private key blocks, URL credentials (to the last `@`),
  bearer/basic credentials, `curl -u` and `mysql -p` passwords, known token formats (`sk-`, `sk_live_`,
  `ghp_`, `AKIA`, `xoxb-`, `hf_`, `npm_` ...), values of assignments, flags and JSON/YAML members whose
  key names a secret (`API_KEY=...`, `--password ...`, `"token": ...`, escaped JSON, a YAML value on the
  next line), long random-looking strings, and the fields an adapter lists in `history.secret_fields`.
  Key names stay visible; git SHAs, UUIDs, paths, identifiers and prose ("basic setup", `max_tokens=4096`)
  are kept. Every entry records the redaction rules it was written under; when the rules or an adapter's
  `secret_fields` change, it is redacted again on the next `find`.
- **Terminal safety:** escape sequences and other control characters from transcripts, file names and
  records are removed from the index and from everything `find`, `import`, `ls` and `name` print.
- **Tolerant parsing:** parsers are versioned (`claude-jsonl@1`, `codex-jsonl@1`, `agy-history@1`). A malformed line is
  left out and a record type the parser does not know is ignored (codex's older layout, items without a
  `session_meta` wrapper, is read too); image data (and codex's `data:` URLs) is dropped while reading,
  so a pasted screenshot does not make a line too long; a line still over 4 MiB is skipped without being
  held in memory (its session id, directory and time are still read). A file that is not a transcript,
  a symlink, or over 256 MiB is listed under "skipped" with the reason. A tool whose parser cairn does
  not know (a custom adapter's, or a future version) is reported once and skipped; a tool without
  `history.locator` is not indexed. `agent doctor` reports per tool whether it is indexed (`history`). None of these is an error exit.

## Triage

With hundreds of imported conversations, triage decides by hand where each belongs and what to keep.
Nothing in it deletes a transcript or a tool's own data, and every change is one `cairn undo` away.

```
cairn agent move <id|name>... --project api      # or --project none; later imports keep it
cairn agent name <id> "fix login retry"
cairn agent mark <id|name>... important           # open | important | done | none | -open | -important
cairn agent ls --open --important                 # only the marked ones
cairn agent archive <id|name>...                  # hide (and close the windows); one event
cairn agent unarchive <id|name>...                # show again, no window opened
cairn agent clean [--project p|none] [--older 30d [--empty]] [--yes]
```

- **Move.** A project chosen with `move` is sticky: `agent import --reassign` never changes it. A
  conversation of a task is skipped (one `skipped …` line each; its project follows the task); the
  others move.
- **Marks.** `open` is unfinished work, `important` is kept for good. They are the reserved tags `open`
  and `important` (`agent tag` sees them too); `done` clears `open`, `none` clears both. Lists show
  `◆` for important and `◇` for open; on home a project lists its marked conversations right after the
  waiting and working ones, before the most recent.
- **Clean.** By default proposes archiving only the empty conversations (no user message at all).
  `--older 30d` proposes those last active before that age instead (add `--empty` for both). It never
  proposes a conversation you curated (a name of your own, a project chosen with `move`, any tag, the
  marks included) or one that is running (a live state, or a tool holding the conversation's lock).
  An unknown `--project` or an age of zero is refused. It lists each one (title, project, age, why) and
  asks on a terminal; without one it archives nothing unless `--yes`. The archive is one history event
  naming the first few: `cairn undo` brings them all back, `agent unarchive` or `agent open` one by
  one. Archiving an archived conversation again keeps its first archive time. `agent rm` (below) is
  never part of triage.
- **Titles.** A conversation's title is its first real prompt: claude's "This session is being continued
  from a previous conversation" summary is skipped, and pasted or artifact wrappers (`<pasted_content>`,
  `<artifact-content-authored-by-others/>`) in front of the text are dropped. A conversation continued
  after compaction with no prompt of yours after the summary takes the summary's first meaningful line;
  either way it is never "empty" (only a conversation without any user message is). One with no title
  at all is listed as `<tool> conversation <id end>`. Titles cached before this rule are derived again
  once.

Every command takes many ids or names. In the terminal UI, `g a` (or `:` then `triage`) opens the
**triage view**: one row per conversation (marks · name or title · tool · project or `—` · state · age),
newest first, with the selected one's first prompt and last messages beside or below. `Tab` goes
through the quick filters: all, the current project (the one selected when you opened it), unassigned,
open, important, archived; `/` filters by any column, and `Enter` there keeps the filter and goes
back to the list without resuming anything, so you can filter, select and act. `Space` selects rows
(the strip shows `n selected`; the selection stays across tabs and filters); `x`, or `Esc` once no
filter is left, clears it. The keys act on the selection, else on the current row; the selection is
cleared once the command succeeded. A question names the items (`Archive 3 conversations: "a", "b",
"c"?`, `+n more` after three):

| Key | Does |
|---|---|
| `Enter` | resume the conversation (in the filter: keep the filter, back to the list) |
| `m` | move to a project (pick it from the list, or none) |
| `r` | rename |
| `*` · `o` | toggle important · open (when every target has it, it is cleared) |
| `d` · `u` | archive (asks y/N) · unarchive |
| `x` | clear the selection |
| `?` | help |

## Profiles and safety

```toml
# ~/.config/cairn/agents/profiles.toml
[profiles.careful]
effort = "high"
sandbox = "read-only"        # a tool without a sandbox flag reports it and goes on

[profiles.careful.claude]    # values for one tool replace the generic ones
model = "opus"
permission_mode = "plan"

[profiles.careful.codex]
permission_mode = "on-request"
```

- The file was `~/.config/cairn/profiles.toml` before; that path is still read when the new one is
  missing, and `agent doctor` says to move it. (`~/.config/cairn/profiles/<name>.toml` are config
  layers, a different thing.)
- Keys: `model`, `effort`, `permission_mode`, `sandbox`, `mcp_set`. Each adapter maps a key to its
  tool's flags (`[profile_flags]`) and may list the values the tool takes (`[profile_values]`; claude
  `permission_mode`: acceptEdits, auto, bypassPermissions, default, dontAsk, manual, plan; codex
  `permission_mode`: untrusted, on-failure, on-request, never; codex `sandbox`: read-only,
  workspace-write, danger-full-access). Tools take different values, so put tool-specific ones in
  `[profiles.<name>.<tool>]`. A value a tool does not take stops `agent new` and `task new` before
  anything is created. A key a tool cannot express is reported and left out. An unknown key, a
  non-string value or a value starting with `-` keeps that profile from loading (`cairn agent profile
  ls` and `cairn agent doctor` show why).
- The profile of a launch is the conversation's `--profile`, else its task's (`task new --profile`),
  else the project's `default_profile` (`cairn agent profile default <name> --project p`, undoable;
  `--clear` removes it). It is resolved again at each launch; when the task file cannot be read, the
  pane says so, and a launch that would then be risky is refused.
- A sandbox flag is passed only when the profile sets `sandbox`. Otherwise the tool's own config
  decides (codex: `sandbox_mode` in `~/.codex/config.toml`, and its per-project trust). `agent doctor`
  shows that setting and warns when it is `danger-full-access`.
- Flags that skip permission checks or the sandbox are refused unless the project file says so itself.
  They are the adapter's `risky_flags` plus the known ones (any `--dangerously-*`,
  `--allow-dangerously-skip-permissions`, `--permission-mode bypassPermissions`, `--yolo`,
  `--approve-for-me`, `--sandbox`/`-s danger-full-access`, `-c sandbox_mode=danger-full-access`),
  matched in every spelling (`--x=v`, `-xv`, `-x=v`, `-c k=v`, `--config=k=v`, quoted values):

  ```toml
  [agents]
  i_understand_the_risk = true
  ```

  There is no global switch and no command sets it (edit the file: `cairn project edit api`). Removing
  it stops the next launch. `agent ls` marks such conversations with `!`; `status` (and
  `status --tmux`) shows the mark while their tool runs; `agent doctor` lists every project that
  allows them.

## Accounts

Several accounts of one tool (claude, codex) can be logged in at once. Each conversation runs on one
of them, and when an account hits its limit mid-task, one command continues the same conversation on
another.

```
cairn account add claude work          # makes the account, then runs `claude /login` in this terminal
cairn account ls                       # TOOL NAME LOGGED-IN RUNNING DIR
cairn agent new claude --project api --account work
cairn agent switch "fix login" --account main
cairn agent switch "fix login" --account auto   # the logged-in account with the most headroom
```

- An account is a directory, `~/.local/share/cairn/accounts/<tool>/<name>/`, passed to the tool in its
  config-dir variable (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`). It holds the tool's private entries (the
  login) and a symlink to every other top-level entry of the tool's own dir (`~/.claude`,
  `~/.codex`), so settings, skills, plugins, `CLAUDE.md`, MCP servers and conversation history are the
  same for every account. Links are refreshed before every launch and by `accounts ls` (a new entry
  of the base dir gets its link; nothing that exists is replaced). The history dirs (`shared_dirs`:
  claude `projects`, codex `sessions`) are made in the base dir when missing, so they are always linked.
- The tool's own dir is the account `main`: no variable is set for it, and an inherited
  `CLAUDE_CONFIG_DIR`/`CODEX_HOME` is removed from the tool's environment (launch, resume, switch,
  `accounts login`).
- What is private comes from the adapter's `[account]` table (`env`, `base`, `private` globs,
  `shared_dirs`, `login`, `logged_in`, optional `copy`). claude: `.credentials.json*`, `.claude.json*`,
  `policy-limits*`, `remote-settings*`; codex: `auth.json*`, `auth.lock`. agy has no accounts (it has no
  config-dir variable).
- cairn never copies or prints a login file: "logged in" means the file exists. The only login files
  it reads are those `account usage` needs (below), in-process. The one file it copies is `~/.claude.json` into a new claude account, keeping only `mcpServers`, `projects`,
  `hasCompletedOnboarding` and `theme` (the adapter's `copy.keep_keys`), so user-level MCP servers and
  project trust carry over and the login or an API key does not. Tokens inside `mcpServers` (`env`,
  `headers`) are copied on purpose.
- `accounts add <tool> <name> [--no-login]`: a name is `[a-z0-9-]+`, neither `main` nor `auto`.
  `accounts login <tool> <name>` runs the login again (an expired token).
- `accounts rm <tool> <name> [--force]` refuses while a conversation runs on the account and asks
  first unless `--force`. It unlinks the links (never following one, so the shared history and
  settings stay), deletes the private entries and the directory. When the directory holds any other
  real entry (a shared name the tool replaced with its own file, or something it made there), nothing
  is removed, even with `--force`: it lists them, and you move them out first. `cairn undo` brings the
  account back, but logged out: its login files are gone. The list of accounts is
  `~/.config/cairn/accounts/accounts.json`; `accounts add` over a directory left behind says it reuses
  it.
- Default account per tool, the project's own winning over the global one (missing: `main`; an
  unknown account stops the launch, and `agent doctor` reports it):

  ```toml
  # cairn.toml, or a project file
  [agents.account]
  claude = "work"
  codex = "main"
  ```

- `agent new --account`, `task new` and a fork (the original's account) record the account on the
  conversation; every resume and relaunch uses the recorded one. `agent ls` has an ACCOUNT column;
  `cairn ui` shows it as `claude@work`, and `A` on a conversation of a tool with accounts asks for an
  account and runs `switch`.
- `agent switch <conv> --account NAME`: when the tool runs in a pane, cairn asks that pane to stop it,
  records the account and resumes the same conversation in the same pane on the new account (same
  directory, same profile). The tool runs in its own process group; the whole group gets SIGTERM, then
  SIGKILL after 10 s, and the resume waits until no process of it is left (a wrapper's child
  included), so one conversation never runs twice. A running conversation whose tool id is not known
  yet (codex before it is found) is refused: a relaunch could only start a new one. When it is not
  running, only the account is recorded; the next `agent open` uses it. The same account is a
  no-op. Switching on a limit by itself is opt-in: see [Routing](#routing-across-accounts).
- History is shared, so `agent import` and `agent find` see every account's conversations, and a
  conversation started on one account resumes on any other. `agent quota` reads the shared codex
  sessions, so it shows the limits of whichever account wrote last, not one per account.
- `account usage` shows how much of each account's plan is used (below).
- `agent doctor` checks each account: its directory, whether it is logged in, missing links (warn;
  `accounts ls` or the next launch makes them), real entries where a link belongs (not shared), links
  pointing outside the base dir and private entries that are links; and every `[agents.account]`.

### Plan usage per account

```
cairn account usage [--json] [--refresh] [--popup]
```

One block per tool, one row per account: its address and plan, a bar per limit window (5-hour,
weekly, and any per-model window the tool reports) with the percent used and when it resets, the
conversations running and waiting on it, and its tokens today and in 7 days. Colours follow the
palette: below 70% ok, 70–90% warn, 90% and up crit. When an account is at 90% or more and another
account of the same tool is below 70% (by fresh figures, else by its last known ones, said so:
`(work last known 20%, 3 h ago)`), a line names the move: `▲ main 92% — switch: cairn agent
switch <id> --account work` (a conversation running or waiting on it), else `cairn account default
<tool> <other>`. It fits 80 columns.

- **Instant.** The command reads a cache, `$XDG_STATE_HOME/cairn/usage.json` (0600, no credential
  in it), and says how old it is. A cache older than a minute is refreshed in the background
  (detached, and skipped when another refresh runs or ran in the last 10 s); the command never
  waits for the network. `--refresh` asks every account now and waits (at most 5 s claude, 8 s
  codex, 1 s agy, all accounts in parallel). `cairn web` refreshes the cache every minute while
  it runs. One refresh runs at a time (a lock beside the cache); a refresh that finds the cache
  written in the last 10 s after taking the lock keeps it, unless you asked (`--refresh`, `r`,
  **Refresh usage**).
- **Where the figures come from** (the adapter's `limits` key):
  - claude (`claude-oauth@1`): the endpoint Claude Code's `/usage` asks,
    `GET https://api.anthropic.com/api/oauth/usage`, with the account's OAuth token from its
    `.credentials.json` (main: `~/.claude/.credentials.json`). On macOS, where Claude Code keeps the
    login in the Keychain, an account without that file is read with `security find-generic-password
    -s <service> -w` (argv, no shell; the item is never printed or cached): service `Claude
    Code-credentials` for main, `Claude Code-credentials-<first 8 hex digits of sha256 of the
    account dir>` for an account (its `CLAUDE_CONFIG_DIR`). macOS may ask once to allow it; `Always
    Allow` keeps a background refresh from asking again. `account ls` counts such an item as logged
    in (`security find-generic-password -s <service>`, which prints no password). Only a token the endpoint refuses
    (401/403), or a credential file cairn cannot read, shows `login expired — cairn account login
    claude <name>`. A token past its own expiry is not a broken login: claude renews it the next
    time it runs on the account, so such an account is `idle`: nothing is asked, its last figures
    stay, marked stale with their age. The request never follows a redirect (a 3xx is shown as
    an error), and the endpoint must be https. The address comes from the account's
    `.claude.json` (`oauthAccount.emailAddress`; main: `~/.claude.json`).
  - codex (`codex-app-server@1`): `codex app-server --stdio` run with `CODEX_HOME` set to the
    account (main: without it), asked `account/rateLimits/read`; the address and plan come from the
    claims of the id token in the account's `auth.json`. The `codex` found on the `PATH` of whoever
    refreshes is run: `cairn web service install` writes the installer's `PATH` into
    `cairn-web.service` (`Environment="PATH=…"`; run it again after your `PATH` changes), and
    `cairn doctor` warns when the service's `PATH` finds a tool's program somewhere else than your
    shell does (systemd's own `PATH` may hold an older system-wide codex). Its output is read a line
    of at most 1 MiB at a time; the app-server is killed with its process group when done, when
    the popup closes, or when cairn dies.
  - agy (`agy-language-server@1`): the local API of a running `agy` of this home (its loopback
    ports, found in `/proc`; Linux only for now); `not running` when there is none. agy has one account, main.
- **Credentials.** A credential file is opened without following a link and must be a regular file
  of yours that group and others cannot read (`chmod 600`); anything else is refused, and nothing is
  asked. The token is read in-process and sent only to the tool's own HTTPS endpoint (codex reads
  its own); it is never printed, logged, written to the cache, put in an error, or passed to another
  program. A failed fetch keeps the account's last figures, marked stale with their age. As a
  second guard, any address, plan or window label an endpoint answers that holds the token, or
  looks like a token, is dropped before it is cached.
- **Local activity.** Running and waiting come from the conversation records (live, not cached).
  Tokens are summed from the transcripts of the conversations active in the last 7 days, each
  counted for the account its record names (the accounts share their history directories, so the
  directory cannot tell). claude: input, output and cache tokens of each message once; codex: the
  growth of its running total. A conversation moved to another account counts there whole. The
  web server's refresher reads each transcript once and then only what was appended (a file that
  shrank is read again).
- **Popup.** `--popup` draws it full screen until a key: `r` refreshes (the screen follows),
  `q`, `Esc` or `Ctrl-C` closes; an old cache is refreshed at once. `cairn ui --tmux-binding`
  prints the line for `M-q`:

  ```
  bind-key -n M-q display-popup -E -w 84 -h 80% "cairn account usage --popup"
  ```

- **Status line.** `cairn status --tmux --usage` adds the fullest window of any account
  (`claude@work 92%`, in its colour) from the cache only; a cache older than 5 minutes shows it
  muted with `~`.

### Routing across accounts

Which account a conversation runs on, and where it goes when that one is full (spec v3 §8.6):

```
cairn agent new claude --project api                    # project default → cairn.toml default → main
cairn agent new claude --project api --account auto     # the account with the most headroom
cairn agent switch <conv> --account auto [--refresh]
cairn settings agents.route off                          # no ↷ hints (default: suggest)
cairn settings agents.auto_switch true                   # opt-in: move on the limit message
```

- **Default.** Without `--account`, `agent new` uses the project's `[agents.account]`, else the one
  in `cairn.toml`, else `main`.
- **`--account auto`** (on `agent new` and `agent switch`) picks, among the tool's logged-in accounts
  (`main` and the ones of `account ls`), the one with the lowest *max(5-hour %, weekly %)* in the
  usage cache (every plan window counts, codex's `1d` too; per-model windows such as `7d opus` do
  not; a window whose reset time has passed counts 0), and a tie goes to `main`, then the order of
  `account ls`. Logged out and expired accounts are never picked, nor one whose login file is gone
  (checked when picking). Each account is judged by **its own figures' age**: an idle one (its token
  renews when the tool runs) and one whose last fetch failed count with their kept figures only
  while those are at most 10 minutes old. It prints the choice and the figures' age (`account auto:
  work (31% of its limits used; figures from 2 min ago)`). It refuses, saying what to do, when the
  cache is older than 10 minutes, or every account's figures are (add `--refresh`: every tool is
  asked first, as `account usage --refresh`), when no account has figures, when every account is at
  100 %, and for a tool whose limits cairn cannot read (agy, or an adapter without `limits`).
  `auto` is never an account name.
- **Suggest** (`agents.route = "suggest"`, the default). When a conversation's account is at 90 %
  or more of a limit and another account of the tool is below 90 %, the row shows `↷ <account> ·
  limits <pct>%` (the one `auto` would pick, its max(5h, week); "limits" tells it from the context
  use `ctx <pct>%` on the same row), both accounts judged by their own figures' age as above: in
  `cairn ui` on the Needs you and
  Working rows and as a pill in Tasks › Conversations, and in the web state as `route` /
  `routeAccount`. `a` on that conversation opens the switch form with that account filled in;
  Enter runs `cairn agent switch <id> --account <account>`. `n a` on a project opens *New
  conversation on an account*: ←/→ picks the tool (tools with accounts), the account is filled with
  the project's default, or the suggested one when the default is at 90 %; Enter runs `cairn agent
  new <tool> --project=<p> --now --account=<account>` (an emptied field leaves `--account` out).
  Hints use the usage cache only when it is at most 10 minutes old (`cairn web` and the `M-q`
  popup keep it fresh); `agents.route = "off"` turns them off.
- **Auto-switch** (`agents.auto_switch = true`; **off by default**). When a cairn-started
  conversation turns waiting or idle, its event hook starts `cairn agent switch <id> --account auto
  --on-limit` in the background (never blocking the tool). That run waits a second, reads the
  conversation's pane and acts only when one of its last 15 lines matches the tool's limit message
  (the adapter's `[account] limit_message`, a regular expression: claude `… limit reached ∙ resets
  …`, `usage limit reached`, `You've hit your limit`; codex `You've hit your usage limit`). It then
  switches as `--account auto --refresh` would, at most **once per conversation per 5 hours**
  (`$XDG_STATE_HOME/cairn/agents/autoswitch.json`), and notifies the outcome like `agent watch`
  (desktop when `agents.notify.enabled`, `notify.url` when set, within
  `agents.notify.max_per_minute`): `moved to account work`, or that
  no account had more headroom, or why the switch failed. A conversation without a live pane, a
  screen without the message, or the setting off do nothing.
  **Vendor terms:** moving work between several paid logins of one vendor to keep going past a
  limit may be against that vendor's terms of use; read them before you turn this on. The `↷`
  suggestion and an explicit `--account auto` leave the decision to you.
- **Model routers** stay outside cairn: cairn picks accounts, never models. A router that speaks
  the vendor's API (set with the tool's own `ANTHROPIC_BASE_URL`) is configured outside cairn;
  profiles have no environment key yet.

## Usage

`cairn agent usage [--by tool|project|task] [--json]` sums tokens and cost over all conversations of
tools whose adapter sets `usage = "ccusage"` (claude). It asks `ccusage` (optional) once per
conversation: `ccusage session --id <id> --json --offline`, no shell, 10 s each and 30 s in all,
at most 1 MiB of output. **These ccusage flags are not verified against a real install.** Only a
session reported with exactly the conversation's id counts; anything else is `unavailable` with a
one-line reason, and a failed or unreadable run is also a warning. Without `ccusage` it says
`unavailable` and exits 0. Every dollar figure is an estimate, not a bill.

## Quota

```
cairn agent quota [--tool codex] [--json]
```

`quota` shows each tool's plan limits as the tool itself last wrote them on this machine. Nothing is asked
over the network, and no tool is run.

- **codex** writes its rate limits (a 5-hour and a weekly window, the percentage used, when each resets,
  the plan) into its session files. The newest file under `~/.codex/sessions/` is read (its last 4 MiB),
  and the last snapshot with a window is shown with its time. A window whose reset time has passed is
  marked `reset at …`: the figure is from before it started again. The adapter key is
  `quota = "codex-rollout@1"`.
- **claude** and **agy** keep nothing on disk that says how much of the plan is used: they are shown as
  `unknown` with the reason. So is a tool whose adapter sets no `quota`, and codex before its first session.

