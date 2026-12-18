# cairn on a Mac: install and set up everything

Step by step, from nothing to every feature working: the terminal UI, the browser, the phone over
Tailscale and push notifications. Written for macOS on Apple Silicon; an Intel Mac works the same
(the release has `darwin_amd64` too).

> **Status.** macOS is covered by CI: every change is built and runs the unit and end-to-end tests
> (with a real tmux) on macOS. The phone features (Tailscale, pairing, chat, Screen, Changes) have
> **not been tried on a real Mac yet**. If a step below fails or reads differently on your Mac, please
> open an issue at https://github.com/mrqwer/cairn/issues with the command, its output,
> `cairn --version` and `cairn doctor` (remove anything private first).

## 1. Prerequisites

**Homebrew.** If `brew --version` fails, install it from https://brew.sh.

**tmux 3.2 or newer.** Reading your history works without it; windows, agents, approvals, sending
prompts and the phone need it.

```
brew install tmux
tmux -V                     # tmux 3.2 or newer
```

**git 2.36 or newer** (for the Changes screen to list worktrees; older git shows the main checkout
only).

```
git --version               # if below 2.36:
brew install git            # then open a new terminal so /opt/homebrew/bin comes first
```

**claude and/or codex, installed and logged in.** Install them the way their vendors document, then
check each starts and is logged in:

```
claude --version
codex --version
```

Optional: `brew install terminal-notifier` (nicer desktop notifications; without it cairn uses
`osascript`, which macOS has).

## 2. Install cairn

The phone features are on `main` and come with the first release **after v3.0.0**. Until that
release exists, install from source; after it, use Homebrew.

**Now (before the next release): from source, with Go.** `go.mod` asks for Go 1.25 or newer.

```
brew install go
go install github.com/mrqwer/cairn/v3/cmd/cairn@main
echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc && exec zsh   # once, if ~/go/bin is not on PATH
cairn --version             # a go install names its commit
cairn web phone --help      # exists: you have the phone features
```

**After the next release: Homebrew** (it also installs the shell completions).

```
brew install mrqwer/tap/cairn
cairn --version
cairn web phone --help      # "unknown command" means the release is still v3.0.0
```

The install script works on macOS too (`curl -fsSL https://raw.githubusercontent.com/mrqwer/cairn/main/install.sh | sh`,
into `~/.local/bin`), but it installs the latest *release*, so it has the phone features only from the
next one. See [install.md](install.md).

Switching from the `go install` binary to Homebrew later: `rm ~/go/bin/cairn`, then run
`cairn web service install` again (step 6), because the launch agent holds the binary's path.

## 3. First run

```
cairn                       # the home: your conversations, grouped by repo; q quits
cairn init                  # optional: 4 questions (repos to pin, tmux server, hooks, phone push)
cairn doctor                # problems only, each with its fix; nothing printed is good
cairn agent doctor          # claude / codex: binary, version, flags cairn uses
```

The first `cairn` imports your existing conversations in the background (it only reads the tools'
files). `cairn init` refuses on a home already set up; change settings then with
`cairn settings <key> <value>`.

cairn keeps its files where it does on Linux: `~/.config/cairn` (settings, projects),
`~/.local/state/cairn` (records, history, the web token), `~/.local/share/cairn` (accounts). Its
runtime files go to `$TMPDIR/cairn-<uid>`, since macOS has no `XDG_RUNTIME_DIR`.

**Which tmux server.** On a fresh home outside tmux, cairn uses a server of its own: attach with
`tmux -L cairn attach`. `cairn init` question 2 lets you choose your own server instead. Details:
[modules.md](modules.md#tmux-server).

To see cairn with made-up data first: `cairn system demo` (leaving it removes everything).

## 4. Accounts (optional)

Only if you have more than one claude or codex login:

```
cairn account add claude work       # makes the account, then runs claude's login in this terminal
cairn account ls
cairn account usage                 # 5-hour and weekly limits per account
```

On macOS Claude Code keeps its login in the Keychain. cairn reads it with `security
find-generic-password` to see whether an account is logged in and to read its plan usage; macOS may
ask once to allow it. Choose **Always Allow**, so the background refresh of the web service does not
ask again. Details: [agents.md](agents.md#accounts).

## 5. Agent hooks (recommended)

Conversations cairn starts (`n u` in the TUI, `cairn agent new`, a resume) get exact states without
setup. For a claude or codex you start yourself in a terminal, install cairn's hooks in the tool's
settings, so they show as waiting and working exactly:

```
cairn agent hooks install --tool claude          # shows the diff of ~/.claude/settings.json, asks
cairn agent hooks install --tool codex --plan    # the diff only
cairn agent hooks status
```

`cairn undo` reverts an install. Approving and sending from the phone still need the conversation to
run in a tmux pane cairn knows (see Troubleshooting).

## 6. The web as a launch agent

```
cairn web service install           # asks, then writes and loads the launch agent
cairn web service status
cairn web --url                     # the URL with the token: open it once in your Mac's browser
```

This writes `~/Library/LaunchAgents/io.github.mrqwer.cairn.web.plist`. It runs
`cairn web --no-open --keep-token --port 7878` (or `ui.web.port` when you set one) on 127.0.0.1,
with the `PATH` of the shell you install from, so it finds Homebrew's tmux and your `claude` and
`codex`. It starts at login, and launchd restarts it when it fails. It is loaded right away with
`launchctl bootstrap gui/<uid> …`. Install it again after your `PATH` changes; `cairn doctor` warns
when the plist's `PATH` finds a tool somewhere else than your shell does.

Optional, to bring your declared projects back at every login: `cairn system tmux service install`
writes `io.github.mrqwer.cairn.tmux.plist` and `io.github.mrqwer.cairn.up.plist` (they run at your
next login; nothing is loaded now). Details: [web.md](web.md#keep-it-running),
[workspace.md](workspace.md#after-a-reboot).

## 7. Phone access over Tailscale

1. **Tailscale on the Mac.** Install Tailscale.app (https://tailscale.com/download) and sign in.
   cairn needs the `tailscale` command: in Tailscale.app open **Settings → Install CLI**
   (or `brew install tailscale`). Check: `tailscale status`.
2. **HTTPS in the tailnet.** In the admin console, https://login.tailscale.com/admin/dns, turn on
   MagicDNS and **HTTPS Certificates**.
3. **Tailscale on the phone**, signed in to the same account.
4. **Publish and get a code:**

   ```
   cairn web phone
   ```

   It prints each step first (`tailscale serve --bg 7878`, `ui.web.origin = "https://<mac>.<tailnet>.ts.net"`,
   `launchctl kickstart -k gui/<uid>/io.github.mrqwer.cairn.web`) and asks; `--yes` skips the
   question. Then it restarts the web service, says whether `cairn agent watch` runs, and prints the
   address and a pairing code like `123 456`.
5. **Open it on the phone and pair.**
   - **iPhone (Safari):** open the address, then Share → **Add to Home Screen** *first*. Open cairn
     from the new icon and enter the code there. A Home Screen app does not share Safari's cookies,
     so a code entered in Safari does not sign the icon in. Code expired meanwhile? Run
     `cairn web pair` on the Mac for a new one.
   - **Android (Chrome):** open the address, enter the code, then **Add to Home screen** (or
     **Install app**); it shares Chrome's cookies and stays signed in.

The code works once, for 5 minutes and 5 tries. To stop serving: `cairn web phone --off`.

## 8. Notifications

**Desktop.** `cairn agent watch` notifies when a conversation waits, finishes or fails. On macOS
`cairn agent watch install` is refused (it writes a systemd unit), so run the watcher in a tmux window
that stays open:

```
tmux new-window -d -n watch 'cairn agent watch'      # inside your tmux session
```

**Phone push (ntfy).** Install the ntfy app on the phone and subscribe to a topic with a long random
name (the name is the secret). Then:

```
cairn settings notify.url https://ntfy.sh/<your-topic>
```

With the watcher running, each notification also goes to the topic; tapping it opens the
conversation's chat when the page is installed. The push holds only the conversation's name, state and
project. Details: [agents.md](agents.md#notifications-and-jump).

## 9. Keep the Mac awake

A sleeping Mac cannot answer the phone.

- **Closing the lid sleeps the Mac**, even with `caffeinate` running (`caffeinate -s` only prevents
  idle sleep, and only on power).
- Either keep the lid open, plugged in, and run `caffeinate -s` in a tmux window;
- or use clamshell mode: power adapter, external display, keyboard and mouse connected, then close the
  lid.

## 10. Check that it works

- [ ] `cairn doctor` prints no problem; `cairn agent doctor` shows claude / codex ok.
- [ ] `cairn` lists your conversations; `n u` on a repo starts claude in a new tmux window.
- [ ] `cairn web service status` says enabled and active; `cairn web --url` opens the home.
- [ ] On the phone, the Home Screen icon opens cairn signed in; Home shows Needs you / Working.
- [ ] Open a running conversation's chat, send "say hi": it appears in the pane and the reply arrives.
- [ ] The **Screen** tab shows the pane; Escape works there.
- [ ] A prompt that asks permission shows as a card; Approve answers it.
- [ ] **Changes** on a project shows the diff of a file you edited.
- [ ] With `notify.url` set and the watcher running, the phone gets a push when an agent finishes.

## 11. Troubleshooting

| You see | Do this |
|---|---|
| `fix: install tmux 3.2 or newer` | `brew install tmux`; if the web service cannot find it, `cairn web service install` again from a shell where `which tmux` works |
| `the tailscale command is not installed` | Tailscale.app → Settings → Install CLI, or `brew install tailscale` |
| `tailscale is not running or not logged in` | open Tailscale.app and sign in; `tailscale status` must list the Mac |
| `tailscale reports no DNS name` | turn on MagicDNS in the admin console |
| `tailscale serve` fails about HTTPS or certificates | turn on HTTPS Certificates at https://login.tailscale.com/admin/dns |
| `cairn web needs a fixed port first` | `cairn web service install` (port 7878) or `cairn settings ui.web.port 7777` |
| Phone shows "Open the URL printed by cairn web --url" and a code field (401) | not signed in: enter a fresh code from `cairn web pair`. A wrong, used, expired or fifth-try code shows the same page again |
| Phone shows "This address is not cairn web's own" (421) | `ui.web.origin` is not set or the service did not restart: check `cairn settings ui.web.origin`, then `launchctl kickstart -k gui/$(id -u)/io.github.mrqwer.cairn.web` (or run `cairn web phone` again) |
| Send refused: "no prompt box", "a menu is on screen" | the tool shows a menu or picker, not its input box: open **Screen**, press Escape (or pick an option), then send |
| Send refused: "waits on a permission prompt" | answer the prompt first (Approve / Deny) |
| Send refused: "no live pane" / **Resume** instead of Send | the conversation does not run in a tmux pane cairn knows (it ended, or you started it in a plain terminal): tap Resume, or `cairn agent open <id>` on the Mac |
| Card says "not started by cairn: answer it in its pane" | cairn did not start that conversation; start conversations through cairn (`n u`, `cairn agent new`, resume) to approve them remotely |
| Phone cannot reach the address at all | the Mac sleeps (step 9), or the phone's Tailscale is off |
| macOS keeps asking about "Claude Code-credentials" | choose **Always Allow** |
| "cannot be opened because the developer cannot be verified" on a binary you downloaded in a browser | `xattr -d com.apple.quarantine /path/to/cairn` (Homebrew, `go install` and `install.sh` are not affected) |
| Notifications do not appear | `cairn agent watch` must be running (step 8); check that notifications are allowed in System Settings → Notifications |

Lost the phone: remove it from the tailnet in the Tailscale admin page, or run
`cairn web phone --off`. To sign every browser out, delete `~/.local/state/cairn/web/token` and run
`launchctl kickstart -k gui/$(id -u)/io.github.mrqwer.cairn.web`; then pair again.

## 12. Uninstall

```
cairn web phone --off                       # stop tailscale serve, unset ui.web.origin
cairn web service uninstall                 # remove the web launch agent and stop it
cairn system tmux service uninstall         # if you installed it (the tmux server keeps running)
cairn agent hooks uninstall --tool claude   # and --tool codex, if installed
cairn system nvim uninstall                 # if you installed the Neovim plugin
brew uninstall cairn                        # or: rm ~/go/bin/cairn, or rm ~/.local/bin/cairn
```

Then, to remove cairn's data too: `rm -rf ~/.config/cairn ~/.local/state/cairn ~/.local/share/cairn ~/.cache/cairn`.
`~/.local/share/cairn/accounts` holds the extra accounts' logins: those accounts are logged out when
you delete it. Your claude and codex transcripts (`~/.claude`, `~/.codex`) are the tools' own and are
not touched.
