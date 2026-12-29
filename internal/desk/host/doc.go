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
// A queued message is never typed onto a half-typed draft. The host
// follows the terminal's input line: printable keys and pasted text add
// to it, Backspace takes away; Enter (but not claude's backslash-Enter
// newline), Ctrl-U, Ctrl-C, Esc Esc and claude's UserPromptSubmit empty
// it. Keys that do not type (arrows, Tab, Shift+Tab, Ctrl-O, modifiers)
// do not count. Until claude's SessionStart (or the grace below) nothing
// starts a draft: there is no input line yet, and what comes is the
// terminal's replies to the tool's startup queries. While the line holds
// text the queue is held and Status.Held says "unsent text in the
// terminal (N characters typed at HH:MM:SS)" (the UI and `cairn-desk
// queue` show it). The person can release it from elsewhere (Release:
// the UI's "Type anyway", `cairn-desk queue SESSION --release`): the next
// message is typed once the tool is idle, and the line goes with it.
//
// Terminal reports are not keystrokes: focus in/out, mouse, cursor
// position, any CSI with a private marker (< = > ?: device attributes,
// kitty keyboard flags, DECRQM) or an intermediate byte ($ y), status
// and window reports, control strings up to BEL or ST (OSC colours, DCS
// XTVERSION, DECRPSS, XTGETTCAP, DA3; APC, PM, SOS) and the paste markers
// themselves neither reset the quiet time, nor start a draft, nor answer
// a prompt. win32-input-mode keys (Windows) are decoded as keys. A
// sequence or character cut by a read boundary waits for the next reads,
// up to 50 ms from its start (a lone Esc is then the key), so its tail is
// never read as typed text.
//
// With CAIRN_DESK_DEBUG_INPUT=1 in its environment the host appends to
// <state>/hosts/<id>-input.log (0600, kept) a line each time the draft
// flag changes: time, reason, length, state and the read's bytes, typed
// text as <text:N> (=2: as typed).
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
// within Options.Grace after the host typed (or started it, or a prompt
// was answered) and has drawn nothing for 2 s (its spinner keeps it
// working), the state falls back to idle; codex, which has no turn-start
// hook, stays working until its turn-complete notify.
//
// # Approvals (claude)
//
// The PermissionRequest hook reports the prompt to the host and returns at
// once with no decision, so claude shows its own prompt in the terminal
// right away. The host lists the prompt (Approvals). The first answer
// wins:
//
//   - In the terminal: the person's first key in the prompt (not a
//     terminal report) hands it to the terminal; it leaves Approvals and
//     Answer returns ErrAnswered. A digit or Enter answers it: working,
//     with the grace fallback above (a "No" ends the turn without a
//     hook); Esc or Ctrl-C says no and makes the state idle. PostToolUse
//     closes only the prompt of the call that finished; UserPromptSubmit
//     and Stop close all.
//   - From the UI or CLI: Answer types what cairn's tmux approve types,
//     "1" (the one-time "Yes", never "don't ask again") or Escape (no), as
//     long as the prompt is still open and untouched; a second Answer
//     gets ErrAnswered.
//
// Only the oldest open prompt can be answered (claude shows one at a
// time). codex has no permission hook: its prompts are answered in the
// terminal only.
package host
