# cairn-desk

cairn-desk is a second program from the same project: claude and codex in a local web page, on Windows,
macOS and Linux, with no tmux. It does not use a terminal; it talks to the tools through their JSON
protocols.

Use it if you are on Windows, or you do not work in tmux. If you do work in tmux on Linux or macOS,
use `cairn`.

## Install

You need claude and/or codex installed and logged in. cairn-desk runs the `claude` and `codex` it
finds on your `PATH`.

Download the archive for your system from the
[releases page](https://github.com/mrqwer/cairn/releases): `cairn-desk_windows_amd64.zip`
(or `_arm64`), `cairn-desk_darwin_arm64.tar.gz` (or `_amd64`), `cairn-desk_linux_amd64.tar.gz` (or
`_arm64`). Each holds the binary, this guide and the [hub guide](hub.md). Check it against the
release's `checksums.txt` (`sha256sum -c checksums.txt --ignore-missing`; on Windows
`certutil -hashfile cairn-desk_windows_amd64.zip SHA256`). Homebrew, the AUR package and
`install.sh` install `cairn` only. Or build it with Go:

```
go install github.com/mrqwer/cairn/v4/cmd/cairn-desk@latest
```

It is one static binary. Put it anywhere on your `PATH`. The release binaries are not signed by
Apple or Microsoft: on macOS clear the download quarantine once (`xattr -d com.apple.quarantine
cairn-desk`); on Windows SmartScreen may ask you to confirm the first run.

## First run

```
cairn-desk                   # starts on 127.0.0.1 and opens the browser
cairn-desk --port 8750       # a fixed port (default: any free one)
cairn-desk --no-browser      # print the address only
cairn-desk --version
```

The terminal prints an address with a token. That address is your password: keep it private. Press
Ctrl-C to stop; running conversations stop too.

## Projects

On **Projects**, type the full path of a folder (`C:\code\app` or `/home/me/app`) and press
**Add folder**. Removing a project does not touch the folder.

## Conversations and chat

Open a project. In **Start**, choose `claude` or `codex`, optionally a model, and press **New
conversation**. **Connect** opens an existing one by its id: you see its saved messages, and nothing starts
until you continue it.

**Conversations** lists every conversation of this folder, started here or in a terminal, newest first. It
refreshes every 10 seconds. A row shows:

- the title claude gave the conversation, else its first prompt;
- what it does: `working`, `waiting for you` or `idle` when it runs here, the same after `in terminal` or
  `in background` when claude runs it elsewhere (codex does not say), nothing when it is not running;
- how much of the context window is used: amber from 80 %, red from 95 %. Blank when unknown, for example right
  after a compaction;
- when it was last active.

Opening one that does not run here shows its saved messages and starts nothing; scroll up for
older ones. To go on, write a message and press **Continue**: the tool starts then, and the new messages follow
the old ones. Text that looks like a key or a password is masked in saved messages, and a very long one is cut.
The summary claude writes when it compacts a conversation is folded.

A claude conversation that is open in a terminal or in the background is read only here: two programs would write
to one history. Close it there, or press **Take over** when it is `idle` in a terminal: cairn-desk ends that claude
(text typed there but not sent is lost) and you continue here. codex does not say what it has open, so for it
cairn-desk only warns when the file changed within the last minute. New messages of an open conversation appear
within a few seconds.

### A terminal you can also write to from here (Windows, trial)

`cairn-desk run claude` starts claude in the current terminal and folder as usual, but lets cairn-desk type into it.
Open that conversation in cairn-desk (it is listed after its first message) and press **Send** when it is `idle`.
Permission prompts are answered in the terminal.

What you sent shows at once, dashed, until claude writes it to its history. That can take minutes, for example while
it compacts the conversation; the note under the message says what it waits for. If claude is idle again and the
message is not in the history, look at the terminal; **Put the text back** returns it to the box. cairn-desk never
sends it again by itself.

    cairn-desk run claude
    cairn-desk run --account work claude --resume <id>
    cairn-desk run codex

`--account` is an account's name (or folder) from **Settings**; without it, a resumed conversation runs with its own
account and a new one with the default. What follows the tool's name goes to the tool. For codex this only starts it
with the account: it does not say which conversation is open, so cairn-desk cannot type into it. Closing the window
ends the tool.

In the chat, replies and tool calls appear as they happen. **Ctrl+Enter** sends. **Stop** ends the
process (it is given a moment, then killed).

## Several accounts

claude and codex keep their login, settings and conversations in a config folder: `~/.claude` and
`~/.codex`, or the one named by `CLAUDE_CONFIG_DIR` / `CODEX_HOME`. In **Settings**, **Accounts** has a list for
claude and one for codex; add as many other folders as you use, choosing the tool (`~/.claude-work`, `C:\Users\me\.codex-personal`).
The folder must exist: log in once with the tool itself
(`CLAUDE_CONFIG_DIR=~/.claude-work claude`; in PowerShell `$env:CLAUDE_CONFIG_DIR="$HOME\.claude-work"; claude`).

- **Conversations** lists those of every folder, with the account's name.
- With more than one folder for a tool, **Start** (and **Start review** in the Hub) lets you choose the
  account. A resumed conversation runs with the folder it came from; **Connect** looks for it in all of them.
- **Make default** chooses the default folder of a tool; it is kept between runs. Until you choose, it is the
  folder from the environment cairn-desk was started in, else the tool's own. These two are always listed; add
  the first one too if you want it kept when you start cairn-desk elsewhere.
- The checkbox switches a folder off, the two standard ones included: its conversations leave the list and it
  is not offered or searched until it is on again. When
  the default is off, another folder that is on is used until you switch it on again. With every folder of a tool
  off, that tool does not start.
- Removing an account does not touch its folder. A running conversation cannot change its account.

## Approval cards

When the tool needs permission, a card shows the tool and its input, with **Allow once** and **Deny**.
There is no "always allow". If you do not answer and the session ends, the answer is deny.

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

## Limits

- claude and codex only. agy has no structured protocol.
- A conversation stays on the account it started with. No switching, no plan limits.
- No phone access: the page listens on 127.0.0.1 only.
- Running conversations live in memory. After a restart, open them from the list.
- No declared projects, tasks, worktrees or terminal UI. Those are `cairn`.

## Where its state is

| System | Directory |
|---|---|
| Linux | `$XDG_STATE_HOME/cairn-desk`, default `~/.local/state/cairn-desk` |
| macOS | `~/Library/Application Support/cairn-desk` |
| Windows | `%LOCALAPPDATA%\cairn-desk` |

It holds the project and account lists (`state.json`), the board, `settings.json` and, after a join, the hub
tokens and your agents' drafts (`hub/`).
The conversations stay where claude and codex keep them.

## How it differs from cairn

| | cairn | cairn-desk |
|---|---|---|
| Systems | Linux, macOS (WSL2 should work) | Windows, macOS, Linux |
| Runs agents in | tmux panes you can attach to | background processes it owns |
| Interface | terminal, web, phone | web on this computer |
| Tools | claude, codex, agy | claude, codex |
| Accounts | several, switchable | several, chosen at the start |
| State | cairn's own | separate; nothing is shared |

Both can run on one machine. Each joins a hub on its own.

## Security

The page listens on 127.0.0.1 only. It needs the token cookie, checks the Host and Origin of every
request and requires a CSRF header for every change. It never writes claude's or codex's config files.
The Hub tab, its join form and the settings sit behind the same checks. The agent token is in
`hub/token.json` in the state directory (mode 0600 on Linux and macOS); the person token is in the OS
keychain where there is one (Linux Secret Service, macOS Keychain), else in that file too: on Windows
for now (`cairn-desk hub status` says where). The agent gets only the agent token, which the hub
refuses for send, accept, decide and close. An agent with an unrestricted shell as your user can still
read your person token; keep the agents' permission prompts or sandbox on
([hub.md](hub.md#security)).
