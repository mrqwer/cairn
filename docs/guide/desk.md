# cairn-desk

cairn-desk is a second program from the same project: claude and codex in a local web page, on Windows,
macOS and Linux, with no tmux. It does not use a terminal; it talks to the tools through their JSON
protocols.

Use it if you are on Windows, or you do not work in tmux. If you do work in tmux on Linux or macOS,
use `cairn`.

## Install

You need claude and/or codex installed and logged in. cairn-desk runs the `claude` and `codex` it
finds on your `PATH`.

Download the `cairn-desk` archive for your system (amd64 or arm64; a zip on Windows) from the
[releases page](https://github.com/mrqwer/cairn/releases) <!-- verify -->, or build it with Go:

```
go install github.com/mrqwer/cairn/v4/cmd/cairn-desk@latest
```

It is one static binary. Put it anywhere on your `PATH`.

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
conversation**. You can also **Resume by id**.

The page also lists:

- **This run**: conversations running now.
- **Recent**: conversations you started from cairn-desk.
- **Earlier in claude / codex**: conversations the tools themselves saved for this folder, newest
  first. Press **Resume**.

In the chat, replies and tool calls appear as they happen. **Ctrl+Enter** sends. **Stop** ends the
process (it is given a moment, then killed).

## Approval cards

When the tool needs permission, a card shows the tool and its input, with **Allow once** and **Deny**.
There is no "always allow". If you do not answer and the session ends, the answer is deny.

- claude asks only what your own claude settings do not already allow.
- codex is started with approval policy `on-request`.

## Board

Each project has a **Board** tab: a short task list and Markdown notes, the same kind as
[cairn's board](board.md), in cairn-desk's own files. There is no undo for board changes.

## Hub

The **Hub** tab is your inbox on a [team hub](hub.md): handoffs, their thread and contract, accept,
decide and drafts to send <!-- verify -->. Join first:

```
cairn-desk hub join https://hub.work.example:8740 ABCDE-FGHIJ    # verify
```

`cairn-desk hub …` and `cairn-desk handoff …` take the same arguments as the `cairn` commands
<!-- verify -->. Notifications appear in the browser tab and as a system notification (`notify-send`
on Linux, `osascript` on macOS, PowerShell on Windows), following the hub's
[notification rules](hub.md#notifications) <!-- verify -->.

## Limits

- claude and codex only. agy has no structured protocol.
- Each tool's default login only. No account switching.
- No phone access: the page listens on 127.0.0.1 only.
- Running conversations live in memory. After a restart, resume them from **Recent**.
- No declared projects, tasks, worktrees or terminal UI. Those are `cairn`.

## Where its state is

| System | Directory |
|---|---|
| Linux | `$XDG_STATE_HOME/cairn-desk`, default `~/.local/state/cairn-desk` |
| macOS | `~/Library/Application Support/cairn-desk` |
| Windows | `%LOCALAPPDATA%\cairn-desk` |

It holds the project list (`state.json`), the board and, after a join, the hub tokens <!-- verify -->.
The conversations stay where claude and codex keep them.

## How it differs from cairn

| | cairn | cairn-desk |
|---|---|---|
| Systems | Linux, macOS (WSL2 should work) | Windows, macOS, Linux |
| Runs agents in | tmux panes you can attach to | background processes it owns |
| Interface | terminal, web, phone | web on this computer |
| Tools | claude, codex, agy | claude, codex |
| Accounts | several, switchable | the default login |
| State | cairn's own | separate; nothing is shared |

Both can run on one machine. Each joins a hub on its own.

## Security

The page listens on 127.0.0.1 only. It needs the token cookie, checks the Host and Origin of every
request and requires a CSRF header for every change. It never writes claude's or codex's config files.
