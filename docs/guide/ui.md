# Terminal UI and web dashboard guide

Both surfaces are the CLI with a screen: every key and button runs a `cairn` command, and the
footer (or the command block) shows which one. Nothing in them is missing from the CLI.

| You want to | You do | What happens |
|---|---|---|
| See what needs you | `cairn` (or `prefix C` in tmux) | opens on Tasks if an agent waits, else Workspaces |
| Act on it | select, press the key shown in the footer | footer shows `cairn task open fix-login`; it runs |
| Something risky | `f` on a task | the UI hands the terminal to `cairn task finish …`; its own prompt asks |
| Look around in a browser | `cairn web` | prints `http://127.0.0.1:<port>/?t=…`, opens `/?c=<one-time code>`; same screens |
| Go back | `cairn undo` (`u` on History) | the last change is reverted, as in the CLI |

## Terminal UI

`cairn` on a terminal opens it; `cairn ui [--screen S] [--project P]` picks the screen
(`workspaces`, `tasks`, `knowledge`, `config`, `host`, `history`, `doctor`, `settings`). Without a
terminal, `cairn` prints help as before. It needs at least 80×24.

As a tmux popup: `cairn ui --tmux-binding` prints the line to add to your `tmux.conf` (cairn never
edits it):

```
bind-key C display-popup -E -w 90% -h 85% -d "#{pane_current_path}" "cairn ui"
```

Keys (`?` lists them with the command behind each, on every screen):

- `1`–`8` or `Tab`/`Shift-Tab` screens; `[` `]` tabs (Tasks: Tasks, Conversations, Usage).
- `j` `k` `↑` `↓` move, `g` `G` top/bottom, `PgUp` `PgDn`; `Enter` detail, `Esc`/`h` back,
  `J` `K` scroll the detail; `t` shows a project's TOML.
- `/` filters the list (on Knowledge it runs `knowledge find`); `r` refreshes, and is what runs
  usage, staleness and the doctor probes (never on a timer).
- `L` the command log (the last 200 commands with their output and exit word); `q` or `Ctrl-C`
  quits (asks first while a command runs; `Ctrl-C` then stops it after the current step).
- Actions, shown in the footer for the selection: Workspaces `u` up, `p` plan, `a` apply, `o` open,
  `e` edit, `A` adopt, `C` capture; Tasks `n` new, `o` open, `R` resume, `v` review, `f` finish, `w`
  record, `x` archive; Knowledge `c` still true, `e` edit, `z` archive; Agent config `d` diff,
  `a` apply, `T` trust, `x` untrust, `A` adopt; Host `a` apply; History `u` undo, `R` restore.

Each action runs one of four ways:

- **run**: in the background; the output goes to the command log (`up`, `apply`, `undo`, …).
- **handoff**: the UI gives the terminal to the command and comes back when it ends. Anything that
  asks (finish, trust, edit, host apply with `sudo`) asks in its own prompt, exactly as in a shell.
- **exec**: `open` replaces the UI, so the popup closes and the client switches.
- **show**: the command is printed for you to run (used where the surface cannot run it).

The header names the tmux server when it is not the default (`--socket`, `CAIRN_TMUX_SOCKET`).

## Web dashboard

`cairn web` serves the same screens on `127.0.0.1` until `Ctrl-C`. Flags: `--port N` (default
`ui.web.port`, `0` picks a free port), `--no-open`, `--read-only`, `--listen ADDR
--insecure-remote`. `cairn web --url` prints the URL of the running server; a second `cairn web`
does the same instead of starting another one.

It prints a URL with the token (`/?t=…`) and opens the browser on a one-time launch code
(`/?c=…`, single use, valid 60 seconds), so the token never sits in the browser launcher's
command line or in your history. Either one sets a cookie and redirects to a clean URL. Open the
printed URL again if the browser loses it. Scripts can send `Authorization: Bearer <token>` to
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
- edits, adopt, restore, review and open (they need an editor or a terminal).

`--read-only` refuses every action (403). `--listen` on a non-loopback address needs
`--insecure-remote`, prints a warning, and is always read-only: there is no TLS, so the token
would cross the network in clear.

## Security, in short

1. It listens on loopback only, with a new random token per launch, kept in a 0600 file
   (`$XDG_RUNTIME_DIR/cairn/web.json`); without the token you get "Open the URL printed by cairn web".
2. Other websites in your browser cannot use it: the Host header must be its own address, and
   every action needs its own origin and a CSRF field; pages cannot be framed.
3. Everything shown comes from data as text: escaped in HTML, stripped of terminal escapes in the
   TUI. Pages load no script, style or font from anywhere else.
4. Secrets: transcripts, diffs, history and job output pass the redactor before they are shown;
   hub values are shown as references (`env GITHUB_TOKEN`), never resolved.
5. It does not protect against programs running as you: they can run `cairn` themselves.

## History origin

Changes made from the UIs are recorded like CLI ones, with an `origin` field (`tui` or `web`) in
`cairn history --json`; CLI changes have none. `cairn undo` treats them all the same.
