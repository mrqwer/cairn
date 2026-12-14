# Spec: ui — terminal UI and local web dashboard

Status: **design** · Module dirs: `internal/view/`, `internal/ui/term/`, `internal/ui/tui/`,
`internal/web/` (product dir `ui/`) · Depends on: engine (1), agents (2), knowledge (3),
confighub (4), foundation (`internal/ui`, history, doctor) · Date: 2026-12-09

The owner opted out of design Q&A for this project. Every call made without him is marked
**Ruling:** with a one-line reason; the review checks the rulings first.

## 1. Intent

The CLI already does everything; what it lacks is a place to *see* it. A developer with ten
projects, five agents and a config hub wants one screen that answers "what is happening, what
needs me, what can I do" (principle 15) and gets him there in one key. cairn gets two such
screens — a terminal UI opened as a tmux popup (`cairn ui`) and a local web dashboard (`cairn
web`) — both thin views over the same Go read models the CLI's `--json` uses, and both run
writes *as the CLI*. Nothing exists only in a UI (D5); both share one design system (D8).

## 2. Goals

1. `cairn` on a terminal (or the popup key) shows what waits for the user within 150 ms.
2. Every screen of `docs/ui-prototype.html` exists in both surfaces with the same
   information architecture, wording and tokens (§7), backed by real data.
3. Every action in a UI is a cairn command; the UI shows that exact command before it runs
   and its output after, in the command log.
4. A write from a UI has the CLI's semantics exactly: same locks, prompts, refusals, history
   events and exit codes — because it *is* the CLI (§6).
5. No approval of executable content (confighub §12, task setup) is ever given from the web,
   or by one key in the terminal without the full content on screen.
6. No secret value, no terminal escape and no unescaped HTML reaches either surface.
7. No new module dependency; no network; no build step outside `go build`.

## 3. Non-goals and anti-goals

- Non-goal: remote or multi-user server, accounts, TLS, mobile app, desktop app, browser
  extension, notifications (agents M3+), a daemon (both UIs embed the engine like the CLI).
- Non-goal (U1–U4): editing layouts, settings or the host sleep delay with form controls;
  the prototype's pane editor and sliders need CLI verbs first (U5, §15).
- Non-goal: a merged global search over notes and conversations (knowledge §16 question).
  **Ruling:** `/` filters within the current screen, because "project, task, agent" stay
  three nouns and a merged ranking is a new concept to learn (principle 14).
- Anti-goal: a UI-only feature, a UI-only state word, or a UI writing a file itself.
- Anti-goal: a raw argv from the browser; running `sudo`; approving trust from the web.
- Anti-goal: parsing a tool's private files to fill a screen when a cairn command has it.

## 3a. How it feels to use

| You want to | You do | What happens |
|---|---|---|
| See what needs you | `cairn` (or `prefix C` in tmux) | popup opens on Tasks if an agent waits, else Workspaces |
| Act on it | select, press the key shown in the footer | footer shows `cairn task open fix-login`; it runs |
| Something risky | `f` on a task | popup hands the terminal to `cairn task finish …`; its own prompt asks |
| Look around in a browser | `cairn web` | prints `http://127.0.0.1:<port>/?t=…`, opens `/?c=<one-time code>`; same screens |
| Go back | `cairn undo` (`u` on History) | the last change is reverted, as in the CLI |

No new noun: the UIs are "the same commands, with a screen".

## 4. Concepts and architecture

```
            internal/view  (read models + actions; plain Go data; all wording)
              ▲  loads via engine packages (workspace, reconcile, tmux snapshot, conv,
              │  task, knowledge, confighub, history, doctor, host)
  CLI --json ─┤  (the DTOs move here; the CLI encodes them)
  TUI  ───────┤  internal/ui/tui → internal/ui/term (raw terminal, cells, keys)
  web  ───────┘  internal/web → html/template + embedded static, JSON API, SSE
  writes (TUI, web): internal/view/run → child process: <cairn binary> <argv>
```

- **Screen model.** `view.Load(ctx, Source, ScreenID, Params) (Screen, error)` returns plain
  data: title, subtitle, the Now line (§5.1), rows with `State{Word, Tone}`, details,
  problems (load errors with fix), `Actions` and `LoadedAt`. `Tone` is `ok | warn | crit |
  info | idle`, the prototype's pill classes. Both surfaces render a `Screen`; neither
  computes a state, a count or a sentence.
  **Ruling:** all user-facing strings live in `internal/view`, because two copies of the
  wording drift and D8 asks for one design.
- **DTOs.** The structs behind each `--json` (`statusJSON`, `agentsStatus`, `taskRow`, `lsJSON`,
  `usageJSON`, `knowledgeJSON`, `hubStatusJSON`, `applyJSON`, `jsonResult` …) and the code
  that fills them move from `internal/cli` to `internal/view`; the CLI encodes them, the web
  serves them, the screen models are built from them. **Ruling:** move, not duplicate, because
  a second builder of "what is the state" is the drift D5 forbids. Gate: every `--json` output
  is byte-identical before and after the move (golden corpus, U0).
- **Action.** `{ID, Label, Key, Argv, Mode, Preview, NotUndoable, Web, Disabled}`. `Argv` is the
  cairn arguments (`["apply","api"]`); `Mode` is §6; `Preview` names the read command whose
  JSON a web confirmation shows; `Disabled` is the reason shown instead of running.
- **Source** is an interface over the loaders so screens are tested with fakes; the real
  one reuses `loadWorkspace`, `loadAgents`, `loadKnowledge`, `loadHub` (moved with the DTOs).

## 5. Screens

Nav order follows the prototype; Agent config is added. Numbers are the TUI keys.

| # | Screen | Prototype | Read from (as the CLI) |
|---|---|---|---|
| 1 | Workspaces (+ project detail) | Workspaces | `status`, `plan --json`, `capture --list` |
| 2 | Tasks (tabs: Tasks, Conversations, Usage) | Tasks | `task ls`, `agents ls`, `agents usage` |
| 3 | Knowledge | Knowledge | `knowledge ls/find/show/status` |
| 4 | Agent config | — (new) | `config status`, `config diff`, `config trust ls` |
| 5 | Host · 6 History · 7 Doctor · 8 Settings | same | `host plan`, `history`, `doctor`, `config explain` |

**Ruling:** Agent config sits after Knowledge, because both are AI-side state and the
prototype order of the rest is kept. **Ruling:** the prototype's "Try it" box, demo banner,
Russian explainer rail and `built/mock` tags are demo-only and dropped; the rail's purpose
(which command does this) is served by the footer and the command log.

- **Web digests of actions without a preview** (new task, resume, archive, knowledge confirm
  and archive, untrust) cover only their argv: the page shows the command, and a change of
  state between the page and the confirmation cannot be detected for them. The confirmation
  still needs a page shown by this server, once.

### 5.1 Frame (every screen)

```
 cairn  1 Workspaces 2 Tasks 3 Knowledge 4 Agent config 5 Host 6 History 7 Doctor 8 Settings
 2 waiting for you · 3 working · 1 project to apply · doctor: needs attention (2 min ago)
 Workspaces   One project is one tmux session, described in one small file.
 ───────────────────────────────────────────────────────────────────────────────────────
 PROJECT          SESSION     LAYOUT                  STATE
▌api  ~/code/api  api         3 windows, 5 panes      ● 1 to apply
 web  ~/code/web  web         2 windows, 4 panes      ● in sync
 ── Command log ─────────────────────────────────────────────────────────────────────────
 $ cairn plan api
 + respawn-pane  api/server/server  (exit 1, restart=on-failure)
 u up · p plan · a apply · o open · e edit · / filter · ? help         cairn apply api
```

- **Now line** (both surfaces, every screen): waiting and working agents, projects to apply,
  session-lost tasks, stale notes, config items needing attention, last doctor verdict with
  age. Each part is a link/key to its screen; empty parts are left out; nothing pending reads
  `all quiet`. **Ruling:** a line, not a home screen, because the prototype has no home and
  principle 14 wants "what needs you" everywhere.
- **Start screen:** Tasks when any conversation is `waiting`, else Workspaces; `cairn ui
  --screen <name>` overrides. The web root redirects the same way.
- **Footer** (TUI) / action bar (web): the selected row's actions and, right-aligned, the exact
  command of the default action. The command log (TUI 6 lines, `L` hides; web docked panel as
  prototype `.term`) holds the last 200 entries of this UI process: `$ cairn …`, output lines,
  `exit N`. It is memory only; `history.jsonl` stays the record (principle 4).

### 5.2 Workspaces

Prototype table (Project · Session · Layout · State) and "Not managed by cairn" panel.
Project states and words exactly as the prototype: `missing` (crit), `N to apply` (warn),
`in sync, N stopped` (idle), `in sync` (ok); a load error is `invalid` (crit) with the fix.
Project detail: window tabs, the split tree drawn as boxes (TUI: box-drawing; pane shows title,
command, `running | exited N | not created`, restart policy), the Plan panel (`+ create-pane`,
`↻ respawn-pane`, `· report-extra … not touched`; empty: "Nothing to do. tmux matches the
config."), and the config file (path; `t` shows the TOML).

| Key | Action | Command | TUI | Web |
|---|---|---|---|---|
| `u` | Run cairn up | `cairn up` | run | confirm (plan of all) |
| `p` / `a` | Plan / Apply N changes | `cairn plan P` / `cairn apply P` | run | read / confirm |
| `o` | Open in terminal | `cairn open P` | exec | show |
| `e` | Edit project file | `cairn project edit P` | handoff | show |
| `A` / `C` | Adopt / Capture config (unmanaged) | `cairn adopt S` / `cairn capture S` | handoff / run | show / read |

`apply --prune` is never offered as a key; the plan line names the command (handoff/show).

### 5.3 Tasks

Tab **Tasks** (prototype list + detail): title, pill, `agent · project · worktree|main
checkout · age`. Detail: Agent, Project, Checkout (`path (branch)`), Conversations, Changed
files, last 20 lines of the newest conversation (§5.3a), actions. Task pill, derived in `view`:

| Condition (first match) | Word | Tone |
|---|---|---|
| a conversation is `waiting` | waiting for you | warn |
| project session missing and task open | session lost | crit |
| a conversation is `working` / `starting` | working | info |
| status `review` | in review | info |
| status `done` / `abandoned` | done / abandoned | ok / idle |
| open, nothing live | stopped | idle |

Tab **Conversations**: `agents ls` (name, tool, project, task, state word as agents uses it,
`!` risky mark spelled out as "permission checks off"). Tab **Usage**: `agents usage --by
project`, loaded on demand (`r`; it runs `ccusage` up to 30 s), every figure labelled
"estimate".

| Key | Action | Command | TUI | Web |
|---|---|---|---|---|
| `n` | New task | `cairn task new "T" --project P --tool X --worktree\|--here` | form → handoff | form → confirm |
| `o` / `R` | Open / Resume conversation | `cairn task open T` / `cairn agents resume C` | exec / run | show / confirm |
| `v` | Review diff | `cairn task review T` | handoff | show |
| `f` | Finish | `cairn task finish T --merge\|--pr\|--abandon` | handoff | confirm (U4) |
| `w` | Write record | `cairn task record T --edit` | handoff | show |
| `x` | Archive conversation | `cairn agents archive C` | run | confirm |

- §5.3a **Transcript tail.** **Ruling:** shown only through a new read command `cairn agents
  show <id> [--tail N] [--json]` (U0) that reuses the search index's transcript reader and
  redaction, because the prototype shows it and D5 forbids a UI-only reader. ≤ 200 lines,
  ≤ 64 KiB, each line `index.Redact` then `ui.SafeLine`.
- The prototype's finish-record gate panel maps to `cairn task record`; the gate runs in the
  CLI. **Ruling:** the UIs do not edit the record text in a form (U1–U4), because the CLI's
  gate and `$EDITOR` flow already exist and a second editor is a second gate.

### 5.4 Knowledge

Prototype search box, type chips `all · decision · runbook · how-to · record · incident ·
note` (prototype "task record" becomes `record`, the real type), list (title, `check` warn pill
when stale, `type · project`), detail: body (redacted as `knowledge show --json`), "Anchored
to" with each anchor's state word and `why`, stale banner "Check if still true: <why>".
Help text uses `knowledge find` / `knowledge status` (knowledge §16).

| Key | Action | Command | TUI | Web |
|---|---|---|---|---|
| `/` | Search notes and anchors | `cairn knowledge find W --json` | read | read |
| `c` | Still true | `cairn knowledge confirm N` | run | confirm |
| `e` | Edit | `cairn knowledge edit N` | handoff | show |
| `z` | Archive | `cairn knowledge archive N` | run | confirm |

### 5.5 Agent config (new)

List: one row per item (`mcp.github`), tools as small pills with the confighub state word
(§9 of confighub, verbatim: `in-sync`, `pending`, `edited`, `missing`, `conflict`, `untrusted`,
`proposed`, `unsupported`, `malformed`, `read-only`, `symlinked`, `too-large`,
`outside-roots`). Tones: `in-sync` ok; `pending` info; `unsupported` idle; `malformed`,
`outside-roots` and a corrupt inventory crit; the rest warn. Detail: per rendering the target
path, key, ownership, trusted yes/no, the redacted diff in a code block, the fix line.

| Key | Action | Command | TUI | Web |
|---|---|---|---|---|
| `d` | Diff | `cairn config diff I` | read | read |
| `a` | Apply | `cairn config apply [--item I]` | handoff | confirm (`--yes`) |
| `T` | Trust | `cairn config trust I [--from-repo]` | handoff | show + preview |
| `x` | Untrust | `cairn config untrust I` | run | confirm |
| `A` | Adopt | `cairn config adopt` | handoff | show |

- **Ruling:** trust is never given from the web, because approval is "a human act at a
  terminal" in confighub §12 and a browser tab is reachable by other origins; the page shows
  the exact content from `cairn config trust I --preview --json` (new, U0: what the prompt
  would show, approves nothing) and the command to run.
- Web `config apply` runs with `--yes`, which never trusts (confighub §12): untrusted items are
  skipped and the result reads "partly done" (exit 4) with the trust command per item.

### 5.6 Host, History, Doctor, Settings

- **Host** (prototype): sleep policy as a definition list, checks list (pill, title, evidence,
  `fix:`), "Files cairn would write" with each path and body from `cairn host plan --json`
  (U0). Apply needs root: **Ruling:** the TUI offers `cairn host apply` only as handoff (sudo
  asks in the real terminal) and the web shows the command, because no UI holds or asks for a
  password. The slider is read-only text until U5.
- **History** (prototype ops list): time, summary, `undone` idle pill, `latest` info pill;
  `Enter` shows `cairn history show <id>` (redacted). `u` undo selected (`cairn undo <id>`):
  TUI run, web confirm; an undo that gives approvals back (`RegrantedByUndo`) is handoff in the
  TUI and refused on the web, as the CLI refuses it without a terminal. Restore is handoff /
  show. Subtitle verbatim: "Every config change is recorded. Undo restores the file as it was.
  Undo changes config only; run apply afterwards."
- **Doctor** (prototype): header pill `all ok | needs attention | broken`, checks with `fix:`.
  Read-only, as the prototype says: `Enter` jumps to the screen that has the fixing action, or
  shows the command. Probes run on entry and on `r`, never on a timer; the result is kept with
  its age.
- **Settings** (prototype fields): each key with effective value, layer (`default | changed`
  tag as prototype) and the file that set it, from `cairn config explain`. Read-only; the hint
  under each field is the prototype's sentence.

### 5.7 States and wording

| State | TUI | Web |
|---|---|---|
| loading (> 150 ms) | `Loading <screen>…` in the list area | same text, `aria-busy` |
| empty | the screen's sentence + the command that fills it | same |
| error | crit pill `error`, one-line message, `fix: <command>` | same |
| partial | rows shown; problems listed above them | same |
| stale data | `as of 12:04:31` after a failed refresh | same |
| busy (a job runs) | footer `running: cairn apply api · Ctrl-C stops after this step` | job panel |

Empty sentences, e.g. Workspaces: "No projects yet. Add one: cairn project add <id> --root
<dir>"; Tasks: "No tasks. Start one: cairn task new \"<what to do>\""; Knowledge: "No notes in
<root>. Finished tasks leave records here." Wording rules (principle 16): sentence case, verb
first on buttons, state words exactly as the CLI prints them, no exclamation marks, relative
time in lists and absolute time in details, every warning ends with the fixing command.

## 6. Running actions

- **Writes are the CLI.** **Ruling:** a UI action runs the cairn binary as a child process with
  `Action.Argv`, not an in-process call, because then locks, prompts, refusals, history and
  exit codes are identical by construction and the shown command is literally what ran.
  Cost: ~30 ms per action, irrelevant for writes. Reads stay in process (§4) for speed.
- **Binary.** Resolved once at start (`os.Executable` + `EvalSymlinks`, file identity kept);
  re-checked before each run; changed → refuse "cairn was updated; restart cairn ui".
- **Environment.** The UI's own, plus `CAIRN_TMUX_SOCKET` set to the socket the UI resolved,
  `NO_COLOR=1` (run mode), and `CAIRN_ORIGIN=tui|web`, which history records in a new optional
  `origin` field of the event (principle 4: who changed it).

| Mode | TUI | Web |
|---|---|---|
| read | in process; result in the screen | in process |
| run | stdin `/dev/null`, output to the command log, UI stays | job page (§8.4) |
| handoff | leave the alt screen, run attached to the terminal, "Press any key to return" | — (shown as `show`) |
| exec | restore the terminal and `exec` the command; the popup closes | — |
| confirm | — | preview page, then run with `--yes` |
| show | footer/log shows the command; nothing runs | copyable command block |

- **Ruling (TUI):** every command that can prompt runs as handoff, so the CLI's own prompt
  (showing every step, the exact trust content, not-undoable marks) is the confirmation; the
  TUI never re-implements a question. Commands that never prompt run in the background.
- **Ruling (web):** the web may do exactly what a script may do with `--yes`; what the CLI
  reserves for a terminal (trust, approvals given back by undo, repo setup approval, `--force`
  that lets work go, `sudo`) stays on a terminal. Stdin is `/dev/null`, so the CLI enforces this
  itself; the allowlist (§8.4) makes it visible before running.
- **Exit codes** are shown as words: 0 `done`, 1 `failed` (stderr shown), 3 `differences
  found`, 4 `partly done` (skipped targets listed), 130 `interrupted`; others `exit N`.
- **One job at a time** per UI process; other actions show "busy: <command>". Cancel sends
  SIGINT to the child's process group; the CLI finishes its current step (as Ctrl-C does).
- Output captured ≤ 1 MiB per job (then "output truncated"), every line `index.Redact` then
  `ui.SafeLine` before display.

## 7. Design system (D8, principle 15)

- **Source of truth:** the prototype's CSS tokens and components. `internal/web/static/cairn.css`
  is the prototype stylesheet minus demo-only rules (`.try`, `.tour*`, `.demo`, `.tourbtn`),
  inline `style=` attributes moved to classes (CSP, §8.3), and fonts as below.
- **Colour tokens** (web, exact values from the prototype, light and dark via
  `prefers-color-scheme` plus `data-theme` override): `--bg --surface --surface2 --line --line2
  --fg --muted --faint --accent --accent-soft --ok(-soft) --warn(-soft) --crit(-soft) --term-*`.
- **Fonts. Ruling:** system stacks only (`system-ui …`, `ui-monospace …`, the prototype's
  fallbacks), no IBM Plex download or embed, because the dashboard must work offline and
  the stacks are already the prototype's fallback.
- **TUI colour. Ruling:** the 16 ANSI colours, mapped ok=green, warn=yellow, crit=red,
  info/accent=blue, muted=dim, selection=reverse, never truecolor hex, because the user's
  terminal theme owns contrast and light/dark. `NO_COLOR` keeps bold, reverse and all words.
- **Type and spacing:** web as prototype (14 px body, 12.5 px mono, 22 px h1; spacing 2–26 px
  steps as written). TUI: one blank column of gutter, one rule line between header and body,
  list|detail split 55/45 (prototype `.cols` 1.3fr/1fr) from 120 columns, stacked below.
- **No colour-only meaning:** every pill has its word; dots are decoration; the TUI selection
  has a `▌` bar as well as reverse video.
- **Motion:** none in the TUI; web only the prototype's hover/focus, off under
  `prefers-reduced-motion`.
- **Keyboard model, shared:** the same keys in both surfaces (web shortcuts are inactive while a
  text field has focus); `?` lists them with their commands.

| Global key | Action |
|---|---|
| `1`–`8`, `Tab`/`Shift-Tab` | screen; next/previous screen |
| `j`/`k`, `↑`/`↓`, `g`/`G`, `PgUp`/`PgDn` | move; top/bottom; page |
| `Enter` / `Esc` or `h` | open detail / back |
| `/` · `r` · `L` · `?` | filter · refresh · command log · help |
| `q`, `Ctrl-C` | quit (TUI; a running job is asked about first) |

## 8. Implementation

### 8.1 Terminal layer (`internal/ui/term`)

**Ruling:** own renderer on stdlib + `golang.org/x/sys/unix` (already a dependency), no
bubbletea/tcell, because the screens are lists, tables, text views, tabs, one input line and
dialogs (~2 000 lines), while bubbletea + lipgloss pulls about ten modules into a binary that
manages the user's secrets-adjacent config; the effort is bounded and goldens pin it.

- Raw mode with `IoctlGetTermios`/`IoctlSetTermios` (cfmakeraw flags), alt screen `?1049`,
  hidden cursor, bracketed paste `?2004` (filter input), synchronized output `?2026` around each
  frame. Restored on quit, error, panic (deferred recover), SIGINT/SIGTERM/SIGHUP; Ctrl-Z
  restores, stops, and redraws on SIGCONT; SIGWINCH redraws fully.
- Input: UTF-8 and CSI/SS3 decoding (arrows, Home/End, PgUp/PgDn, `CSI Z`), lone Esc after
  25 ms; mouse and the kitty keyboard protocol are not requested.
- Output: cell buffers (grapheme's first rune, width, style), row diff, one `write` per frame,
  ≤ 30 frames/s, SGR from the 16-colour set only.
- **Width:** a compact East-Asian-Wide/emoji range table (Unicode 15.1, committed, tested) plus
  stdlib `unicode.Mn/Me/Cf` as zero width. `ui.Pad`/`Truncate` switch from rune count to this
  width (fixes CLI tables with CJK or emoji too).
- Every string from data passes `ui.SafeLine` (or `SafeText` in text views) before it reaches
  a cell; the renderer additionally drops any rune < 0x20 it is handed (defence in depth).
- Minimum 80×24; smaller shows "Make the window at least 80×24". `TERM=dumb` or no TTY:
  `cairn ui` exits 1 "cairn ui needs a terminal".

### 8.2 TUI (`internal/ui/tui`) and tmux popup

- `cairn` with no arguments: TUI when stdin and stdout are terminals, else help as today.
- `cairn ui [--screen S] [--project P]`; `cairn ui --tmux-binding` prints the line to add:
  `bind-key C display-popup -E -w 90% -h 85% -d "#{pane_current_path}" "cairn ui"`.
  **Ruling:** printed, not written into the user's `tmux.conf`, because cairn never edits it
  (principle 11); the generated `cairn.conf` of engine §8 will carry it once it exists.
- Socket resolution is the CLI's (`--socket`, `CAIRN_TMUX_SOCKET`, default); a non-default server
  is named in the header.
- `exec` actions (`open`) end the TUI and exec `cairn open P` in place so the popup closes and
  the client switches.

### 8.3 Web server (`internal/web`)

`cairn web [--port N] [--no-open] [--read-only] [--listen ADDR --insecure-remote]`;
`cairn web --url` prints the running server's URL. Foreground; Ctrl-C stops it.

- **Bind:** `127.0.0.1`, port from `--port`, else `ui.web.port` (new key, default `0` =
  random). `[::1]` allowed. Any other address needs `--insecure-remote`, prints a warning to
  stderr, and forces `--read-only`. **Ruling:** remote means read-only, because there is no
  TLS and the token would cross the network in clear.
- **Single instance:** `$XDG_RUNTIME_DIR/cairn/web.json` (0600: pid, port, token, started,
  listen, read-only), checked and written under a lock on `web.lock` beside it. A server is
  live when its pid exists and a Bearer `GET /api/v1/status` with its token answers 200 with
  cairn's CSP (a reused pid and port are not mistaken for it); anything else is a stale file
  and is replaced. A second `cairn web` against a live server prints that URL and exits 0 when
  its `--read-only`, `--listen` and `--port` (those given) match; otherwise it refuses, naming
  how the running server runs.
- **Token:** 32 random bytes, base64url, per launch. `/?t=<token>` sets cookie `cairn_<port>`
  (HttpOnly, SameSite=Strict, Path=/) and redirects 303 to strip it from the URL; API clients
  may send `Authorization: Bearer <token>`. Compared in constant time. Missing or wrong: 401
  with a page saying "Open the URL printed by cairn web --url", nothing else.
- **Launch code. Ruling:** the token URL is only printed to the terminal (and by `--url`).
  The browser launcher gets `/?c=<code>` instead: 32 random bytes, single use, valid 60 s;
  redeeming it sets the same cookie and redirects 303 to `/`. A launcher's argv is readable by
  every local user (`/proc/<pid>/cmdline`, kept for the whole session by a browser it starts)
  and lands in browser history, so it must never hold the token.
- **Host check:** `Host` must be exactly `127.0.0.1:<port>`, `localhost:<port>` or
  `[::1]:<port>`, else 421 (DNS rebinding).
- **Origin + CSRF:** every POST needs `Origin` equal to the server's own origin (missing → 403),
  `Sec-Fetch-Site` absent or `same-origin`, and a CSRF field equal to HMAC-SHA256(token,
  "csrf"); writes are POST only; GET never changes anything.
- **Headers on every response:** `Content-Security-Policy: default-src 'none'; script-src
  'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'self';
  frame-ancestors 'none'; base-uri 'none'`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: same-origin` (header and page meta tag), `Cross-Origin-Opener-Policy: same-origin`,
  `Cross-Origin-Resource-Policy: same-origin`, `Cache-Control: no-store` (hashed static: 1 year).
  **Ruling (amended):** `same-origin`, not `no-referrer`: under `no-referrer` a browser's form
  POST sends `Origin: null` (Fetch spec), which the Origin check must refuse, so no action
  could ever run. `same-origin` still sends no Referer to any other site, and token URLs
  are redirected away before a page loads. `Origin: null` stays refused whatever
  `Sec-Fetch-Site` says: an opaque origin is never this server's.
- **Limits:** request body ≤ 64 KiB, headers ≤ 16 KiB, `ReadHeaderTimeout` 5 s, idle 60 s,
  ≤ 32 concurrent requests.
- **Rendering. Ruling:** server-rendered `html/template` pages, with one embedded vanilla
  `cairn.js` (≤ 400 lines, no eval, no inline handlers) for live refresh, shortcuts and the
  theme switch, because templates escape by context, there is no Node build, and every read
  and confirm page then works without JS. Data never becomes `template.HTML` (a test fails on
  any use outside one reviewed file).
- **Static:** `go:embed` of `static/` (CSS, JS, the cairn mark SVG); total ≤ 60 KiB
  uncompressed; file names carry a content hash; no CDN, font or external URL anywhere.

### 8.4 Web routes

| Route | Purpose |
|---|---|
| `GET /{screen}[/{id}]` | page; `?frag=main` returns the main fragment for live swap |
| `GET /api/v1/{name}` | the CLI `--json` DTO, unchanged (`status`, `plan`, `tasks`, `conversations`, `usage`, `knowledge`, `config/status`, `config/diff`, `history`, `doctor`, `host/plan`, `settings`) |
| `GET /events` | SSE: `event: changed` with the screens whose data changed; heartbeat 25 s |
| `GET /actions/{id}?…` | preview page: the command, its `Preview` JSON rendered (plan, diff, finish steps), digest |
| `POST /actions/{id}` | run after confirm (`csrf`, `digest`, typed slug for not-undoable) → 303 `/jobs/{n}` |
| `GET /jobs/{n}`, `POST /jobs/{n}/cancel` | live output, exit word; cancel = SIGINT |

- **Allowlist:** `{id}` is one of the actions with `Web != show` in §5; parameters are typed
  (project and task ids through the CLI's `checkID`, note refs and item ids through their
  parsers, titles ≤ 200 runes, no leading `-`, a `--` inserted before free text). The server
  builds the argv; the browser never sends one.
- **Digest:** the preview stores sha256 of the preview JSON; the POST re-runs the preview and
  refuses "The plan changed; review it again" on mismatch, so the user runs what he read.
- **Not undoable** steps (merge, push, PR, native delete) are marked crit and need the task
  slug typed; the default button is "Back".
- JSON errors: `{"error": "...", "fix": "..."}` with 4xx/5xx. `/api/v1` changes are additive.

## 9. Live updates and performance

**Ruling:** polling of a small watch set, not inotify or a daemon, because it is crash-only,
works on synced and network directories, and costs a few `stat` calls a second.

| Watch | Interval | Recomputes |
|---|---|---|
| `projects/*.toml` dir, `history.jsonl` | 1 s (stat) | Workspaces plan, History |
| agents records and events dirs, tasks dir | 1 s (stat) | Tasks, Now line |
| tmux snapshot (one `list-panes -a`) | 2 s, only while Workspaces or a task detail is open | Workspaces |
| hub files, `managed.json`, `trust.json` | 2 s (stat) | Agent config |
| knowledge root (dir mtimes, depth 2) | 5 s | Knowledge |
| doctor, usage, knowledge staleness | on entry and `r` only | their screens |

- The web runs one poller for all clients and none when no client is connected; ≤ 8 SSE
  clients (the oldest is closed), the client falls back to a 10 s fragment poll.
- Budgets on the reference data set (30 projects, 150 panes, 500 conversations, 2 000 notes,
  200 hub items × 3 tools, warm caches):

| Measure | Budget |
|---|---|
| `cairn` to first TUI frame | ≤ 150 ms |
| key to redrawn frame | ≤ 16 ms; idle CPU < 0.5 %; RSS ≤ 40 MB |
| `cairn web` ready / page server time | ≤ 300 ms / ≤ 100 ms (doctor and usage excluded) |
| page HTML / static total | ≤ 150 KiB / ≤ 60 KiB |
| web idle with no client | 0 polls; RSS ≤ 50 MB |

- **Bounded** (principle 10): lists render only visible rows; history loads 200 events, `n`
  more; knowledge lists page by 500; command log 200 entries; job output 1 MiB; at most one
  doctor or usage run in flight.
- **Offline:** no network access in either surface; opening the browser uses `xdg-open` with
  the one-time launch URL when present (`--no-open` skips), else the URL is only printed.

## 10. Safety

- **Threat model.** Protected against: other web origins in the user's browser (CSRF, DNS
  rebinding, framing), other local users (token, 0600 runtime file, loopback bind), hostile
  content in transcripts, file names, repo files, notes and tool output (escaping, SafeText).
  Not protected against: code running as the same user, which can run cairn itself.
- **Cookies across ports.** Browsers share cookies between the ports of one host, so any HTTP
  service on this machine (or script injected into one) can set `cairn_<port>`. A planted
  value never authenticates (it is not the token, and every sent value is checked, so it cannot
  shadow the real one). It can log the user out by overwriting the cookie (he opens the printed
  URL again), and a cookie bomb over the header limit makes every request 431 until he clears
  the host's cookies. Plain http has no fix (`__Host-` needs `Secure`); accepted.
- **Slow clients:** every refusal closes the connection without reading the body, and a body
  must arrive within 10 s (408), so stalled uploads hold neither a connection nor one of the
  32 request slots.
- **Secrets:** DTOs carry references, never values (`env GITHUB_TOKEN`, `secret_cmd pass show
  docs`); free text from transcripts, diffs, history and job output passes `index.Redact`
  before it leaves `internal/view`. History snapshots are never rendered unredacted
  (confighub §8.3).
- **Terminal:** every data string through `ui.SafeLine`/`SafeText` (§8.1); job output too.
- **Web:** contextual escaping, CSP without `unsafe-inline`, no `javascript:` or data URLs from
  data (links are built from ids by the server), JSON with `application/json` only.
- **Confirmation parity:** the TUI's handoff and the web's `--yes` path never weaken a CLI
  confirmation: anything the CLI asks on a terminal is either asked by the CLI itself (TUI) or
  refused (web).
- **Trust display:** a trust approval always happens in the CLI prompt, which shows the exact
  argv, env names, target and repo file (confighub §12); the web preview shows the same text
  from `--preview` and says where to approve.

## 11. CLI additions (U0)

```
cairn                                   # on a terminal: the TUI
cairn ui [--screen S] [--project P] | --tmux-binding
cairn web [--port N] [--no-open] [--read-only] [--listen A --insecure-remote] | --url
cairn agents show <id> [--tail N] [--json]
cairn config trust <item> --preview [--json]       # what the prompt shows; approves nothing
cairn task finish <task> --merge|--pr|--abandon --dry-run [--json]
--json on: history, history show, host plan, project ls, capture --list, tmux service status
```

New config key: `ui.web.port` (int, default 0) in `defaults.toml`, so `config explain` knows it.

## 12. Testing

- **Isolation:** temp `HOME` and `XDG_*` per test; tmux only on a private server (`tmux -S
  <tempdir>/sock -f /dev/null`), killed afterwards; a helper fails the test if `TMUX` or a
  default socket would be used. No test runs real `claude`/`codex`/`agy`/`ccusage`/`sudo`.
- **JSON parity (U0):** goldens of every `--json` output captured before the DTO move;
  byte-identical after.
- **View models:** each screen from fake Sources: state derivations (§5.3 table, confighub
  tones), Now line, action enablement and `Disabled` reasons, empty/error/partial states.
- **TUI goldens:** frames rendered into the cell buffer and dumped as text plus a style layer,
  at 80×24, 120×40 and 200×50, colour and `NO_COLOR`, per screen and state; `-update` rewrites.
  Key-sequence tests drive the model (no terminal) and compare frames.
- **Terminal layer:** key decoder corpus (split reads, lone Esc, paste with escapes), width
  table samples (CJK, emoji, ZWJ, combining), restore-on-panic via a pty from `x/sys/unix`.
- **e2e:** `cairn ui` inside a pane of the private tmux server, driven by `send-keys`, asserted
  with `capture-pane -p`: navigate, filter, run `plan`, handoff to a fake prompting command and
  return, `exec` open. `cairn web --no-open --port 0` against a temp home, driven by `net/http`.
- **Web security:** wrong Host → 421; no/wrong token → 401 on pages, API and SSE; `?t=` → 303 +
  cookie and token gone from `Location`; a launch code works once and not after 60 s, and the
  launcher's argv never holds the token; a stalled body is answered or closed within its
  deadline and frees its slot; POST without Origin, foreign Origin, cross-site
  `Sec-Fetch-Site` or bad CSRF → 403; CSP and the other headers on every route including
  errors; unknown action, extra parameter, id with leading `-` or `/` → 400; digest mismatch →
  409; `--insecure-remote` → every POST 403; non-loopback without the flag → refuses to start.
- **Content corpus:** names, titles, notes, transcripts and diffs containing `<script>`,
  `"><img onerror=…>`, `javascript:`, CSI/OSC 52/C1 sequences, bidi overrides, NUL and invalid
  UTF-8 rendered in TUI frames, HTML and JSON: escaped or stripped, never active.
- **Secret corpus:** known token patterns planted in a hub literal, a transcript, a history
  snapshot and job output; no screen, page, API response or log contains them.
- **Contrast:** a test parses the token values from `cairn.css` and asserts ≥ 4.5:1 for
  `--fg`, `--muted` and every status colour on `--surface` and its `-soft` background, light
  and dark.
- **Budgets:** benchmarks of §9 on a generated reference data set, run in CI with 2× slack.

## 13. Review focus — inputs most likely to bite

1. Tiny or resized terminals mid-dialog; a popup closed while a handoff runs; Ctrl-Z in a popup.
2. CJK, emoji and combining marks in project names, note titles and branch names (width).
3. A job still running when the user quits; two UIs and a CLI applying at once (CLI locks).
4. The binary upgraded while `cairn web` runs for days; the runtime file left by a crash.
5. Browser extensions and other tabs: rebinding, `localhost` vs `127.0.0.1` cookies, a second
   `cairn web` on another port.
6. A prompting command started in run mode by mistake (stdin `/dev/null` makes it fail fast,
   never hang); a command that changes from silent to prompting in a later release.
7. Huge histories, thousands of notes, slow `ccusage`, a doctor probe hanging.

## 14. Open items for the owner's machine

- Popup behaviour on his tmux version and terminal: `display-popup -E` sizes, `-d`, keys such as
  `Shift-Tab` and `Alt` inside the popup, and whether `TMUX` points at the `-L` server cairn
  manages (reference setup runs ~28 sessions).
- First-frame and refresh budgets measured on his real data (82 named conversations, his
  knowledge vault), not only the generated set.
- Web in his browser: dark mode, `xdg-open` under his desktop, cookie behaviour on
  `127.0.0.1` with his extensions.

## 15. Milestones

Each is one implementation plan and ships on its own.

- **U0 — groundwork, CLI only.** DTOs and loaders move to `internal/view` (JSON goldens
  byte-identical); missing `--json` (§11); `agents show --tail`; `config trust --preview`;
  `task finish --dry-run`; history `origin`; display-width `ui.Pad`/`Truncate`.
- **U1 — TUI, read-only.** `internal/ui/term`, screen models for all eight screens, navigation,
  filters, Now line, states, polling, `cairn` / `cairn ui` / `--tmux-binding`, goldens, e2e.
- **U2 — TUI actions.** Runner (run, handoff, exec), command log, every TUI action of §5,
  binary check, cancel, exit words.
- **U3 — web, read-only.** Server, token, Host/Origin checks, headers, templates, embedded
  static, `/api/v1`, SSE, all screens, security tests, contrast test.
- **U4 — web actions.** Allowlist, preview pages with digests, jobs and cancel, typed slug for
  not-undoable steps, `--read-only` and `--insecure-remote`.
- **U5 — editing (later).** CLI verbs first (`cairn project window add|rm`, `cairn project pane
  add|set|rm`, `cairn config set <key> <value>`), then the prototype's pane editor, settings
  fields and host slider in both surfaces.

## 16. Builder's calls

Package split inside `internal/view` and `internal/web`, template and fragment names, exact
frame drawing characters, the width-table generator, poller internals, job ids, help screen
layout and any wording not quoted here — within the principles and the prototype.
