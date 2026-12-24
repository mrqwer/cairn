# cairn hub + cairn-desk — design

Status: approved by the owner, 2026-12-24 (release v4.1.0 approved).

## Intent

Teams (backend, frontend, QA) agree on what to build through specs sent in DMs; the small
questions eat time and get lost. cairn should let each person's agents prepare a spec, hand it
to a teammate, let the teammate's agent review it against *their* code, and end with a contract
both sides can check — with people deciding, not agents chatting.

At the same time cairn must reach Windows and people without tmux, without changing the owner's
tmux-based cairn.

## Goals

1. **cairn hub** — a small self-hosted team server: handoffs (spec + structured thread + final
   contract), members, notifications. Any network: LAN at work, VPS, Tailscale — Tailscale is
   optional.
2. **Handoff flow** usable from an agent (MCP tools) and from a person (CLI, web, phone).
3. **cairn-desk** — a second binary for Windows/macOS/Linux, no tmux: runs claude and codex
   through their structured protocols, local web UI (chat, approvals, projects, board), hub
   client.
4. One repo, shared packages; no duplicate implementations of board, adapters, history, hub
   client.

## Non-goals (this release)

- Remote control of another person's agents. **Never**: the hub cannot start, stop, prompt or
  approve anything on a member's machine. Each agent is controlled only by its owner, locally
  (or from the owner's own phone, as today).
- Code, diffs or files on the hub. Only spec text, thread messages, contracts, statuses.
- agy in cairn-desk (no structured protocol). A desktop wrapper (Wails/Tauri). Full A2A protocol.
- Replacing tmux in cairn. cairn stays as it is.

## Anti-goals (failure even if it "works")

- Free-form agent-to-agent chat. Research (MAST, arXiv 2503.13657; multi-agent debate papers
  2509.05396, 2509.23055) shows unstructured multi-agent talk fails through role drift,
  misalignment, missing verification and sycophantic premature consensus. So: structured points,
  evidence required, progress-based stopping, people decide.
- A hub that is open without TLS and auth.
- New heavy dependencies, a database, a JS build step.

## Approaches considered

A. Git-based (PRs/issues in a specs repo): little new code, but slow, GitHub-bound, noisy.
B. **Own small hub (chosen)**: realtime notifications, enforced rules, no third-party platform.
C. Messenger transport (Slack/Telegram): fast, but no structure or limits.

For Windows: WSL2 (works today), psmux (tmux-compatible, Windows), Zellij backend, own pty
manager. **Chosen:** a separate no-tmux app driving agents through their JSON protocols
(`claude -p --input-format stream-json --output-format stream-json` with
`--permission-prompt-tool`; `codex app-server` JSON-RPC). No terminal emulation at all.
cairn on Windows remains WSL2.

## Architecture

```
            cairn hub (team server, files, no DB)
            members · handoffs · threads · contracts · events
                 ▲ HTTPS + member token        ▲
   cairn (tmux, owner's tool)            cairn-desk (any OS)
   + hub client, MCP tools               runner(claude json, codex app-server)
                                         local web UI · hub client · MCP tools
```

### Shared packages (OS-neutral, build with GOOS=windows)
- Fix the four blockers so they build on Windows: `internal/xdg`, `internal/history`,
  `internal/events`, `internal/ui/style` (split Unix code into `_unix.go` files with a
  `_windows.go` counterpart; no behaviour change on Linux/macOS).
- Then `internal/board`, `internal/agents/adapter`, `internal/agents/index` are reusable.
- New: `internal/hub` (server), `internal/hub/client`, `internal/handoff` (model + rules).
- CI: `GOOS=windows go build ./cmd/cairn-desk` and `go vet` of the shared packages, required.
  Plus a `windows-latest` test job for cairn-desk and the shared packages.

### Hub
- `cairn hub serve --listen ADDR --data DIR [--cert F --key F | --insecure-http]`. Plain HTTP
  only with the explicit flag (for a trusted LAN/tests); otherwise TLS from given files, or run
  behind a reverse proxy / Tailscale serve with `--behind-proxy` (listen on loopback only).
- Same subcommand in both binaries (`cairn hub …`, `cairn-desk hub …`).
- Storage: files under `--data` (JSON, atomic writes, flock-equivalent per OS), mode 0600.
- Members: `hub invite NAME [--role backend|frontend|qa|other]` prints a one-time join code
  (expires 24 h); `hub join URL CODE` on the client stores a member token (0600) and the hub
  URL in settings; `hub members`, `hub remove NAME`. Tokens are random 256-bit, stored hashed
  on the hub. Every request: bearer token. Rate limit on join.
- Events to clients: SSE stream `/v1/events` (same pattern as cairn web); clients reconnect
  with last event id.
- API (JSON, versioned `/v1`): handoffs CRUD-lite, messages, state transitions, contract
  upload, members list, events.

### Handoff model (`internal/handoff`)
- Handoff: id, title, from, to (member or role), spec (markdown, ≤256 KiB), contract (optional:
  OpenAPI fragment / JSON Schema / plain text, ≤256 KiB), state, thread, created/updated.
- States (borrowed from A2A): `submitted → working → input-required → completed | rejected |
  canceled`. `input-required` = waiting on a person.
- **Team workflow fields** (the owner's team: QA finds bugs with its agents and files them in
  Jira; backend/frontend pull tasks through their agents' Jira MCP and hand work to each other):
  - `kind`: `spec` (work for the receiver), `bug` (a defect report, usually from QA), `verify`
    (please check this is fixed).
  - `ref`: free-text link to the external tracker (`PROJ-123` or a URL). cairn does not talk to
    Jira; the agents already do through their own MCP. cairn only stores and shows the link.
  - `parent`: the handoff this one came from, so a chain bug → backend fix → frontend spec →
    QA verify is one traceable tree.
  - `verify_by` (optional role/member): when the handoff completes, the hub creates a child
    `verify` handoff to it, carrying the contract and the resolved points.
- **Fast path, no discussion:** a handoff the sender marks `direct` goes straight to the final
  call; the receiver accepts (or opens a point, which turns it into a normal discussion).
- Message kinds: `question`, `proposal`, `objection`, `answer`, `decision`, `note`. Author is
  `member` or `member's agent` (marked). Agent messages of kind question/objection/proposal must
  carry at least one `evidence` reference (file path[:line] in the author's repo, free text,
  never file content).
- **Discussion = open points, not a chat.** A handoff carries a list of *points* raised against a
  spec revision. Point: id, kind (`question` | `objection` | `proposal`), class (`fact` |
  `decision`), text, evidence[], status (`open` | `resolved` | `needs-person`), resolution.
  Each message either opens a point, answers one, resolves one (raiser accepts), or posts a
  spec revision. Free text outside a point is a `note` and does not count as progress.
- **Who may resolve what (from HiL-Bench/MuddleBench: agents under-ask and silently pick a
  value):** agents may resolve only `fact` points (names, formats, existing endpoints — things
  checkable in code), and only with evidence. `decision` points (product choices, trade-offs,
  scope, breaking changes) go straight to `needs-person`; the agent attaches 2–3 options with
  trade-offs so the person answers with one tap. An agent changing its position must cite new
  evidence (anti-sycophancy, multi-agent debate papers).
- **Stopping is by progress, not by a fixed count (from "evidence novelty" / stagnation
  stopping in debate research):** the hub tracks whether each agent turn made progress (a new
  point, a resolved point, a new revision, new evidence). Two consecutive agent turns without
  progress end the agent exchange: the handoff moves to `input-required` with a summary of open
  points. When no open points remain, the hub moves to *final call* (below).
- **Owner sets the mode per handoff** (default in settings): `review` — every agent message is
  a draft the owner sends; `facts-auto` (default) — agents exchange and resolve `fact` points
  by themselves, everything else waits for people; `manual` — agents only draft for the owner.
  A runaway guard (default 20 agent turns per handoff, configurable) only protects the budget;
  it is not the discussion rule.
- **Final call (from the Rust RFC final-comment-period):** with no open points, the hub posts a
  closing proposal: spec revision + contract + the list of resolved points. Both people accept
  with one action; any new objection cancels the final call and reopens discussion. Only people
  accept, decide or close; the agent token cannot.
- **Attention budget:** people are notified only for: a new handoff to them, a point that needs
  them, a final call, a closed handoff. The rest is a digest in the handoff view.
- Nothing leaves a machine without its owner's send: agent-drafted handoffs and replies are
  saved locally as drafts; the owner confirms (CLI/web/phone, or an opt-in per-handoff
  mode `facts-auto`, which still stops by the progress rule).

### Notifications
- cairn and cairn-desk keep a hub client running inside the web service; new handoff /
  message / state change → web UI badge + existing notify path (desktop notification, phone
  web push already in cairn web) and an `input-required` entry in "waiting for you".

### Agent tools (MCP)
- `cairn mcp` / `cairn-desk mcp` (stdio MCP server, registered through the existing harness
  setup): `handoff_draft(to, title, spec, contract?)`, `handoff_inbox()`, `handoff_show(id)`,
  `handoff_reply(id, kind, text, evidence[])`. Drafts only; sending is the owner's action
  (unless auto-send is on for that handoff).
- The receiving agent is started by its owner ("review handoff #12") — the hub never starts it.

### Contract outcome
- On `completed`, the contract is downloadable (`hub handoff contract ID > api/contract.yaml`)
  and the local app offers to save it into the project at a configured path
  (`handoff.contract_dir`, default `contracts/`). Generating contract tests (Pact/Schemathesis)
  is left to the agents via the spec; cairn does not bundle test tools.

### cairn-desk
- Single Go binary, no tmux, no cgo. `cairn-desk` starts the local web UI on 127.0.0.1 (opens
  the browser), same security model as cairn web (token cookie, Host/Origin/CSRF checks).
- Runner (`internal/runner`): per conversation one child process.
  - claude: `claude -p --input-format stream-json --output-format stream-json --verbose
    [--resume ID] --permission-prompt-tool mcp__cairn__approve` with cairn-desk's MCP server
    providing `approve`, which blocks until the person answers in the UI.
  - codex: `codex app-server` (stdio JSON-RPC): thread/start, turn/start, item/* notifications,
    server-initiated approval requests answered from the UI.
  - Events normalised to one model: message, tool call, approval request, turn end, error.
  - Child processes in their own process group/job object; stop = graceful then kill.
- UI (vanilla JS like cairn web, no build step): projects list, conversations, chat with
  streaming, approval cards (allow once / deny), board (tasks + notes, shared `internal/board`),
  hub inbox (handoffs, thread, contract).
- Conversations persist via the tools' own history (claude jsonl, codex sessions) read with the
  shared index; cairn-desk keeps only its own small state file.
- Projects: a list of folders the person adds in the UI (no workspace/tmux layout).

## Delivery order (one night, parallel agents in worktrees)

1. Shared base packages build on Windows + CI windows job (unblocks everything).
2. `internal/handoff` + `internal/hub` server + client + CLI (`hub serve/invite/join/…`,
   `handoff ls/show/send/reply/decide`).
3. MCP tools + notifications + hub inbox in cairn web.
4. cairn-desk: runner (claude, codex) + UI + hub inbox.
5. Docs (`docs/guide/hub.md`, `docs/guide/desk.md`), reviews, fixes, release v4.1.0
   (cairn-desk added to goreleaser for windows/darwin/linux).

## Constraints

- Tests use fake `claude`/`codex` binaries only; never the real tools; never the user's real
  homes or default tmux server.
- No new third-party dependency except, if unavoidable, none — MCP and JSON-RPC are written on
  stdlib (both are small JSON-over-stdio protocols).
- Old configs keep loading; cairn without a hub behaves exactly as v4.0.

## Decisions after the builder check (owner's calls marked "my call" are the designer's)

- **Windows file safety (my call):** `fsx` beneath-reads on Windows resolve the path, reject any
  reparse point (symlink/junction) on the way with Lstat, and check the result stays under the
  root. Weaker than openat/O_NOFOLLOW (a race window exists); documented. Step 1 covers every
  Unix import the shared packages pull in (`board/store.go`, `fsx/beneath*`, `agents/index`,
  `agents/conv`, the parts of `internal/agents` index uses), splitting tmux/launch code out of
  what index imports where needed.
- **MCP registration (my call):** never write the user's tool configs. cairn-desk passes its MCP
  server per process (claude `--mcp-config <tmp json>`; codex `-c mcp_servers.cairn.command=…`).
  cairn adds the same per-process flags to claude/codex launches only when a hub is joined
  (adapter field `mcp_args`, rendered like `add_dir`).
- **Accounts and state (my call):** cairn-desk v1 uses each tool's default login only. Its state
  lives in its own dir (`cairn-desk` under the OS state/config dirs); it does not share state
  with cairn on the same machine. Joining the hub is per app.
- **Role recipients (my call):** a handoff to a role can be answered by any member with that
  role; the first person who replies becomes its receiver. Either side's person may post
  `decision`; `completed` needs an accept from the sender's person and the receiver's person.
  `rejected`/`canceled` by either side's person (sender cancels, receiver rejects).
- **Spec versions (my call):** the spec is revisioned. The sender, or the receiver accepting a
  `proposal`, posts a new revision; old revisions are kept; messages and the contract name the
  revision they refer to.
- **Agent vs person (my call):** each member gets two tokens at join: a person token (CLI/UI)
  and an agent token (MCP). The hub rejects `decision`, state changes and accepts made with
  the agent token, and counts agent turns by token. This guards against mistakes and
  misbehaving agents; a member deliberately misusing their own person token is out of scope
  (teams trust their members).
- **cairn-desk notifications (my call):** badge and title count in the browser tab plus an OS
  toast without dependencies (Linux notify-send, macOS osascript, Windows PowerShell toast).
  Phone access for cairn-desk is out of scope for this release.
- **Release:** owner approved: tag and publish v4.1.0 when reviews are clean and CI is green.

## Left to the builder

Exact JSON shapes of the hub API, file layout under `--data`, UI layout details, the Windows
lock primitive (LockFileEx via x/sys/windows), retry/backoff values.

## Acceptance scenario (simulated team)

An e2e test runs one hub and three members on one machine, each with its own home, state dir and
fake agent tool: `qa`, `backend`, `frontend`.
1. qa's agent drafts a `bug` handoff (ref `SHOP-42`) to role backend; qa sends it.
2. backend gets the notification; backend's agent opens a `fact` question with evidence; qa's
   agent answers; the point resolves; final call; both people accept → completed.
3. backend's agent drafts a `direct` `spec` child handoff to frontend with a contract and
   `verify_by: qa`; frontend accepts at once (fast path) → completed.
4. frontend's agent raises a `decision` point on a second spec → `needs-person`; frontend's
   person picks an option; final call; accepted.
5. The hub creates the `verify` handoff to qa; qa's agent reports, qa closes it.
Checks: agent tokens cannot accept/decide/close; two no-progress agent turns stop the exchange;
notifications fire only for the four kinds; nothing but text reaches the hub.

## Team practice (from how big-tech teams work; added 2026-12-24)

Sources: Google eng-practices (review speed: respond within a day, optimise team speed; small
changes; LGTM with comments), Stripe API review (written proposal, most approvals async, live
discussion only for hard cases, automated checks before a human), Meta (time-in-review metric
with a guardrail against rubber-stamping), RFC practice ("an RFC without a deadline and a
decider is just a long email"; Squarespace "Yes, if"), interruption research (15–30 min to
rebuild context after an interruption).

- **Spec template.** Every `spec`/`bug` handoff body follows: Context · What is needed ·
  Contract (API/fields/errors) · Acceptance criteria · Out of scope. Agents draft with it;
  QA's `verify` uses the acceptance criteria. A missing section is a hub warning, not a block.
- **One change per handoff.** Spec over 16 KiB → warning "split it?" (soft limit; hard cap
  stays 256 KiB).
- **Decider and due.** Each side has one deciding person (sender; receiver once claimed).
  Optional `due` (date). The inbox sorts by due, then by waiting time.
- **"Yes, if".** `accept` may carry conditions (text); the handoff completes, the conditions are
  listed on the completed handoff and in the verify child as checks.
- **Escalate to a call.** A person can mark a point `needs-call`; it stays `needs-person` and
  the handoff shows a short agenda (all `needs-call` points with options) to paste into a
  meeting. Live talk only for hard cases.
- **Agent first pass.** When a handoff arrives, the receiver's agent (started by the receiver)
  pre-reviews it: fact points it can close with evidence, decision points with options. The
  person sees a 3-line summary first, not the raw thread.
- **Waiting time, not just state.** Every handoff shows "waiting on <member> for <duration>";
  the hub keeps per-handoff time-in-state. No leaderboards.
- **Fewer interruptions.** Immediate notification only when you are blocking someone
  (`needs-person` on your side, final call, a new handoff with due ≤ 1 day). Everything else
  goes into a digest (settings: `hub.digest = "09:00,14:00"`, default) and the inbox badge.
  Settings `hub.quiet = "19:00-09:00"` holds even immediate ones until the end of quiet hours.
