# Terminal UI and web dashboard guide

Both surfaces are the CLI with a screen: every key and button runs a `cairn` command, and `?` or
the palette shows which one. Nothing in them is missing from the CLI.

## Terminal UI cheat sheet

`cairn` on a terminal (or `prefix C` in tmux) opens the home view; `cairn ui --screen S` opens
another screen, `--project P` a project's detail. It needs 80×24. As a tmux popup:
`cairn ui --tmux-binding` prints the lines for your `tmux.conf` (cairn never edits it): `prefix C`
opens home, `M-p` the picker (`cairn ui --pick --popup`: home already filtering, so `M-p`, type,
`Enter`). `cairn open` with no project opens the same picker. In a popup (`--popup`), resuming or
starting a conversation closes the UI once the client switched; full screen it keeps running.

**Home** starts with two sections, each shown only when it has rows. **Needs you** lists the
conversations waiting for you. Permission prompts come first (`Bash: go test ./...`, or
`permission: Bash`), then questions (`waiting for input`), then turns that ended (idle, done or
failed) since you last looked, within the last day. "Looked" means you resumed it (`cairn agent
open`, or `Enter`), replied with `R`, or kept its preview on screen for a second (moving the
cursor past a row does not count; a turn that ends while it stays on screen is read a second
later); the read marks are kept in `$XDG_STATE_HOME/cairn/agents/seen.json`.
Each row is the state glyph · `tool@account` (just the tool on its own login) · project · label
· what it waits on · how long it waited. **Working** lists the conversations at work or starting,
newest first. The cursor never stops on a section title; it starts on the first row.

On a section row:
- `Enter` goes there (`cairn agent open <id>`), `d` archives, and `n u` starts a conversation in
  that row's project.
- On a permission prompt, `y` approves once and `!` denies. Each first reads the prompt with
  `cairn agent approve|deny <id> --json`, then asks, naming the command on screen and showing
  the exact `cairn agent approve <id> --prompt <token>` it will run, wrapped over up to three
  lines. Only `Y` (Shift+y) confirms: "Y approve once · any other key cancels" (or "Y deny"). Any
  other key, lowercase `y` and `Enter` included, cancels and says so, so a held `y` never answers.
  Keys typed in the first 400 ms after the question appears are ignored. While a prompt is being
  read, `y` again reads nothing more. If you moved on while the prompt was read (another row, a
  filter, a form), nothing is asked; press `y` again. If cairn cannot approve that tool's prompts,
  `y` says so and runs nothing. If the prompt changed before the answer, cairn refuses (exit 3),
  the footer says why, and home reloads. Other questions in the UI still take `y`.
- `R` asks for one line and runs `cairn agent send <id> -- '<text>'`. The reply text shows in the
  TUI's command log (`L`), as the command it ran; cairn's history keeps only its length.

`g i` jumps to the first Needs you row. Both sections hide while a filter is typed, and in the
picker (`cairn ui --pick`, `M-p`), which stays a project switcher.

Below them, one row per project: live/total windows (a conversation's own window counts as the
conversation), its most relevant 1–2 conversations (`●` waiting,
`◐` working, `·` idle, `○` stopped, with their age; `◆` important and `◇` open ones come right after the
live ones), git branch (`*` = uncommitted changes) and the
DevLog note. Conversations of no project file are grouped by the repository they ran in (the git
root of their working directory, else that directory): these *implicit* projects are rows marked
`~` in the windows column, newest first. Once you have a project file they sit after your projects
under one collapsed row, `~ other repos (n)` (`l` or `Enter` opens it and lists them indented; a
filter finds them inside it). A conversation recorded without a project whose directory lies in a
project's root or dirs shows under that project, so a promoted repository takes its conversations at
once. `Enter` on a repo opens its conversations; its only action is `cairn project add <id>
--root <dir> --template=shell` (palette, asks y/N), which promotes it. Conversations with no working
directory are under the last row, `— unassigned (n)`. Opening the UI imports the transcripts no
record holds yet in the background, newest first (`cairn web` does too, at start and on page loads,
at most every 30 s), and the strip says so while it runs (`importing 64/214 conversations… (claude
180 · codex 34)`); rows fill in as each batch lands. It reads the tools' files only and writes
conversation records only, like `cairn agent import`. It leaves alone a transcript in a directory
where a launch is still being identified, and does not reread a transcript that failed until it
changes. The DevLog parts (the daily in the strip, the note in a preview) show only with the notes
module on. The top strip counts waiting and working agents, config drift, the doctor's verdict
and today's MUST items (`today 2/3 MUST`, or `no daily → /day`). The preview (on the right from
160 columns, else right under the list) shows the
note's `Сейчас` / `Следующий шаг`, git status and the last conversation; on a conversation, the
end of its transcript. It refreshes by itself: at once when another `cairn` command changed
something (the change bus, see `cairn system poke`), and otherwise records every second, tmux every
2 s, git and the DevLog every 15 s.

| Key | Does |
|---|---|
| `Enter` | go there: switch to the project's session, resume the conversation (both close the popup) |
| `j` `k` `↑` `↓`, `gg` `G`, `Ctrl-D` `Ctrl-U` | move; top / bottom; half a page |
| `l` `→` / `h` `←` | expand a project into windows and conversations / collapse; open / close a detail |
| `/` | filter (fuzzy; project id first, then note and branch, then conversation titles, which are listed under their row; `jobwatch djinni` is a project word and a conversation word; `Esc` clears it, letters are keys again; a second `Esc` closes) |
| `n u` / `n c` / `n i` | new claude / codex / agy conversation in the project |
| `n a` | new conversation on an account: ←/→ tool, the account preselected by routing (`cairn agent new <tool> --project=<p> --now --account=<a>`) |
| `N` | open the project's DevLog note in `$EDITOR` |
| `r` · `a` · `d` | rename · switch account · archive (asks y/N; `cairn undo` brings it back); `a` starts with the `↷` account when routing suggests one. On a project row `r` renames the project (`cairn project rename`) and `d` archives it (`cairn project archive`, asks y/N) |
| `X` · `D` | on a conversation: restart its tool in its pane (`cairn agent restart`, the same conversation resumes; one that does not run is opened) · delete its record (`cairn agent rm`, undoable; the palette also has *delete with transcript*, `--purge`, which moves the transcript to cairn's trash). Both ask y/N |
| `w` · `W` · `s` | on a project: new window (asks its name; `cairn project window add`) · close a window (pick it, then y/N; `cairn project window rm`) · stop its tmux session (y/N; `cairn project stop --yes`, not undoable: `Enter`/`cairn open` starts it again). *Rename window* is in the palette |
| `e` | edit the project config (on Knowledge: the note) |
| `:` or `Ctrl-P` | palette: every action as "verb object" with its `cairn` command on the right. The essentials come first (go there, new conversation, rename, restart, windows, session, archive, delete), then the screens; the agent-config and host actions and screens last |
| `g d` `h` `t` `k` `c` `s` `o` `w` | jump to Doctor, History, Tasks, Knowledge, agent Config, Settings, hOst, Workspaces |
| `g a` (`:triage`) | triage every conversation: `Space` selects (`x` clears), `m` move, `r` rename, `*` important, `o` open, `d` archive, `u` unarchive; `Enter` in its filter keeps the filter (see the [agents guide](agents.md#triage)) |
| `Tab` `Shift-Tab` | next / previous tab (Tasks: Tasks, Conversations, Usage; a project's windows) |
| `J` `K` | scroll the preview or detail (a conversation's preview starts at its end and scrolls up from there) |
| `Ctrl-/` | toggle the preview (on by default from 120 columns) |
| `Ctrl-L` / `L` | refresh now (also what runs usage, staleness and the doctor probes) / command log: the last 200 commands with output and exit word (else a one-line toast) |
| `?` | help; type to search it |
| `q` `Esc` | back; on home, close. `Ctrl-C` quits (asks while a command runs) |

The same keys mean the same thing on every screen; actions without a key are in the palette. The
footer lists the everyday keys only; `?` and the palette list the control keys (`X D w W s`) too.
An action runs one of four ways: **run** in the background (output in the log), **handoff** (the UI
gives the terminal to the command, e.g. an editor or a `sudo` prompt, and comes back), **exec**
(`open` replaces the UI, so the popup closes), or **show** (the command is printed for you to run).
The strip names the tmux server when it is not the default (`--socket`, `CAIRN_TMUX_SOCKET`).

**Outside tmux** the UI runs as well (it reads without tmux). `Enter` on a conversation ends the UI
and resumes the conversation in this terminal, in its own directory: `cairn agent open <id>
--cwd=<dir>` (the preview and the log show that command). If that directory is gone, the footer
says so and the UI stays. A conversation bound to a tmux pane is attached to instead (`cairn agent
open <id>`, which runs `tmux attach`). A conversation without a project gets `cairn agent open <id>`,
which resumes it in its own directory anyway.
`NO_COLOR` turns colour off; truecolour is used when `COLORTERM=truecolor`.

## Web dashboard

`cairn web` serves the same screens on `127.0.0.1` until `Ctrl-C`; `cairn web service install`
keeps it running as a user service, and the [web guide](web.md) covers the app (home, triage,
accounts, the Commands panel with the exact command of every action). Flags: `--port N` (default
`ui.web.port`, `0` picks a free port; `ui.web.theme` is `dark` or `auto`), `--no-open`, `--read-only`, `--listen ADDR
--insecure-remote`. `cairn web --url` prints the URL of the running server with its token; a
second `cairn web` prints its address instead of starting another one.

`cairn web` prints its address, never the token (a service's output is the journal), and opens
the browser on a one-time launch code (`/?c=…`, single use, valid 60 seconds), so the token never
sits in the browser launcher's command line or in your history. `cairn web --url` prints the URL
with the token (`/?t=…`). Either one sets a cookie and redirects to a clean URL. Open
`cairn web --url`'s URL again if the browser loses it. Scripts can send `Authorization: Bearer <token>` to
`/api/v1/{status, plan, tasks, conversations, usage, knowledge, config/status, config/diff,
history, doctor, host/plan, settings}`: the same JSON as the CLI's `--json`.

An action in the browser first shows a preview: the command and what it would do (the plan, the
diff, the finish steps), produced by the command's own dry run. Confirming runs exactly what you
read; if the plan changed meanwhile it is refused ("The plan changed; review it again"). Steps that
cannot be undone (merge, push, PR, delete) need the task slug typed. The job page shows the output
live and has a Cancel button (same as `Ctrl-C`). One job runs at a time.

What the web never does; it shows the command to run in a terminal instead:

- approve trust (`cairn config trust`), and an undo that would give an approval back;
- a finish whose preview reports lost work or a blocker;
- anything with `--force`, `sudo` (host apply) or `--prune`;
- edits, adopt, restore and review (they need an editor or a terminal); open, resume, the note and an account login go to your tmux instead (see the [web guide](web.md)).

`--read-only` refuses every action (403). `--listen` on a non-loopback address needs
`--insecure-remote`, prints a warning, and is always read-only: there is no TLS, so the token
would cross the network in clear.

## Security, in short

1. It listens on loopback only, with a new random token per launch, kept in a 0600 file
   (`$XDG_RUNTIME_DIR/cairn/web.json`, else `$TMPDIR/cairn-<uid>/web.json`); without the token you get "Open the URL printed by cairn web --url".
2. Other websites in your browser cannot use it: the Host header must be its own address, and
   every action needs its own origin and a CSRF field; pages cannot be framed.
3. Everything shown comes from data as text: escaped in HTML, stripped of terminal escapes in the
   TUI. Pages load no script, style or font from anywhere else.
4. Secrets: transcripts, diffs, history and job output pass the redactor before they are shown;
   hub values are shown as references (`env GITHUB_TOKEN`), never resolved.
5. It does not protect against programs running as you: they can run `cairn` themselves.

## Changed elsewhere

A screen's actions remember the item as you saw it (a conversation's name, purpose, marks and
tags, archive, project, task, account and profile; a project's or `cairn.toml`'s file content). If the item changed since, in a terminal, by
an undo, a hook or a hand edit, the action writes nothing and the TUI footer says "changed in the
terminal — review and retry": the screens reload with the new state, the selection stays, and you
press the key again; the web job page says "changed elsewhere — reload and retry". Live state
written by hooks (working, waiting) does not count as a change. The same commands typed in a
terminal have no such check: the last one wins, and `cairn undo` brings the earlier state back.
Two commands never write over each other, checked or not: one that finds a file changed between
its read and its write writes nothing and exits 3 too (run it again).

Scripts get the same check: `cairn agent ls --json` and `cairn project ls --json` show each item's
`rev`; pass it back with the hidden `--expect-rev <rev>[,<rev>...]` (one per conversation id, in
the order given, ids only: a name is refused; a project's file for `sync`, `project archive|unarchive|rm|rename`, `project window add|rm|rename|mv`,
`project dir add|rm`, `project import --keep`
and `account default --project`, `cairn.toml` for `account default` without it and for
`settings`, whose `--json` shows its `rev`). A stale one
exits 3 with `cairn: changed elsewhere: <what>`:

```sh
rev=$(cairn agent ls --json | jq -r '.[] | select(.id=="01JX…") | .rev')
cairn agent name --expect-rev="$rev" 01JX… "fix login"   # exit 3 if it changed since
```

## History origin

Changes made from the UIs are recorded like CLI ones, with an `origin` field (`tui` or `web`; `tmux`
for renames taken in by the tmux hooks with `sync.adopt_tmux_renames`) in `cairn history --json`; CLI
changes have none. `cairn undo` treats them all the same.
