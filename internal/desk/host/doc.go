// Package host runs claude or codex in a pseudo terminal (pty on Linux and
// macOS, ConPTY on Windows) shown in the person's terminal, and lets the
// desk UI and the cairn-desk CLI type into the same session without
// clashing.
//
// # Registry and channel
//
// Each host writes <state>/hosts/<id>.json (0600, dir 0700): Info, with a
// random secret. It listens on a unix socket (0600, in that dir or, when
// the path is too long for a socket, in a private <tmp>/cairn-desk-<uid>)
// or on a named pipe whose DACL grants only the current user. A request is
// one JSON line carrying the secret; the answer is one JSON line. The file
// and the socket go when the host ends; List ignores (and removes) the
// files of hosts that died (pid gone or reused: the process start time
// differs).
//
// # One queue
//
// The host is the only writer to the tool's input. Keys typed in the
// terminal always go straight through. Messages from the UI and the CLI
// (Send) wait in one FIFO; the host types the next one only when the
// tool's turn has ended (state idle), no permission prompt is open, and
// the terminal has had no keystroke for Options.Quiet (3 s). Typing is a
// bracketed paste (when the tool turned bracketed paste on, as claude and
// codex do; control characters other than newline and tab are dropped, so
// the text cannot end the paste or press keys), a short pause, then Enter
// — as cairn's tmux PasteText does. The state turns working at once, so a
// second message waits for the next turn end.
//
// # State and conversation
//
// From hooks the host adds for its child only (the person's settings are
// not touched): claude gets --settings <state>/hosts/<id>-settings.json
// whose hooks run `cairn-desk hook --registry <file> <Event>`; codex gets
// -c notify=[cairn-desk, hook, --registry, <file>, codex] (this replaces
// a notify the person configured, for this session). SessionStart and
// Stop make claude idle, UserPromptSubmit and tool hooks working,
// PermissionRequest (or a permission Notification) waits; codex's
// agent-turn-complete makes it idle. The conversation id is claude's
// session_id or codex's thread-id. Stop does not run when the person
// interrupts claude, so a lone Esc or Ctrl-C from the terminal while
// working or waiting makes the state idle too. If claude reports nothing
// within Options.Grace after the host typed (or started it), the state
// falls back to idle; codex, which has no turn-start hook, stays working
// until its turn-complete notify.
//
// # Approvals (claude)
//
// The PermissionRequest hook reports the prompt to the host and returns at
// once with no decision, so claude shows its own prompt in the terminal
// right away. The host lists the prompt (Approvals). The first answer
// wins:
//
//   - In the terminal: the person's first keystroke after the prompt
//     appeared hands the prompt to the terminal; it leaves Approvals and
//     Answer returns ErrAnswered. A later hook (PostToolUse,
//     UserPromptSubmit, Stop) also closes it.
//   - From the UI or CLI: Answer types what cairn's tmux approve types,
//     "1" (the one-time "Yes", never "don't ask again") or Escape (no), as
//     long as the prompt is still open and untouched; a second Answer
//     gets ErrAnswered.
//
// Only the oldest open prompt can be answered (claude shows one at a
// time). codex has no permission hook: its prompts are answered in the
// terminal only.
package host
