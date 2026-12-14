# Web guide

`cairn web` is the same cairn in a browser: the home (projects with their conversations), the
conversations (triage), each project, the accounts, history — and a **Commands** panel that shows
the exact `cairn …` command of every action before it runs, then its output, exit status and time.
Nothing in the page has its own logic for an action: it runs the `cairn` binary with that argv,
the same one the terminal UI runs for the same key. Copy any line from the panel into a terminal
and it does the same thing.

## Keep it running

```
cairn web service install     # writes, enables and starts cairn-web.service (127.0.0.1)
cairn web --url               # prints its URL (with the token): open it once, the cookie stays
cairn web service status
cairn web service uninstall   # stops it, disables it, removes exactly the file cairn wrote
```

The unit runs `cairn web --no-open --keep-token --port <port>` with `Restart=on-failure`; the port
is `ui.web.port`, or 7878 when that is 0. `--keep-token` keeps the token in `~/.local/state/cairn/web/token`
(0600), so a tab you left open stays signed in across restarts and upgrades. Install it from your
desktop session (it then starts after `graphical-session.target`), with `--socket NAME` when your
workspace runs on another tmux server. Its inventory is its own: removing it never touches
`cairn-tmux.service`.

## Live

Every page follows the event stream: a change made anywhere (the CLI, the terminal UI, tmux,
another tab) shows within about two seconds, without a reload. Rows are patched in place; the
selection and the filter stay on the same items.

## Keys (the terminal UI's)

`j k` move, `Enter` go there (open the project, resume the conversation), `/` filter as you type,
`l h` expand / collapse, `n u|c|i` new claude / codex / agy conversation, `N` the project's DevLog
note, `r` rename, `a` continue on another account, `d` archive, `m` move to a project, `* o` mark
important / open, `u` unarchive, `Space` select (conversations), `x` clear, `:` or `Ctrl-P` the
palette (every action with its command), `?` the keys, `g a|h|d|u` conversations / history /
doctor / accounts, `L` the Commands panel, `Ctrl-/` the preview. Right-click a row for its actions.

## Actions from the browser

Destructive actions (archive, clean, apply, up, undo) ask first, naming the items and showing the
command; clean shows its proposal (`cairn agents clean` without `--yes`) before it archives
anything. Commands that need a terminal reach your tmux instead, since the service has none:

- open a project or resume a conversation switches the tmux client you used last to it;
- `N` (`cairn open <project> --note`) opens the note in a new window of that client;
- an account login opens in a new window `login <name>` of that client.

With no tmux client attached they print what to run.

## Accounts

The Accounts page lists every account per tool (`cairn accounts ls --json`): logged in or not,
conversations running on it, where it is the default. **Add account** runs
`cairn accounts add <tool> <name> --no-login`, then `cairn accounts login <tool> <name>`, which
opens the tool's login in a tmux window; the page shows "waiting for login…" until the account is
logged in. **Account** on a project sets its default (`cairn accounts default <tool> <name>
--project <id>`); `a` on a conversation continues it on another account (`cairn agents switch`).

## Theme

Dark by default, in the owner palette. `ui.web.theme = "auto"` follows the browser's light / dark
preference.

## Security

Loopback only; a token per launch (or the kept one); actions need the page's own origin, a
same-origin fetch and the CSRF field, and run only what the preview showed. `--read-only` refuses
every action. Output passes the same redaction as the terminal UI. See the web section of the
[UI guide](ui.md) for the rest.
