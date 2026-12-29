# cairn

[![ci](https://github.com/mrqwer/cairn/actions/workflows/ci.yml/badge.svg)](https://github.com/mrqwer/cairn/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/mrqwer/cairn)](https://github.com/mrqwer/cairn/releases)
[![license](https://img.shields.io/github/license/mrqwer/cairn)](LICENSE)

Every claude and codex conversation you have had and every agent running now, on all your accounts,
on your laptop or a VPS, in a terminal UI and in a browser, with nothing to configure.

<img src="docs/img/demo-terminal.gif" alt="cairn in the terminal: approve a prompt, search every conversation, continue one on another account" width="100%">

<img src="docs/img/demo-web-home.png" alt="cairn web: Needs you, Working, projects" width="74%"> <img src="docs/img/demo-web-phone.png" alt="cairn web on a phone: approve, deny, open" width="22%">

<sub>Made-up data from `cairn system demo`. The 30-second terminal demo is recorded from
[`docs/demo.tape`](docs/demo.tape) with vhs.</sub>

## Install

```
curl -fsSL https://raw.githubusercontent.com/mrqwer/cairn/main/install.sh | sh   # sha256-checked, ~/.local/bin, no sudo
brew install mrqwer/tap/cairn
go install github.com/mrqwer/cairn/v4/cmd/cairn@latest
```

On Arch Linux: `yay -S cairn-cli-bin` (AUR). One static binary for Linux and macOS, amd64 and arm64 (Linux
is tested daily; macOS builds and passes CI; WSL2 should work but is untested). Reading needs nothing
else; windows need tmux 3.2+. Details: [docs/guide/install.md](docs/guide/install.md); on a Mac, step by step:
[docs/guide/macos.md](docs/guide/macos.md). Upgrading from v3: [docs/guide/upgrade-v4.md](docs/guide/upgrade-v4.md).

## 60 seconds

```
cairn          # your history is there, grouped by repo, "needs you" on top; Enter resumes
cairn web      # the same home in the browser, live; every button shows its cairn command first
cairn init     # optional: pin repos, pick the tmux server, hooks, phone push (4 questions)
```

Every feature, what it is for and its limits: [docs/guide/features.md](docs/guide/features.md).

No data of your own yet, or just curious? `cairn system demo` opens a throw-away cairn with 150
made-up conversations on a tmux server of its own, and removes it when you leave.

## Why not Agent View, claude-squad or agent-deck

| | cairn | the others |
|---|---|---|
| Accounts | move *this* conversation to the account with headroom, same pane (`a`); every account's 5h/week limits in one view | Agent View ignores accounts; switchers flip the global login |
| History | hundreds of claude and codex conversations found on disk, titled, grouped by repo, searchable; Enter resumes in the right directory | Agent View: Claude background sessions only; squad and deck: only what they started |
| Needs you | one list across tools and accounts, the pending command shown, `y` approves from the TUI, the browser, or a phone over Tailscale (`cairn web phone`) | Claude-only, auto-yes or nothing, or no permission view |
| Crashes | declarative workspaces with agents inside; after a reboot `cairn sync` brings every window back; headless on a VPS | respawn by hand, tmux state lost, or a Mac app |
| Trust | the web is the CLI: each action previews and runs the exact argv; plain files; no relay | no other web UI prints its commands |

Where the others are the better pick: Agent View is built into Claude Code, needs no install and
reaches your phone through Remote Control; claude-squad (an agent per worktree) and agent-deck (many
agents in tmux) do one job with less to learn; desktop apps such as Conductor give a graphical diff
review on macOS. cairn needs tmux for windows, reads tool files whose format can change (an adapter per
tool, checked by `cairn doctor`), and its browser actions are as wide as its CLI, so the web listens on
loopback only: a phone reaches it through your tailnet (`tailscale serve`, never public) after pairing.

## The 10 keys you use daily

| Key | Does |
|---|---|
| `Enter` | go to the conversation (resume it in its repo) |
| `/` | filter conversations as you type |
| `y` / `!` | approve the pending prompt once / deny it |
| `a` | continue the conversation on another account |
| `n` | new conversation in this repo (`u` claude, `c` codex) |
| `r` | rename |
| `l` / `h` | expand / collapse a repo |
| `:` | every action, with its command |
| `g` | jump: `g i` needs you, `g d` doctor, `g h` history |
| `?` | help: what each key runs here |

## Layers, when you want them

- **Accounts**: `cairn account add claude work`, then `a` on any conversation; limits with `cairn account usage`. [Guide](docs/guide/agents.md#accounts)
- **Tasks**: a conversation in its own git worktree and branch, reviewed and finished from cairn. [Guide](docs/guide/agents.md#tasks)
- **Project board**: per project a task list and Markdown notes, "what did I do last here": `cairn todo add "…"`, `cairn note`; `T` / `E` (or `N`) in the UI, the Board tab on the web. [Guide](docs/guide/board.md)
- **Declared projects**: tmux windows, directories and defaults in one TOML per project; `cairn sync` makes tmux match. [Guide](docs/guide/workspace.md)
- **Harness**: what each AI tool is set up with (instructions, MCP servers, hooks, skills) on the web's Harness page and `cairn config ls`. [Guide](docs/guide/web.md#harness)

Heavier setups with declared projects: [profiles/](profiles/README.md). A power user's
whole setup, every layer used once: see [profiles/examples/power-user](profiles/examples/power-user/cairn.toml).

## Team hub

Hand a spec, a bug or a "please verify" to a teammate through a small server you run yourself (no
database, no Tailscale needed). Your agent reviews it against your code; people decide and accept. It
stores text only and cannot run anything on anyone's machine.

```
cairn hub serve --data /srv/cairn-hub --behind-proxy
cairn handoff send --to backend --kind bug --ref SHOP-42 --title "Cart total off by one cent" --spec bug.md
```

[docs/guide/hub.md](docs/guide/hub.md)

## cairn-desk

claude and codex on Windows, macOS and Linux, without tmux, in cairn web's app: projects, one
conversation list with state and context use, chat, approval cards, a board and the hub inbox.
`cairn-desk run claude` runs the tool in your terminal and shares it with the page and with
`cairn-desk send`: one queue, typed when the turn ends.

```
# macOS, Linux
brew install mrqwer/tap/cairn-desk
curl -fsSL https://raw.githubusercontent.com/mrqwer/cairn/main/install.sh | sh -s -- --desk
# Windows, in PowerShell
irm https://raw.githubusercontent.com/mrqwer/cairn/main/install.ps1 | iex
# anywhere, from source
go install github.com/mrqwer/cairn/v4/cmd/cairn-desk@latest

cairn-desk
cairn-desk run claude        # in another terminal: the same session in the page
```

Homebrew and both scripts check the archive against the release's `checksums.txt`. On Windows by hand: download
`cairn-desk_windows_amd64.zip` and `checksums.txt` from the
[latest release](https://github.com/mrqwer/cairn/releases/latest), compare
`(Get-FileHash cairn-desk_windows_amd64.zip).Hash` with its line, then `Expand-Archive` it to a folder
on your `PATH` ([steps](docs/guide/desk.md#install)).

[docs/guide/desk.md](docs/guide/desk.md). Upgrading to 4.1: [docs/guide/upgrade-v4.1.md](docs/guide/upgrade-v4.1.md).

## Security

- Phone over Tailscale: `cairn web phone` publishes the web on your tailnet and prints a pairing code ([phone guide](docs/guide/phone.md)).
- The web listens on loopback only, with a per-launch token (or the service's kept one); a phone reaches it through `tailscale serve` on your tailnet and signs in with a one-time 6-digit code (`cairn web pair`: 5 minutes, 5 tries). An SSH tunnel to loopback still works ([guide](docs/guide/web.md#on-a-phone)).
- Every action checks Host, Origin and a CSRF token, and runs only the argv its preview showed.
- Transcripts are never changed or removed, except by `agent rm --purge` (typed confirm), which moves them to cairn's trash; `cairn undo` restores.
- Login files are never copied or printed; plan usage is read with your consent and sent only to the tool's own endpoint.
- Approvals are bound to the exact prompt on screen; there is no "always allow" and no auto-approve.

More: [docs/guide/ui.md](docs/guide/ui.md#security-in-short).

## Maintenance

Releases come from tags, with a generated changelog, signed checksums and SBOMs
([docs/guide/install.md](docs/guide/install.md#release-maintainers)). CI runs the unit and end-to-end
tests (real tmux on private sockets) on Linux and macOS for every change. The ideas it rests on are in
[docs/principles.md](docs/principles.md), design documents in [docs/specs/](docs/specs/), per-command
details in [docs/guide/commands.md](docs/guide/commands.md).

Contributing: [CONTRIBUTING.md](CONTRIBUTING.md). Security reports: [SECURITY.md](SECURITY.md).
MIT licensed ([LICENSE](LICENSE)).
