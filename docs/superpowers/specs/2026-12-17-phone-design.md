# cairn on a phone — design

Status: approved by the owner (2026-12-17).

## Intent

The owner leaves a laptop running at work with cairn and its agents, and works from the phone:
reads each session's whole history, writes prompts that run in the agent's own tmux pane, reviews
what an agent changed, starts, resumes and switches sessions. cairn web already has a phone
layout (one column below 700 px, bottom bar, Approve/Deny sheets), but from a phone today you
cannot write a prompt, you see only the last 12 lines, and the only way in is an SSH tunnel.

This is a general cairn feature, not specific to the owner's setup: anyone with cairn and
Tailscale gets it.

## Goals

1. **Reach it from anywhere, privately:** cairn web on the phone through Tailscale, with nothing
   open to the internet.
2. **Use it like an app:** installable to the home screen (PWA): own icon, full screen, no
   browser bar, opens on the last screen.
3. **A conversation reads as a chat:** the whole history from the start (paged), the agent's text
   and the owner's prompts as bubbles, tool calls folded to one line each (`Bash · go test ./...`),
   live while the agent works.
4. **Write prompts:** a composer at the bottom of the conversation. Multi-line text is sent as one
   prompt into the agent's pane and runs there, exactly as typed at the laptop.
5. **See the pane when needed:** a "Screen" view of the live pane text, refreshed while open,
   with a row of keys (1 2 3, Enter, Esc, ↑ ↓, Tab, Ctrl-C) to answer the agent's menus.
6. **Review:** per project, the files changed in the working tree (`git status`) and their diffs,
   readable on a phone; from a diff line, "Reply about this" opens the composer prefilled with
   `path:line`.
7. **Manage sessions with a thumb:** new conversation, resume a stopped one, switch account,
   rename, mark, archive: the existing actions, reachable from the conversation screen with
   44 px targets.
8. **Know when you are needed:** a phone notification when an agent waits, which opens that
   conversation.

## Non-goals

- A native iOS/Android app (the PWA covers it).
- A full terminal emulator in the browser (xterm.js and the like). Real terminal work from the
  phone is what an SSH app over Tailscale is for; the Screen view covers answering menus.
- Editing files or committing from the phone.
- The per-project task manager and notes: a separate project, after this one.
- Any coupling to DevLog or other owner-specific tools.

## Anti-goals (a failure even if it works)

- **Anyone but the owner can drive the agents.** A prompt is code execution on the laptop. The
  server must stay unreachable from outside the tailnet, and every write still needs the login
  cookie, CSRF and same-origin checks as today.
- **Heavy.** No new Go modules, no JS framework, no build step, no external assets. Budget: the
  binary grows by at most ~300 KB; added static JS+CSS at most ~60 KB unminified.
- **A second notion of state.** The chat reads the tool's own transcripts and the pane, as the
  rest of cairn does; nothing is stored twice.
- **Desktop gets worse.** The desktop layout keeps working; phone changes are below 700 px or
  additive.

## Constraints

- Go 1.25 stdlib plus the existing modules (toml, cobra, x/sys). Vanilla JS modules in
  `internal/web/static/js`, served embedded, as today.
- Security model of `docs/guide/web.md` §Security stays: loopback bind, token → cookie, Host/
  Origin/Sec-Fetch-Site/CSRF on every write, actions run only the argv their preview showed,
  output redacted. `--listen` beyond loopback stays read-only.
- Tests never touch the real tmux server, real `~/.claude*`, real tailscale (fake binary, like the
  other fakes).
- Linux and macOS.

## Approaches considered

| | How | Trade-off |
|---|---|---|
| **A. Chat from transcripts + Screen view (picked)** | History parsed from the tool's transcript files (already done for the 12-line tail); prompts go into the pane; the pane text on demand | Whole history, readable on a phone, light; the pane view covers menus the transcript does not show |
| B. Terminal mirror only | Stream the pane (capture-pane) and send keys | Exact, but tiny text, no history beyond the scrollback, painful on a phone |
| C. Native app | Swift/Kotlin client of the JSON API | Months of work, two platforms, store review — for what a PWA gives |

Access: **Tailscale Serve** (picked) over an SSH tunnel (clumsy daily) or `--listen` on a LAN or
public address (unsafe, and not reachable from outside the office network). The owner picked
"as comfortable as possible on the phone, the UI may change for it", and handed the how to us.

## Decided

### Access: Tailscale Serve

- `tailscale serve` proxies `https://<machine>.<tailnet>.ts.net` → `http://127.0.0.1:<port>`.
  cairn keeps listening on loopback only.
- New setting `ui.web.origin` (already named in spec v3 §10 and the decisions table): an
  `https://…` origin whose Host is accepted by `checkHost` and whose Origin is accepted on writes,
  besides loopback. Empty by default: nothing changes for anyone who does not set it.
- New command `cairn web phone` (one command to set it up): checks `tailscale` is installed and
  logged in, reads the machine's DNS name (`tailscale status --json`, `Self.DNSName`), runs
  `tailscale serve --bg <port>` (shows the command first, asks), writes `ui.web.origin`, requires a
  fixed port and the kept token (as `cairn web service` does), and prints the phone URL and a
  pairing code. `cairn web phone --off` undoes the serve and the setting. Its own errors say the
  fix (Tailscale not logged in → `tailscale up`; HTTPS not enabled in the tailnet → the admin page
  to enable it; serve needs operator rights → `sudo tailscale set --operator=$USER`).
- Pairing instead of typing a 64-hex token: `cairn web phone` (and `cairn web pair`) prints a
  one-time 6-digit code valid 5 minutes; the phone opens the URL, the 401 page has a code field,
  a right code sets the same login cookie the token sets. Attempts are rate-limited (5 per code,
  then the code is void). The code is never logged.
- Without Tailscale the SSH tunnel keeps working as documented.

### App: PWA

- `manifest.webmanifest` (name cairn, the existing `cairn.svg` plus PNG 192/512 rendered once and
  embedded, `display: standalone`, theme colours of the palette), `<meta name="theme-color">`,
  `apple-mobile-web-app-capable`, safe-area insets in the CSS.
- A minimal service worker only for install and to show "offline: the laptop is not reachable"
  when the fetch fails. No caching of API data (always live).
- The page remembers the last screen (localStorage) and opens it.

### Conversation screen (phone and desktop)

- Route `/c/<id>` (the existing conversations screen links to it). Top: title, project, tool,
  account, state; a ⋯ menu with the session actions (goal 7).
- **Chat:** new endpoint `GET /ui/chat?conv=<id>&before=<cursor>&n=<k>` returning messages
  oldest→newest with `role` (user | assistant | tool), `kind` (text | tool_use | tool_result),
  `at`, `text`, and for tools a one-line `summary`; the response has a cursor for the older page.
  Same redaction and line sanitising as `TranscriptTail`, same size caps per page. First load:
  the last ~50 messages; scrolling up loads older pages. Tool calls render folded; tapping
  unfolds the (capped) input and result. Live: on the conversation's change event the page
  fetches what is new.
- **Composer:** textarea, Send. New endpoint `POST /ui/send` (conv, text; CSRF) running
  `cairn agent send <id> --stdin` (extend `agent send` with `--stdin` for multi-line text; text
  over 32 KB refused). Delivery: `tmux load-buffer` + `paste-buffer -p` (bracketed paste, so a
  newline does not submit early) + `Enter`, into the conversation's bound pane. Refused with the
  reason when the conversation has no live pane (offer Resume), when it waits on a permission
  prompt (answer it first), or under `--read-only`. Recorded in history like `agent send` today
  (byte count, not the text).
- **Screen:** `GET /ui/screen?conv=<id>` = `capture-pane -p -J` of the bound pane (last ~60
  lines, sanitised, redacted), polled every 1 s while the Screen tab is open and visible. Keys
  row → `POST /ui/keys` (conv, key from a fixed allowlist: `1`-`9`, Enter, Escape, Up, Down, Tab,
  BTab, C-c) → `cairn agent keys <id> <key>` (new CLI verb, same allowlist).

### Review

- Route `/p/<project>/changes`: `GET /ui/changes?project=<id>` runs `git status --porcelain=v2`
  and `git diff` in the project's work trees (see Settled 7), capped (files 200, diff 512 KB,
  per-file 64 KB, truncation said). Rendered as a file list with +/- counts; a file opens a
  unified diff with line wrapping for a phone. "Reply about this" on a line opens the composer of
  the project's most recent live conversation (or a picker if several) prefilled with
  `path:line` and the line.
- Read-only: no staging, committing or reverting from here.

### Notifications

- Reuse the existing push (`notify.url`, ntfy topic or webhook, sent by `cairn agent watch`):
  when `ui.web.origin` is set, each "waiting" notification carries a click URL to `/c/<id>` on
  that origin (ntfy's `Click` header; webhook JSON field `url`). Our call: native Web Push (VAPID
  + RFC 8291 encryption) would remove the ntfy app but adds crypto code and a subscription store;
  revisit if the ntfy step proves annoying.

### Phone layout changes

- Bottom bar: Home (Needs you count), Conversations, Changes, More.
- Conversation list rows open `/c/<id>` (chat) on a phone instead of the preview pane.
- Sheets for actions (already used by Approve/Deny) for the ⋯ menu.
- Composer sticks above the keyboard (`visualViewport`), Send is a 44 px target.

### Laptop stays awake

- Docs (`docs/guide/phone.md`): logind `HandleLidSwitchExternalPower=ignore` on Linux,
  `caffeinate` on macOS, `cairn web service` so the server survives a reboot.
- `cairn web phone` warns when logind would suspend on lid close while on AC (reads
  `/etc/systemd/logind.conf{,.d}`; warning only, never edits system files).

## Settled after the builder check (our calls)

1. **Sending is not a previewed action.** The composer and the keys row are their own write
   endpoints with a fixed argv shape built by the server: `cairn agent send <id> --stdin` (the
   text piped in) and `cairn agent keys <id> <key>`. The typed text is its own confirmation; no
   preview or confirm step. Every other check stays: cookie, Host, Origin, Sec-Fetch-Site, CSRF,
   `--read-only` refuses. Text over 32 KB is refused; keys outside the allowlist are refused by
   both the server and the CLI.
2. **History needs parser work.** `index.Message` today keeps only role, text and time; tool calls
   are dropped. Extend the claude and codex parsers with a full-history reader that keeps
   `kind` (text | tool_use | tool_result) and a one-line tool summary, and pages backwards by byte
   offset (the cursor). v1 chat: claude and codex. agy and any tool without such a reader: the
   text-only messages that exist today plus Screen. One schema for every tool:
   `{role, kind, at, text, summary}`.
3. **Pane binding:** as `agent send` today: a fresh tmux snapshot at send time finds the live,
   not-dead pane whose agent is the conversation, and the existing guard re-checks the pane before
   typing. No pane → refused with Resume offered. Never cached.
4. **When a prompt may be sent:** idle or waiting for input, as today, **and also while the agent
   is working**: claude and codex queue what is typed during a turn, so the phone does not have
   to wait for a turn to end. Refused while a permission prompt is shown (answer it first). A
   missed permission prompt could take the pasted text or the Enter as an answer, so before
   typing, the same pane-text check `approve` uses runs; a prompt seen there refuses the send.
   A test pins it with the approval fixtures.
5. **Origin:** `ui.web.origin` is one `https://` origin. Its host joins `checkHost`'s set and its
   origin the write check. Requests through Serve come from loopback and are writable by design:
   Serve is reachable only from the tailnet. `X-Forwarded-*` and Tailscale identity headers are
   ignored (the cookie is the authority). A login whose Host is the https origin gets `Secure` (a
   loopback login on the same server does not: Safari drops Secure cookies over http);
   `SameSite=Strict` and `HttpOnly` stay.
6. **Pairing:** 6 digits, one live code at a time, 5 wrong tries in total void it (global, since
   behind Serve every request is loopback), 5 minutes. Reaching the page already needs tailnet
   membership, so a guess chance of 5 in 10^6 on top of that is accepted. A right code sets the
   same cookie the token sets. `cairn web pair` needs the running server: it writes the code's
   SHA-256 and expiry to a 0600 file, `<state>/web/pair.json` (not the runtime dir: on macOS it
   follows $TMPDIR, which differs for a launchd job); the server reads and deletes it on use.
7. **Changes scope:** the project root, its extra directories (`project dir`) when they are git
   work trees, and `git worktree list` of the root. Diff against HEAD (staged and unstaged) plus
   untracked files. Git runs hardened: `GIT_OPTIONAL_LOCKS=0`, `--no-ext-diff`, `--no-textconv`,
   `-c core.fsmonitor=false -c core.pager=cat`. Output and the "Reply about this" prefill pass the
   same redaction as everything else.
8. **Notifications** need `cairn agent watch` running, as today; `cairn web phone` checks and says
   how to start it. The click URL names the machine's ts.net host, which is useless outside the
   tailnet; the topic is already a secret. Accepted.
9. **Service worker** is network-only: it never intercepts the 401/pairing page or API calls, and
   only answers a failed navigation with the offline page.

## Left to the builder

- Exact JSON field names beyond the ones above, module split of the JS, CSS details within the
  existing palette.
- How the transcript pager's cursor is encoded (byte offset is the obvious one).
- Which existing actions appear in the ⋯ menu and their order.
- Test structure, following the repo's patterns (fake tailscale binary, fixture transcripts,
  private tmux socket).
