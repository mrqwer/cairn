# Web guide

`cairn web` is the same cairn in a browser: the home (projects with their conversations), the
conversations (triage), each project, the accounts, history — and a **Commands** panel that shows
the exact `cairn …` command of every action before it runs, then its output, exit status and time
(with `--socket NAME` in front when the server runs on another tmux server, so a copied line acts
on the same one).
Nothing in the page has its own logic for an action: it runs the `cairn` binary with that argv,
the same one the terminal UI runs for the same key. Copy any line from the panel into a terminal
and it does the same thing.

## Keep it running

```
cairn web service install     # writes, enables and starts cairn-web.service (127.0.0.1)
cairn web --url               # prints its URL with the token: open it once, the cookie stays
cairn web service status
cairn web service uninstall   # stops it, disables it, removes exactly the file cairn wrote
```

The unit runs `cairn web --no-open --keep-token --port <port>` with `Restart=on-failure`; the port
is `ui.web.port`, or 7878 when that is 0. It sets `Environment="PATH=…"` to the `PATH` of the shell
you install it from, so the usage refresher and the agents the page launches run the same `codex`,
`claude` and `agy` as your terminal; install again after your `PATH` changes. `cairn doctor` warns
when the unit's `PATH` finds a tool's program elsewhere than your shell's (or the unit sets none). `--keep-token` keeps the token in `~/.local/state/cairn/web/token`
(0600), so a tab you left open stays signed in across restarts and upgrades. Install it from your
desktop session (it then starts after `graphical-session.target`), with `--socket NAME` when your
workspace runs on another tmux server. Its inventory is its own: removing it never touches
`cairn-tmux.service`.

`cairn web` never prints the token: its output (the service's goes to the journal) is the address
and a pointer to `cairn web --url`, which reads it from the 0600 runtime file. The kept token file
is used only when it is a regular file of yours with mode 0600 in a 0700 directory, never through
a symlink; otherwise `cairn web` refuses it and names it (remove it and a new one is made).

The unit sets no `UMask`, `NoNewPrivileges` or `PrivateTmp`: when the service is the first thing to
start your tmux server, that server and every pane in it inherit what the service has, so a
`NoNewPrivileges` would stop `sudo` in every pane and a `PrivateTmp` would hide the socket. The
token and runtime files are written 0600 whatever the umask. Such a tmux server also gets the
unit's `PATH` and the systemd user manager's environment: `EDITOR`, `DISPLAY` as `systemctl --user
show-environment` lists them. Start tmux from your terminal first (or `cairn-tmux.service`), or set
them with `systemctl --user import-environment`.

On macOS `cairn web service install` writes the launch agent
`~/Library/LaunchAgents/io.github.mrqwer.cairn.web.plist` (the same command line, `PATH` and port;
`KeepAlive` restarts it when it fails, at most every 2 s) and starts it with `launchctl bootstrap
gui/<uid> <plist>` after unloading the old job (`launchctl bootout gui/<uid>/io.github.mrqwer.cairn.web`);
an unchanged plist is left as it is, and is loaded again when launchd has it unloaded (a failed
load, a manual `bootout`). A load that fails with launchd's `5: Input/output error` (the old job is
still going away) is retried 3 times, 300 ms apart; the error then names the `launchctl bootstrap`
command to run by hand. `uninstall` removes it and runs `bootout`, which stops the
server. `status` reads `launchctl print`. `cairn doctor` compares the plist's `PATH` with your
shell's as it does the unit's.

## Live

Every page follows the event stream: a change made anywhere (the CLI, the terminal UI, tmux,
another tab) shows without a reload. A change made by a `cairn` command (from any terminal, the
terminal UI or a tab) shows at once, because every command that writes announces it on the change
bus when it exits (or before it attaches tmux); anything else (a file edited by hand, tmux) is seen by the poll within about two
seconds. To make every open view refetch by hand: `cairn system poke <kind>`. Rows are patched in place; the
selection and the filter stay on the same items, and the selection is cleared only when an action
this tab made on it succeeds. When the stream stops (the server restarts, refuses it), the top
strip says "reconnecting…" and the page tries again after 1, 2, 4 … 30 seconds.

## Keys (the terminal UI's)

`j k` move, `Enter` go there (open the project, resume the conversation), `/` filter as you type,
`l h` expand / collapse, `n u|c|i` new claude / codex / agy conversation, `N` the project's DevLog
note, `r` rename, `a` continue on another account, `d` archive, `m` move to a project, `* o` mark
important / open, `u` unarchive, `Space` select (conversations), `x` clear, `:` or `Ctrl-P` the
palette (every action with its command), `?` the keys, `g a|h|d|u|c` conversations / history /
doctor / accounts / harness, `g i` Needs you, `L` the Commands panel, `Ctrl-/` the preview, `e` edit the project's config.
The control keys: `X` restart the conversation in its pane, `D` delete it, `w` new window, `W` close a
window (on a window row: that one), `s` stop the project's tmux session. Right-click a row for its
actions, the essentials first.

## Controlling windows, sessions and conversations

Every control action is one button, and each shows the exact `cairn` command before it runs (the
destructive ones in red, with the items named):

| Where | Buttons, most used first | Runs |
|---|---|---|
| a conversation's ⋯ (chat header, phone sheet) | Open in its window · Rename · Restart · Archive · Delete; **More**: another account, mark important / open, move, delete with transcript | `cairn agent open`, `agent name`, `agent restart`, `agent archive`, `agent rm`, `agent switch`, `agent mark`, `agent move`, `agent rm --purge --yes` |
| a project's header | Open · new claude / codex / agy · New window · Stop session · Note · Plan · Apply (only with changes) | `cairn open`, `agent new`, `project window add`, `project stop --yes` (preview: `--plan`), … |
| the palette (`:`, More on a phone), on a project or a window row | rename window, close window, rename project, archive project | `project window rename`, `project window rm`, `project rename`, `project archive` |

Restart stops the tool in its pane and resumes the same conversation there (a conversation that
does not run is opened instead). Delete removes the record and is undoable (`cairn undo`); *delete
with transcript* also moves the transcript to cairn's trash (undoable too). Stop session closes the
project's tmux session, only one cairn manages, with the tools in it; it is not undoable, and
**Open** starts it again with its conversations. Rarely needed actions come last in the palette
(add account, default account, clean everywhere, density, the classic config page); the default
account moved off the project header into the palette.

## Actions from the browser

Destructive actions (archive, clean, sync, undo) ask first, naming the items and showing the
command; clean shows its proposal (`cairn agent clean` without `--yes`) before it archives
anything. Commands that need a terminal reach your tmux instead, since the service has none:

- open a project or resume a conversation switches the tmux client you used last to it;
- `N` (`cairn open <project> --note`) opens the note in a new window of that client;
- `e` (`cairn project edit <project>`) opens the project's config in `$EDITOR` in a new window
  `edit <project>` of that client;
- an account login opens in a new window `login <name>` of that client.

With no tmux client attached they print what to run.

A tab runs its actions one after another: a key pressed while one runs is queued (shown as
"queued" in the Commands panel) and runs when the one before it ends, and one waiting for another
tab's command shows "waiting". A link that names a selection and an action
(`#/conversations/all?sel=<ids>&do=<action>`) always asks first.

## Needs you

Home starts with **Needs you**: the conversations waiting for you, as cards (one row of cards on a
wide screen, then "+n more need you"; `g i` jumps to the first), each with what it waits for (the tool and its command for a
permission prompt) and its buttons. Under it, **Working** lists the conversations still running.
The rows are the terminal UI's (`cairn status`); a finished conversation stays until you read it.

- **Approve** (`y`) and **Deny** (`!`) first read the prompt: `cairn agent approve <id> --json`. The
  dialog then names the conversation, the tool's command and the exact command it will run,
  `cairn agent approve <id> --prompt <token>` (or `cairn agent deny <id> --prompt <token>`). Only
  `Y` or the dialog's own button answers, and only after 400 ms; any other key (a modifier alone aside)
  cancels. The page
  never types into a pane itself: it runs only the command the CLI printed, once, and the CLI checks
  again that the same prompt is still on screen. Approve is not offered when the CLI says the
  prompt cannot be approved here (a conversation cairn did not start says "answer it in its pane").
  One read runs per conversation at a time. A read that comes back after you typed, clicked or moved
  focus, while an input, a dialog or a reply is open, or once the row left Needs you is dropped. A
  refused answer shows the CLI's reason (for example "prompt changed — open it").
- **Reply** (`R`) types one line into a conversation waiting in its pane:
  `cairn agent send <id> -- '<text>'`, after a confirm that shows the command.
- **Read** marks a finished conversation read (`<state>/agents/seen.json`, as the terminal UI);
  previewing it for a second does the same, again for each new turn.

## On a phone

Below 700 px wide the page is one column: the rail, the top strip and the preview hide, and a bar at
the bottom leads to Home (with the Needs you count), Conversations and the palette (More; Accounts
is there). Buttons are at least 44 px tall. On Home the cards come first and each has **Open**, which
opens the conversation's chat; Approve and Deny open a sheet at the bottom whose own button answers,
so a double tap on the card never approves.

A conversation's chat (`#/c/<id>`; a conversation row on a phone, **Open chat** in the desktop
preview) shows its whole history: your prompts on the right, the agent's replies on the left, each
tool call folded into one row (tap to see its input and result); scrolling up loads older messages
and new ones arrive live. The composer at the bottom pastes a prompt, several lines too, into the
conversation's pane (`cairn agent send --stdin`), also while the agent works; Enter is a new line,
Ctrl/Cmd-Enter sends. It is refused, with the reason, when the conversation has no live pane (Send
becomes **Resume**) or shows a permission prompt (answer it first). ⋯ holds the conversation's
actions: open, rename, restart, archive, delete; **More** (folded) holds another account, mark,
move and delete with transcript.

The chat's **Screen** tab shows the last 60 lines of the live pane (`GET /ui/screen`, refreshed
about once a second) with a row of keys: 1-9, Enter, Escape, Up, Down, Tab, Shift-Tab and Ctrl-C
(`cairn agent keys <id> <key>`, `POST /ui/keys`), for a menu the chat cannot answer. A key outside
that list is refused before tmux runs.

**Changes** (`#/changes/<project>`) lists what the project's work trees changed (status, then each
file's diff, `GET /ui/changes`); **Reply about this** on a diff line sends it to a conversation as
a prompt. Listing the root's worktrees needs git 2.36 or later (`git worktree list -z`); an older
git shows the root only, with a note that the worktrees are missing.

The page installs as an app ("Add to Home Screen"): a manifest, icons and a service worker that
caches nothing (every request goes to the network), and it reopens the last screen. A push from
`notify.url` opens the conversation's chat (`#/c/<id>`).

To reach it from a phone, use Tailscale: `cairn web phone` sets it up and prints a pairing code
(see the [phone guide](phone.md)). The SSH-tunnel way still works: run cairn web on a fixed port
(`cairn web --port 7777 --no-open`, or `ui.web.port = 7777` / `cairn web service`), forward local
port 7777 to `127.0.0.1:7777` in the phone's SSH app (`ssh -L 7777:127.0.0.1:7777 host` on a
laptop), and open the URL with the login token that `cairn web --url` prints on the machine (the
plain address answers 401). Without `ui.web.origin`, a proxy in front of it is refused: the Host
and Origin checks accept only loopback.

## Accounts

The Accounts page lists every account per tool (`cairn account ls --json`): logged in or not,
conversations running on it, where it is the default. **Add account** runs
`cairn account add <tool> <name> --no-login`, then `cairn account login <tool> <name>`, which
opens the tool's login in a tmux window; the page shows "waiting for login…" until the account is
logged in. **Account** on a project sets its default (`cairn account default <tool> <name>
--project <id>`); `a` on a conversation continues it on another account (`cairn agent switch`).

Each account also shows its plan usage (`cairn account usage`): under its name the address and
plan, and in **Limits** a bar per window in a fixed order (5h, 7d, then per model, so the columns
line up; a narrow table shows the first ones) in the palette's tone, the percent, and the reset in
its tooltip; a login the endpoint refused says so, an idle account (its token renews when the tool
next runs) keeps its last figures in grey. The preview lists every
window with its reset, the tokens today and in 7 days, and **Refresh usage**. The server refreshes
the usage cache every minute (and when a page finds it older than that); the page reads it every
15 s (`GET /ui/usage`, the cache only: no credential, no network). The top bar's chip is the
fullest window of any account (`claude 5h 92%`), coloured ok below 70%, warn to 90%, crit above,
and links to Accounts. Under `--insecure-remote` (plain HTTP beyond loopback) the addresses are
left out. agy has no accounts, so it shows only in the chip and in
`cairn account usage`.

## Harness

The Harness page (`g c`; in the rail under System once you opened it) shows what each AI tool is set up
with, read by `cairn config ls --json`: one row per memory file, skill, slash command, plugin, MCP server
and cairn hook, one column per tool, and a column for an account only when it has an item of its own (one main lacks or has with
other content).
Cells are ✓ present, ✗ absent, ≠ same name with other content; MCP servers show their program,
transport and the *names* of their environment variables, never the values. **Project…** adds that
project's own items and fills the **Memory chain** tab (`cairn config memory <project> --json`): every
CLAUDE.md / AGENTS.md from `~` to the project root with its lines and ≈ tokens, files over 200 lines
flagged, and CLAUDE.md and AGENTS.md of one directory flagged when they differ in over 30% of lines.

In the header, the state of cairn's hooks per tool and account (`cairn agent hooks status --json`;
the detail in the tooltip), and **Config hub**, the classic hub page (also `config hub` in the
palette).
**Install hooks** (`I`) asks for the tool and account, shows the diff
(`cairn agent hooks install --tool <t> [--account <a>] --plan`), and writes only after you confirm
(`… --yes`); `cairn undo` reverts it. `Enter` on a row copies the command that opens its file
(`${EDITOR:-vi} '<path>'`) for a terminal: the web server has no terminal to run an editor in. Nothing
else on this page runs or writes anything.

## Theme

Dark by default, in the owner palette. `ui.web.theme = "auto"` follows the browser's light / dark
preference.

The top bar holds the filter and icon buttons (each with a tooltip naming its key): row density,
the preview (`Ctrl-/`), the Commands panel (`L`), the palette (`:`) and the keys (`?`). Rows are
comfortable (44 px) by default; the density button switches to compact (32 px) and the browser
remembers the choice. Drag the top edge of the Commands panel to resize it.

## Security

Loopback only; a token per launch (or the kept one); actions need the page's own origin, a
same-origin fetch and the CSRF field, and run only what the preview showed (an answer to a prompt
runs only the command the CLI printed for that prompt, once). `--read-only` refuses every action,
answers and read marks included. Output passes the same redaction as the terminal UI. See the web section of the
[UI guide](ui.md) for the rest.

With `ui.web.origin` (one `https://` origin, set by `cairn web phone`) that origin is admitted for
Host and Origin besides loopback, and a login through it sets a `Secure` cookie (a loopback login
keeps a plain one, so it still works in Safari); empty (the default) changes nothing.
A phone signs in with `cairn web pair`'s code: 6 digits, one use, 5 minutes, 5 tries, `POST /pair`
(the code's hash waits in `~/.local/state/cairn/web/pair.json`, mode 0600, beside the kept token);
a code whose try count cannot be saved fails closed. Sending a prompt (`POST /ui/send`, at most
32 KiB; the whole form is capped at 64 KiB and the browser percent-encodes each non-ASCII byte as
three, so a prompt in Cyrillic or another non-ASCII script fits about 21 KiB, some 10 000
characters) and keys (`POST /ui/keys`) are writes like the others: cookie, Host, Origin,
Sec-Fetch-Site and CSRF checks, `--read-only` refuses them, and they run fixed commands
(`cairn agent send --stdin`, `cairn agent keys`), never a shell. Only `/sw.js`,
`/manifest.webmanifest` and `/static/icon-*` answer without the cookie (the browser fetches them
unauthenticated); nothing in them is private. Changes reads git with no external diff, textconv,
fsmonitor or filter driver, a 15 s limit for the whole read and at most 8 work trees.

If the app cannot start (a module failed to load, for example during an upgrade), the page says
"cairn did not load" after 4 seconds, with a reload link and a link to the classic pages.

## Adding a screen (developers)

The app is ES modules in `internal/web/static/`: `app.js` boots, `js/` holds the core, router,
keys, table, palette, commands and one module per screen. A new screen is one file,
`js/<screen>.js`, whose default export is the screen object, plus one line in `js/screens.js`:

```js
export { default as stats } from './stats.js';
```

The name (`stats`) is the route's `view`. The screen object:

| Field | What it does |
|---|---|
| `route(parts)` | the route (`{ view, id?, tab? }`) when the hash parts are this screen's, else nothing |
| `head()` | the page header |
| `hash`, `rail`, `jump` | the rail item (`{ label, icon, order, section: 'top'\|'system', module?, badge? }`) and the `g` jump (`{ key, label, icon, order }`), both going to `hash`; the palette lists the jump as "go: label" |
| `tabs()` | the tab bar: `[{ id, label, n, icon, hash }]`; `Tab` / `Shift-Tab` cycle through it |
| `cols()`, `rows()` | the table: columns `[label, class, width?]`; rows `{ key, kind, id, … }` |
| `cells(r)`, `sig(r)`, `previewRow(r)`, `empty()` | the screen's own row kinds: cells, change key, preview, empty state (the table draws conversation and window rows itself) |
| `sortable()`, `sorts` | whether the headers sort; extra comparators by column class, merged over the table's (`rows()` sorts by `S.sort` itself) |
| `preview()`, `panel()`, `panelBody()`, `above()`, `below()`, `before()`, `after()` | the preview pane, a page without a table, parts around the table, hooks around each render |
| `enter(r)` | `Enter` (and double-click) on row `r`; return true when it took the row |
| `actions(r, add, pid)` | adds the row's actions to the palette and the context menu: `add(key, label, fn, cls, cli, icon)` |
| `load()` | loads the screen's data each time the state is loaded |
| `onEvent(kind)` | data arrived: `accounts`, `usage`, or `changed` (the event stream) |

Every screen needs `head` and `route` (home has no `route`: it is the fallback); a table screen also needs `cols`, a panel screen `panel` and `panelBody`. Rules the tests
hold you to:

- no `g` key twice and none of the built-in ones (g d t k s o); the page also refuses to boot with a clash
- every named import is exported by its module (`TestAppImportsExported`); imports are written
  `from './name.js'`, and the linker refuses any other relative form
- the owner palette only (`TestAppCSSPalette`) and the byte budget (`TestStaticBudget60KiB`)
- the rail check of the browser test reads the screens, so a new rail item needs no test change
