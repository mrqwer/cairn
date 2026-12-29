# cairn-desk

cairn-desk is a second program from the same project: claude and codex in a local web page, on Windows,
macOS and Linux, with no tmux. The page is cairn web's app: the same screens, keys, palette and chat,
with the parts that need tmux hidden. Conversations started from the page run in the background
through the tools' JSON protocols; a conversation you start in a terminal with `cairn-desk run` is
shown and driven from the page and from the CLI too.

Use it if you are on Windows, or you do not work in tmux. If you do work in tmux on Linux or macOS,
use `cairn`.

## Install

You need claude and/or codex installed and logged in. cairn-desk runs the `claude` and `codex` it
finds on your `PATH`.

macOS and Linux (amd64, arm64):

```
brew install mrqwer/tap/cairn-desk
curl -fsSL https://raw.githubusercontent.com/mrqwer/cairn/main/install.sh | sh -s -- --desk
```

`install.sh --desk` (or `CAIRN_TOOL=cairn-desk`) works as for cairn ([install.md](install.md)): it
checks the archive against the release's `checksums.txt` (and its cosign signature when cosign is
installed) and puts `cairn-desk` in `~/.local/bin`, without sudo.

Windows (amd64, arm64), in PowerShell; no admin:

```
irm https://raw.githubusercontent.com/mrqwer/cairn/main/install.ps1 | iex
```

It downloads `cairn-desk_windows_<arch>.zip` and `checksums.txt`, refuses a zip whose SHA256 does not
match, unpacks `cairn-desk.exe` into `%LOCALAPPDATA%\Programs\cairn-desk` and adds that folder to
your user `PATH` (open a new terminal). `CAIRN_VERSION` (such as `v4.1.0`) and `CAIRN_INSTALL_DIR`
change the release and the folder. The same by hand:

```
$base = "https://github.com/mrqwer/cairn/releases/latest/download"
Invoke-WebRequest "$base/cairn-desk_windows_amd64.zip" -OutFile cairn-desk_windows_amd64.zip
Invoke-WebRequest "$base/checksums.txt" -OutFile checksums.txt
(Get-FileHash cairn-desk_windows_amd64.zip).Hash.ToLower()          # must equal the zip's line:
Select-String cairn-desk_windows_amd64.zip checksums.txt
Expand-Archive cairn-desk_windows_amd64.zip "$env:LOCALAPPDATA\Programs\cairn-desk"
```

then add that folder to your `PATH` (Settings, *Edit environment variables for your account*).

Each archive holds the binary, this guide and the [hub guide](hub.md); all are on the
[releases page](https://github.com/mrqwer/cairn/releases). Or build it with Go:

```
go install github.com/mrqwer/cairn/v4/cmd/cairn-desk@latest
```

It is one static binary. The release binaries are not signed by Apple or Microsoft: a binary
downloaded by a browser on macOS needs its quarantine cleared once (`xattr -d com.apple.quarantine
cairn-desk`; Homebrew and `install.sh` need nothing); on Windows SmartScreen may ask you to confirm
the first run.

## First run

```
cairn-desk                   # starts on 127.0.0.1 and opens the browser
cairn-desk --port 8750       # a fixed port (default: any free one)
cairn-desk --no-browser      # print the address only
cairn-desk --version
```

The terminal prints an address with a token. That address is your password: keep it private. Press
Ctrl-C to stop; conversations started from the page stop too (terminal sessions, below, go on).
`cairn-desk --help` and `cairn-desk run --help` (also `send`, `queue`, `hub`, `handoff`) list the
rest.

## Projects

On **Home**, press **Add project** (or `Ctrl+K`, *add project*) and give the full path of a folder
(`C:\code\app` or `/home/me/app`). A project's page has **Remove**; removing a project does not touch
the folder.

## Conversations and chat

**Conversations** is one list of everything, with its state (working, waits on you, idle, stopped) and
context use:

- conversations started from the page (a project's **claude** / **codex** buttons, `n u` / `n c`, or
  **On account…** when you have more than one account),
- conversations running in a terminal under `cairn-desk run` (see below),
- conversations the tools saved for the project's folder, under the tool's own folder and under each
  cairn account's: open one to read it, **Resume** to continue it.

In the chat, replies and tool calls appear as they happen. **Ctrl+Enter** (or **Send**) sends.
**Stop** (in the conversation's actions) ends the process; the conversation stays listed, stopped, and
can be resumed.

## Terminal sessions: `cairn-desk run`

Start claude or codex in a terminal through cairn-desk and it is the same session in the terminal, on
the page and from the CLI:

```
cairn-desk run claude                 # or: cairn-desk run codex; tool arguments follow
cairn-desk run --account work claude  # on a cairn account (cairn account add …)
cairn-desk sessions                   # the running ones
cairn-desk send . "run the tests"     # SESSION: an id prefix, the folder name, or . (this folder)
echo "long prompt" | cairn-desk send shop-api -
cairn-desk queue shop-api             # what waits; --drop ID, --move ID POS (1: next), --release
```

It works in any terminal: Windows Terminal, the Windows console (Windows 10 1809 or later), macOS
Terminal, iTerm2, and the usual Linux ones. The terminal is the tool's own screen: you type in it as
always, and your keys go straight through.
The page shows the session in the conversation list (in the project whose folder it runs in), with its
state, and its chat is the tool's own log.

**One queue.** Messages from the page and from `cairn-desk send` wait in one first-in, first-out
queue. The next one is typed only when the tool's turn has ended, no permission prompt is open and the
terminal has had no keystroke for 3 seconds; then the next waits for the next turn end. The page shows
the queue under the chat, where you can move a message up or drop it. Nothing is ever typed into the
middle of a turn or into a prompt, and never onto text you started typing in the terminal: while
the terminal's input line may hold a draft, the queue is *held* (the page, `cairn-desk send` and
`cairn-desk queue` say "held: unsent text in the terminal (5 characters typed at 14:02:31)") until
you send it or clear it (Ctrl-U, or Esc Esc). Keys that do not type (arrows, Tab, Shift+Tab, Ctrl-O)
and the terminal's own replies (colours, version, cursor position) do not hold it. Away from the
terminal, **Type anyway** on the page (or `cairn-desk queue SESSION --release`) types the next message
now; whatever is in the terminal's line is sent with it.

**Permission prompts** (claude). The prompt shows in the terminal at once, and as a card on the page.
The first answer wins: a key you press in the terminal takes the prompt there (the card goes away); a
card's **Allow once** types claude's one-time *Yes*, **Deny** escapes. A second answer is refused.
codex's prompts are answered in the terminal only.

The session ends when the tool exits (or the terminal closes). cairn-desk adds its hooks for this
session only (claude: a `--settings` file; codex: its `notify`, which replaces a `notify` of your
own for this session); your own settings are not changed.

## Approval cards

When a tool needs permission, a card in the chat shows the tool and its command or input (hidden and
direction-changing characters are spelled out), with **Allow once** and **Deny**. There is no "always
allow". If you do not answer and the session ends, the answer is deny.

- claude asks only what your own claude settings do not already allow.
- codex is started with approval policy `on-request`.

## Board

Each project has a **Board** tab: a short task list and Markdown notes, the same kind as
[cairn's board](board.md), in cairn-desk's own files. There is no undo for board changes.

## Hub

The **Hub** tab is your inbox on a [team hub](hub.md): handoffs, their points and thread, the contract,
accept / "accept, if" / decide, and the drafts your agents left for you to send. Join first, either in
the Hub tab (**Join a team hub**: the hub URL and the code from `hub invite`) or from a terminal:

```
cairn-desk hub join https://hub.work.example:8740 ABCDE-FGHIJ
```

`cairn-desk hub …` and `cairn-desk handoff …` take the same arguments as the `cairn` commands
(`hub serve`, `hub invite`, `handoff ls`, `handoff send`, …). They keep the tokens and drafts in
cairn-desk's own state directory, so cairn and cairn-desk on one machine join separately. To switch to
another hub, run `cairn-desk hub join` again; the page's form only joins when nothing is joined yet.
A running cairn-desk notices the new join within half a minute and follows the new hub (its counts
start over). A hub with a self-signed or company certificate needs `cairn-desk hub join URL CODE --ca
ca.pem` from a terminal ([hub.md](hub.md#tls-with-your-own-certificate)); the page's form uses the
system's CAs only.

**Agent tools.** After the join, every new claude and codex conversation gets the four handoff tools
(`handoff_draft`, `handoff_inbox`, `handoff_show`, `handoff_reply`) from `cairn-desk mcp`. Conversations
started before the join do not have them; start a new one. The agent's drafts appear under **Drafts** in
the Hub tab; you send them.

**Agent first pass.** Under the inbox, **Start review** takes a handoff number, a project and a tool.
When the handoff went to your role and nobody took it yet, it takes it for you first (agents cannot
post on a role handoff nobody took). It opens a new conversation in that project with a first prompt already typed: read the handoff with
`handoff_show`, check it against the code, raise `fact` points with evidence and `decision` points with
options, and end with a 3-line summary. Nothing runs until you press **Send**; you can edit the prompt
first. The hub never starts an agent.

**Notifications.** The Hub tab shows an unread count on every page, and the browser tab title counts it
too; it starts at the handoffs waiting on you. The tab says *connected* only while the hub answered
within the last minute. System notifications (`notify-send` on Linux, `osascript` on macOS, PowerShell on Windows) follow
the hub's [notification rules](hub.md#notifications): at once only when you block someone, the rest
at the digest times, nothing during quiet hours.

**Settings** (the **Settings** tab, stored in `settings.json` in the state directory):

| Setting | Default | |
|---|---|---|
| Digest times | `09:00,14:00` | `HH:MM`, comma-separated; empty = no digest |
| Quiet hours | `19:00-09:00` | `HH:MM-HH:MM`, may cross midnight; empty = none |
| Mode for agent drafts | `facts-auto` | the mode a drafted handoff gets when you send it, unless the draft names one |

## Troubleshooting

**The queue says "held" but you typed nothing.** Some key or terminal reply was taken for typing.
Clear the line in the terminal (Ctrl-U) or use **Type anyway**. To see what it was, start the session
with the input log on and send the log with a bug report:

```
CAIRN_DESK_DEBUG_INPUT=1 cairn-desk run claude          # Linux, macOS
$env:CAIRN_DESK_DEBUG_INPUT=1; cairn-desk run claude    # Windows PowerShell
```

It writes `hosts/<id>-input.log` in the state directory (below; mode 0600, kept after the session):
one line each time the terminal's input line turns from empty to text or back, with the reason and
the bytes that did it. Typed text is logged as its length only (`<text:5>`); `=2` logs the text
itself, so do not share that one. `<id>` starts with the id `cairn-desk sessions` shows.

## Limits

- claude and codex only. agy has no structured protocol.
- Accounts: the tool's own login (`claude` / `codex` as you set them up), plus, on Linux and macOS,
  any accounts added with `cairn account add`. The page lists them and starts conversations on them;
  it does not add or log in accounts, and it shows no plan usage.
- No phone access: the page listens on 127.0.0.1 only.
- Conversations started from the page live in memory. After a restart, resume them from the list.
  Terminal sessions are not affected by a desk restart.
- What the page hides, compared with cairn web: the Screen tab and keys of tmux panes, tmux windows,
  Plan/Apply, Doctor, History (undo), the harness view, plan usage, and cairn's account actions.
  Those need `cairn`.

## Where its state is

| System | Directory |
|---|---|
| Linux | `$XDG_STATE_HOME/cairn-desk`, default `~/.local/state/cairn-desk` |
| macOS | `~/Library/Application Support/cairn-desk` |
| Windows | `%LOCALAPPDATA%\cairn-desk` |

It holds the project list (`state.json`), the board, `settings.json`, the running terminal sessions
(`hosts/`: one file each, 0600, removed when the session ends; and the input logs of the
troubleshooting section, kept) and, after a join, the hub tokens and
your agents' drafts (`hub/`).
The conversations stay where claude and codex keep them.

## How it differs from cairn

| | cairn | cairn-desk |
|---|---|---|
| Systems | Linux, macOS (WSL2 should work) | Windows, macOS, Linux |
| Runs agents in | tmux panes you can attach to | background processes it owns, or your terminal (`cairn-desk run`) |
| Interface | terminal, web, phone | the same web app on this computer, and `cairn-desk run/send` |
| Tools | claude, codex, agy | claude, codex |
| Accounts | several, switchable | cairn's accounts, picked per new conversation |
| State | cairn's own | separate; nothing is shared |

Both can run on one machine. Each joins a hub on its own.

## Security

The page listens on 127.0.0.1 only. It needs the token cookie, checks the Host and Origin of every
request and requires a CSRF token for every change. A terminal session's channel is a socket (Linux,
macOS) or named pipe (Windows) only your user can open, and every request carries the session's
secret. It never writes claude's or codex's config files.
The Hub tab, its join form and the settings sit behind the same checks. The agent token is in
`hub/token.json` in the state directory (mode 0600 on Linux and macOS); the person token is in the OS
keychain where there is one (Linux Secret Service, macOS Keychain), else in that file too: on Windows
for now (`cairn-desk hub status` says where). The agent gets only the agent token, which the hub
refuses for send, accept, decide and close. An agent with an unrestricted shell as your user can still
read your person token; keep the agents' permission prompts or sandbox on
([hub.md](hub.md#security)).
