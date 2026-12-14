# Spec: accounts — several logged-in accounts per AI tool, switch a conversation between them

Status: **approved by owner 2026-12-11** · Extends: `docs/specs/engine-agents.md` (§9)

## 1. Intent

The owner wants several accounts per AI tool (claude, codex) logged in at the same time, to run
agents on any of them and, when one account hits its limit mid-task, to continue **the same
conversation, same context** on another account with one command. Today switching means logging
out and back in, which stops everything on the old account.

## 2. Goals

1. Any number of accounts per tool, all logged in at once; each agent runs on a chosen account.
2. One command moves a conversation to another account and continues it in the same pane.
3. Settings, skills, plugins, CLAUDE.md, MCP and conversation history are shared by all accounts
   of a tool; only the login differs.
4. The existing `~/.claude` / `~/.codex` is the account `main` and is never changed.

## 3. Non-goals and anti-goals

- No automatic switching when a limit is hit (later, after real use).
- No agy in this version: it has no config-dir variable and keeps its login in `~/.gemini`.
- **Anti-goal:** cairn reading, copying, printing or moving a credential file. It only checks
  whether one exists.
- **Anti-goal:** removing an account deletes anything shared (history, settings). Removal unlinks
  symlinks; it never follows them.
- **Anti-goal:** one conversation running on two accounts at once (both would write one transcript).

## 4. How it works

An account is a directory `~/.local/share/cairn/accounts/<tool>/<name>/` passed to the tool by its
config-dir variable (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`). The directory holds:

- **private entries** (per account, never linked): the tool's login and account-bound files;
- **a symlink for every other top-level entry** of the tool's base dir (`~/.claude`, `~/.codex`),
  so history and settings are the same files for every account.

Links are refreshed before every launch on an account (a new entry that appeared in the base dir
gets its link; an existing private file is never replaced). The account `main` is the base dir
itself: no variable is set.

Because `projects/` (claude) and `sessions/` + state DBs (codex) are shared, a conversation started
on any account is resumable on any other account with the tool's normal resume (`--resume <id>`,
`codex resume <id>`), from the same directory. Indexing (`agents import/find`) keeps reading the
base dir and sees every account's conversations.

### Tool data (adapter config, not code — §9.1 of engine-agents)

Each adapter gains an `[account]` table; a tool without it has no accounts.

| key | claude | codex |
|---|---|---|
| `env` | `CLAUDE_CONFIG_DIR` | `CODEX_HOME` |
| `base` | `~/.claude` | `~/.codex` |
| `private` | `.credentials.json*`, `.claude.json*`, `policy-limits*`, `remote-settings*` | `auth.json*`, `auth.lock` |
| `shared_dirs` | `projects` | `sessions` |
| `login` | `["claude", "/login"]` | `["codex", "login"]` |
| `logged_in` | file `.credentials.json` exists | file `auth.json` exists |

`private` entries are globs on top-level names (with a trailing `*` so a tool's temporary or backup
copy of a login file is never linked; amended 2026-12-11). `shared_dirs` hold history: they are made in
the base dir when missing, so every account links them instead of growing its own copy. Claude keeps user-level MCP servers and project
trust in `.claude.json`; on `accounts add` cairn copies `~/.claude.json` into the new account
**keeping only the top-level keys `mcpServers`, `projects`, `hasCompletedOnboarding` and `theme`**
(an allowlist: so MCP and trust carry over, and the login, an API key or any key a later version adds
does not; amended 2026-12-11 after review, was a denylist of `oauthAccount` and `userID`). Tokens
inside `mcpServers` (`env`, `headers`) are copied on purpose. That is the only file cairn copies.

## 5. Configuration

```toml
# cairn.toml (global) or projects/<id>.toml (per project wins)
[agents.account]
claude = "work"
codex = "main"
```

Missing → `main`. An unknown account name is a validation error.

## 6. CLI

- `cairn accounts add <tool> <name> [--no-login]` — creates the directory and links, then runs the
  tool's login command in this terminal with the account variable set. Name: `[a-z0-9-]+`, not `main`.
- `cairn accounts ls [--tool T]` — TOOL, NAME, LOGGED-IN (yes/no), RUNNING (conversations running on
  it), DIR. `main` is always listed for each tool with `[account]`.
- `cairn accounts login <tool> <name>` — run the login again (expired token).
- `cairn accounts rm <tool> <name> [--force]` — refuses while a conversation runs on it; asks unless
  `--force`; removes the directory without following any symlink; recorded and undoable like other
  removals except the private login files (say so in the prompt).
- `cairn agents new <tool> --account NAME` — launch on an account (default: §5).
- `cairn agents switch <conv> --account NAME` — the main feature:
  1. if the conversation runs in a pane: stop the tool the way cairn already stops it, wait for exit;
  2. record the new account on the conversation;
  3. resume the conversation in the same pane on the new account (same cwd, same profile).
  Not running → only step 2; the next `agents resume` uses it. Same account → no-op message.
- `cairn agents resume` and every relaunch path use the conversation's recorded account.
- `cairn agents ls --json` carries the account (`account`); the ACCOUNT column of plain `agents ls`
  was dropped by ux-v2 §5 (name or title, tool, project, state, age). `cairn ui` shows the account on a conversation and has
  a key `A` on the conversations list that asks for an account and runs `switch`.

## 7. Doctor

`cairn doctor agents` gains, per account: directory exists, logged in, every non-private base entry
linked (missing link = warn with fix `cairn accounts ls` refreshes on next launch), no link points
outside the base dir.

## 8. Quality bar

- Tests use only the fake tools in `internal/agents/testtool` and temporary HOME/XDG dirs; never the
  real `~/.claude`, `~/.codex`, `~/.claude.json` or tmux default server.
- A test proves `accounts rm` leaves every link target intact.
- A test proves `switch` resumes the same native id with the new variable and never runs two
  processes for one conversation.
- A test proves cairn never opens a private file for reading (exists-check only).
- `go test ./...`, `go vet`, `golangci-lint` clean; docs: `docs/guide/agents.md` gets an Accounts
  section (in English, like the rest of the guide).

## 9. Builder's calls

- Account record storage, event names, exact prompts and error texts.
- How `switch` waits for the old process (reuse the existing stop path).
- Whether `accounts ls` shows codex quota per account (optional; quota is read from shared sessions
  so it may not be per account — show it only if it can be attributed correctly).
