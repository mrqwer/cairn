# cairn-desk: one UI with cairn web, and a session host shared by terminal, UI and CLI

Approved by the owner on 2026-12-25. Replaces the desk-only UI. Takes the useful parts of PR #9 (justcatboy).

## Goals
1. **One UI.** cairn-desk serves the same frontend as cairn web (`internal/web/static`): same look, same screens. desk answers the same `/ui/*` endpoints from its own sessions (no tmux). Things that need tmux (terminal screen, raw keys) are switched off by a capability list in `/ui/state` and hidden by the UI. Desk-only features (approval cards for JSON-protocol sessions, the hub tab) move into the shared frontend behind capabilities. Any later UI change lands in both apps.
2. **Session host.** `cairn-desk run [--account NAME] claude|codex [args]` runs the real tool in a pseudo console (ConPTY on Windows from PR #9, pty on Linux/macOS via golang.org/x/sys; no new deps). The user's terminal is relayed both ways. The host is the only writer to the tool's input; it listens on a local channel (unix socket 0600 in the state dir / named pipe with an owner-only DACL) where desk UI and CLI submit input.
3. **One queue, no conflicts.** Messages from UI and CLI (`cairn-desk send SESSION TEXT`, `cairn-desk queue SESSION`) enter one FIFO in the host. The host types the next one only when the tool's turn has ended AND the terminal has had no keystrokes for 3 s. Terminal keystrokes always go straight through (the human at the keyboard wins). The queue is visible in the UI (list, drop, reorder) and in the CLI.
4. **What the UI shows comes from the conversation log** (claude/codex JSONL), via the shared history reader, never from screen scraping. Includes PR #9's history fixes (mid-turn messages, compaction marks).
5. **Approvals.** For hosted sessions, claude's permission requests reach desk through a hook; they can be answered in the terminal or as a card in the UI; the first answer wins, the second gets "already answered".
6. **Status** (working / waits on you / idle) comes from hooks and the log, not from claude's undocumented `sessions/<pid>.json`. No take-over that kills a process: a session belongs to its host; others attach.
7. Closing the terminal ends the hosted session like plain claude. Sessions started from the UI without a terminal keep using the JSON protocols (stream-json / app-server) with cards.

## From PR #9
Take: saved-history read + continue; history reader fixes; one conversation list with status and context use; accounts — but on cairn's existing `internal/agents/account` package, not a second implementation; the ConPTY code as the Windows half of the host. Drop: take-over via ending the claude process; the desk-only UI. Credit the author with `Co-authored-by: justcatboy <324283884+justcatboy@users.noreply.github.com>` on commits that carry their code.

## Non-goals
Remote control of other people's agents. tmux on Windows. agy in desk.

## Done when
Same UI in both apps (browser e2e screenshots at 1280 and 390 px for desk too); `cairn-desk run` + UI send + CLI send on one session, queued in order, tested with a fake tool on Linux, macOS (CI) and Windows (CI); approval answered from UI for a hosted session with a fake hook; `go test -p 4 ./...`, lint, CI green on 3 OSes.
