# Command details

The `--help` of each command is short: a one-line summary, usage, flags and at most three
examples. How a command works, its edge cases and what undo does are here, per command.
The verb map (which old spelling became which) is in [migration.md](migration.md#new-verbs).

## `cairn agent clean`

Proposes archiving conversations that are empty (no user message at all), and with --older
(30d, 12h) also those last active before that age. It never proposes one you curated (a name
you gave, a project you chose with agent move, any tag, open and important included) or one
that is running. It lists them and asks on a terminal; --yes archives without asking.
Archiving is one history event: cairn undo (or agent open / unarchive) brings them back.
Transcripts and the tools' own data are never touched.

## `cairn agent doctor`

Checks each tool without starting a conversation: the binary, its version,
that the flags and subcommands the adapter uses are in its --help, that the
list output parses and that the hook file is valid. Exit code 1 only on a fail.

## `cairn agent fork`

Fork a conversation with the tool's own fork (claude --fork-session, codex fork): the new
conversation starts with the history of the old one and goes its own way. It is recorded
as forked from the old one, in the same project, task and directory, in a new agent pane.
A tool whose adapter declares no fork is refused; cairn never copies a conversation itself.

cairn undo of this removes the pane binding only; the record stays listed.

## `cairn agent import`

Records the conversations of the configured tools not recorded yet (unnamed, stopped),
names unnamed ones from the old session registry (--names, default
~/.local/share/ai-sessions.tsv, when it exists; one recorded event) and gives a project
to conversations without one from their cwd (the deepest project root, dir or pane cwd).
--reassign re-derives the project of every conversation that way. Conversations of a task,
bound to a pane, running, or whose project was chosen explicitly keep theirs. Names and
projects change as one recorded event: cairn undo restores them.

## `cairn agent ls`

Lists conversations newest first (by the transcript's time): name or else the first prompt,
tool, project, state and age. When no conversation is recorded at all (a first run), it first
imports the transcripts on disk as cairn agent import does (but takes no names from
ai-sessions.tsv) and says how many on stderr. Archived conversations and those without a user prompt are
hidden unless --all; --ids adds the id column. ◆ marks an important conversation, ◇ an open
one (agent mark); --open and --important list only those (either, when both are given).
A conversation with neither shows as `<tool> conversation <last 6 of its id>`
(`claude conversation k3x9za`); that end of the id, or the whole label, names it in
`agent open`, `name` and the others when no other conversation ends the same way.
A state shown as `~working` or `~idle` is observed: a tool process you started by hand runs
the conversation (see "Agents started by hand" in the agents guide). --ctx adds CTX (the last
input as a share of the model's context window, amber from 80 %, red from 95 %) and ⟲n (the
compactions). --json lists the records in id order, with `observed_state` when observed and,
with --ctx, a `ctx` object (model, tokens, window, pct, compactions, last_compact).

## `cairn agent mark`

Mark conversations: open is unfinished work, important is kept for good; agent clean never
archives either. done clears open, none clears both, -open and -important clear one. The marks
are the reserved tags open and important (agent tag shows them too). One undoable event.
The marker is the last argument; put flags (--help) before the ids.

## `cairn agent migrate-windows`

Move the conversations bound in a project's old "agents" window into windows of their
own ("✻ <name>"), in the project file and live: a running tool keeps running (its pane
moves with tmux break-pane). The agents window goes from the file with its last
conversation. One history event; cairn undo restores the file (the live windows stay).

## `cairn agent new`

Start a new conversation in a window of its own ("✻ <name>") in a project.

Without --project the project is the one containing the current directory (its root
or one of its dirs), and the tool starts in that directory. Inside tmux ($TMUX set)
the tool starts at once, cairn applies the project (opening its session if needed)
and switches the client to the new window, so a key binding can run it:
    bind -n M-u run-shell -b -c "#{pane_current_path}" "cairn agent new claude --client '#{client_name}' >/dev/null"
--no-switch (or CAIRN_NO_SWITCH=1, set in agent panes) leaves the client where it is;
the tool still starts at once unless --now=false.

cairn undo of this removes the pane binding only; the conversation record stays
listed (unbound) until you archive or remove it.

## `cairn agent open`

Jump to a conversation's pane, opening one (and unarchiving) if needed.
--no-switch (or CAIRN_NO_SWITCH=1, set in agent panes) opens and starts it but stays put.

A conversation without a project (an imported one whose directory is in no project) is
resumed in this terminal, in --cwd, else its known directory, else HOME. A --cwd (or
known directory) inside a project's root attaches it to that project.

## `cairn agent profile default`

Writes default_profile under [agents] in the project file, keeping its comments, as
one cairn history event (cairn undo reverts it). i_understand_the_risk is never set by
a command: edit the project file (cairn project edit <id>) if you mean it.

## `cairn agent quota`

Shows each tool's plan limits as the tool itself last wrote them on this machine (no network):
codex writes its rate limits (5-hour and weekly windows) into its session files; the newest one
is read. A tool that keeps nothing cairn can read (claude, agy) is shown as unknown. The figures
are as of the time shown; a window whose reset time has passed has started again since.

## `cairn account usage`

The plan limits of every account of every tool whose adapter sets `limits`: a bar per
window with the percent used and the reset, the conversations running and waiting on the
account, its tokens today and in 7 days, and the command that moves work off an account at
90% or more. It reads a cache (`$XDG_STATE_HOME/cairn/usage.json`, 0600, no credential) and
never waits for the network: a cache older than a minute is refreshed in the background
(skipped when another refresh runs or just ran).
`--refresh` asks every account now (in parallel; 5 s claude, 8 s codex, 1 s agy); `--popup`
is the tmux popup (`r` refreshes, `q` closes); `--json` prints the cache with the live counts.
Details: guide/agents.md, Accounts.

## `cairn agent approve` / `cairn agent deny`

`cairn agent approve <id>` shows the permission prompt on the conversation's pane and the
exact commands that answer it, each with a `--prompt` token bound to that one prompt
(`--json` for UIs). `cairn agent approve <id> --prompt <token>` presses the tool's one-time
yes (claude: `1`); `deny` presses Escape. Either sends keys only when the pane still shows
exactly that prompt for the same pending call, its option 1 reads as a one-time yes, and
(claude) the command on screen is spelled exactly by the one its hook recorded; otherwise it
exits 3 with "prompt changed — open it" and sends nothing (also for a command that holds a
masked value such as a password). A token answers once: a second
click, a stale page or a retry never answers the next prompt, even an identical one. If the
prompt is still showing 2 s after the keys, the command fails ("the keys were sent, but the
prompt is still showing — open it") and records nothing. codex: approve is off (show and
deny only) until its screens are checked against a real codex. The answer is a history event
that cannot be undone. Details: guide/agents.md, Approvals.

## `cairn agent send`

`cairn agent send <id> -- <text>` types one line and Enter into a conversation that is idle,
waiting for input or working (claude and codex queue what is typed during a turn), only when
its pane shows the tool's input line and no permission prompt or menu; otherwise exit 3,
nothing typed. `cairn agent send <id> --stdin` reads a multi-line text (at most 32 KiB; newlines
and tabs, no other control characters) from stdin and pastes it as one bracketed paste, then
Enter, under the same checks. History records the text's length, not its text.

## `cairn agent keys`

`cairn agent keys <id> <key>` presses one key in a conversation's live pane: 1-9, Enter, Escape,
Up, Down, Tab, BTab or C-c. Any other key is refused before tmux runs. It does not check the
screen: the key goes to whatever the pane shows. It only takes the same lock as approve and send,
so it never lands in the middle of one of them.

## `cairn agent rm`

Removes the conversation from cairn's lists and closes its pane; only cairn's record changes (kept as
a tombstone, so imports skip it) and the transcript stays byte for byte. cairn undo brings it back.
--purge also moves the transcript to cairn's trash after you type the end of its id (--yes off a
terminal); cairn undo puts both back. --transcript is the old spelling of --purge. --native (with
--purge, always asks) then deletes the conversation in the tool: not undoable. Details:
[agents.md](agents.md#removing-a-conversation-and-the-trash).

## `cairn agent restart`

`cairn agent restart <id|name>` stops the conversation's tool in its pane and resumes the same
conversation there at once, on the same account (the pane takes the request within a second; one
tool runs at a time). A conversation that does not run is opened in its pane instead, without
moving your tmux client (`cairn agent open <id> --no-switch`). Refused: a running conversation whose
tool id is not known yet (a relaunch would start a new conversation), and one running outside a
cairn pane (exit the tool, then `cairn agent open`). The terminal UI's `X` and the web's Restart run it.

## `cairn agent set`

Sets the conversation's own --profile and --model ('' clears either). One history event (cairn
undo reverts); applies from the next launch or resume. Refused: an unknown profile, a tool whose
adapter maps no model flag, a value starting with "-".

## `cairn agent show`

Prints the last --tail lines (1..200, default 20) of the conversation's transcript, read
with its tool's history parser: each message split into lines, each line redacted and
stripped of terminal control sequences, at most 64 KiB of text (the oldest lines go first).
A conversation without a transcript prints a note and exits 0. It writes nothing.
--compaction prints the last compaction summary instead (the text the tool kept when it
compacted the context), redacted and stripped the same way, with the number of compactions;
none prints a note. --json gives id, compactions, last_compact and summary.

## `cairn agent switch`

Move a conversation to another account of its tool. A tool running in a pane is
stopped, and the same conversation is resumed in that pane on the new account (same
directory, same profile). A conversation that is not running only records the
account; its next resume uses it.

`--account auto` picks the logged-in account of the tool with the lowest
max(5-hour %, weekly %) in the usage cache and prints the choice; it refuses a cache
older than 10 minutes unless `--refresh`, which asks every tool first. The same
`--account auto [--refresh]` works on `cairn agent new`. With `agents.auto_switch =
true` the event hook runs `cairn agent switch <id> --account auto --on-limit` (hidden)
when a conversation turns waiting or idle: it switches only when the pane shows the
tool's limit message, once per conversation per 5 hours, and notifies
(see the agents guide, Routing across accounts).

## `cairn agent usage`

Sums usage over all conversations, archived ones included, from ccusage (optional),
asked once per conversation of a tool whose adapter sets usage = "ccusage"
(`ccusage session --id <id> --json --offline`, no shell, 10 s each, 30 s in all; these
flags are not verified against a real ccusage). Only a session with exactly the
conversation's id counts. Dollar figures are estimates, not a bill. Without ccusage the
usage is reported as unavailable with the reason; that is not an error.

## `cairn agent watch`

Polls the conversation records (no tmux, no tool is called) and runs notify-send when a
conversation's state changes to waiting, done or failed. Only transitions notify: the first run
only records the current states. The same state of one conversation notifies again only after
agents.notify.min_interval, and at most agents.notify.max_per_minute go out per minute.
agents.notify.enabled = false keeps it quiet. One watcher runs at a time.

Run it in a terminal, or install the opt-in user unit: cairn agent watch install.

## `cairn config adopt`

Scan the AI tools' own files, read only, and list what the hub could adopt: per item its kind,
id, location and one verdict (can adopt, already managed, literal secret, executable, conflict,
unsupported, malformed). A literal secret is named by the environment variable to export, never
shown. --show tool:kind.id prints one item, redacted. Scanning starts no program and writes nothing.

Accepting (asked per item on a terminal, or --item tool:kind.id ... --yes) creates the item's
source in the hub (hub.toml and the files below it, never overwriting one), records the bytes
found as cairn's (managed.json) and one `config.adopt` history event; no tool file is opened for
writing, and `cairn config diff` is empty for every adopted item afterwards. An executable item is
shown in full and accepting it on a terminal also approves it; --yes never approves, so it is
adopted untrusted (`cairn config trust <item>`). Same id with different content in two tools:
choose one with --item tool:kind.id.
An MCP server that passes secrets as env references (${VAR}, Codex env_vars or bearer_token_env_var)
is not adopted: native expansion of references is not verified yet, so cairn renders it through the
cairn config exec wrapper, which would change the tool's file. Declare it in hub.toml by hand
([mcp.<id>] with env = { NAME = { env = "NAME" } }) and run cairn config apply instead.
--project also scans a project's files (its CLAUDE.md, AGENTS.md, rules, skills ...); what is
accepted there becomes that project's override: declared in hub/projects/<project>.toml, its files
below hub/projects/<project>/, rendered into the project only.

--from <path> makes the present content of an edited (or conflicting) target the hub's source:
a block's sections, a file, a skill directory or an entry; refused where the mapping is not
one-to-one (rules folded into Codex's AGENTS.md, a block shared by two tools).
`cairn undo` takes either back. Exit codes: 0 done or nothing chosen, 1 error, 130 interrupted.

## `cairn config apply`

Write the hub's items into the AI tools' own config files, after showing the plan.

What it writes: the target files named in the plan (a managed block in CLAUDE.md or AGENTS.md,
skill directories, settings entries), only the bytes cairn owns; a file cairn did not create
gets a managed block appended after asking. It also writes managed.json (ownership records,
mode 0600, below the state directory) and one `config.apply` event in the history, so
`cairn undo` restores the files. Nothing else is touched.

The plan and its redacted diff are shown first, without any lock; then you confirm
(`--yes` skips that question and accepts appending a block to a file cairn did not create,
which the plan lists as "appends to your file"; it never trusts an executable, never overwrites
and never prunes). Without a terminal and without --yes it refuses. Edited or missing targets are
skipped unless named by --overwrite PATH, which the plan then lists as replacing your edits.
Removing the output of every, or more than half of the, managed items needs --prune-all.
Executable items (MCP server commands, hooks, plugins, snippets, settings that run a program)
are written only once approved at exactly their content: on a terminal without --yes apply
shows each one (its command line one argument per line, and its target) and asks; otherwise
they stay untrusted and are skipped (`cairn config trust <item>`).
An MCP server whose secrets need the wrapper is written as `cairn config exec --tool <tool>
<item> -- <command>`; for Codex its env_vars also pass through what the wrapper needs (HOME,
PATH, CLAUDE_CONFIG_DIR, CODEX_HOME, XDG_*, agent sockets). Wrapper entries written by an
older cairn, or naming a cairn binary that moved, show `pending` once until the next apply.
A target path (a file inside a skill directory also selects it) that matches nothing is an error.
With --item, --tool or --target the output of items gone from the hub is not removed; only an
unfiltered apply does that.
Projects: items of a project override (hub/projects/<project>.toml) and of a repository's
.cairn.toml [hub] are written into the project (its CLAUDE.md, AGENTS.md, .agents/ ...); --project
narrows apply to the user items and that project's. A project file git tracks is asked about once
(`--yes` accepts). A repository's items stay `proposed` and are never written until approved with
`cairn config trust <item> --from-repo` (--yes never approves them). A target reached through a
symlink is written only below a confighub.follow_roots entry (the real file; the link stays).

Exit codes: 0 done or nothing to change, 1 error, 4 some target was skipped, 130 interrupted.

## `cairn config diff`

Show what `cairn config apply` would change in the AI tools' files: per target its state,
the fix hint and a redacted diff (secrets are shown as references only).
It writes nothing and starts no program. The argument is an item (skill.review) or a target path.
Same as `cairn config apply --dry-run`. With --exit-code it exits 3 when any target differs.

## `cairn config drift`

Compare, read only, (a) the copies of each shared context section in the tools' files, and
(b) per registered project, the tools' own context files (CLAUDE.md, AGENTS.md); a file that only
imports the other (@AGENTS.md) is linked, not drift. Claude @path imports are followed when
reading (5 levels, inside the project or the home; past that a warning). Diffs are redacted.
It writes nothing and starts no program. With --exit-code it exits 3 when anything differs.

## `cairn config exec`

The command a tool runs for an MCP server whose env references it cannot expand itself:
apply renders such a server as `cairn config exec --tool <tool> <item> -- <command> <args>`.
exec checks that the command line is the hub item's and that the item's rendering for that tool
is trusted at exactly its current content (refused when it changed since approval: run
`cairn config trust <item>`), resolves its env values (environment variables, or the
secret command: argv, no shell, 10 s), sets them in the server's environment and replaces
itself with the server. No value is printed, logged or put on argv. Writes nothing; prints
nothing on success (standard output belongs to the server). Exit code 1 when refused.

## `cairn config explain`

Show the effective value of a key and the layer that set it. Without a key every
configuration key is listed. hub.<item> keys are explained one at a time, as text.

## `cairn config release`

Drop cairn's ownership of the output of one item: no file is changed, deleted or
rewritten; the files and blocks stay as they are and cairn stops managing them.

It writes managed.json and one `config.release` history event; `cairn undo` takes the
records back. Asks first unless --yes; without a terminal it needs --yes.
Exit codes: 0 done or nothing to release, 1 error, 130 interrupted.

## `cairn config rm`

Remove one item from the hub (its declaration is cut out of the hub.toml of the layer that
holds it, every other byte stays) and bring the AI tools' files in line: files and skill
directories cairn created are deleted, its managed blocks removed, output you adopted is only
released, output you edited is skipped. This is explicit, so --prune-all is implied.

It writes hub.toml, the target files, managed.json and one `config.rm` history event;
`cairn undo` puts all of it back. Asks first unless --yes; without a terminal it needs --yes.
Exit codes: 0 done, 1 error, 4 some target was skipped, 130 interrupted.

## `cairn config trust`

Approve what an executable hub item runs, per tool: for each of its tools the exact command
line (one argument per line), the env and header names with what each refers to (never a
value), the url, event and matcher and the target file are shown, and you answer. The approval
is the sha256 of exactly that content, kept in trust.json (mode 0600, below the state
directory): any change of the item, its target or its name needs a new approval, and apply
renders the item only while it is approved. It always asks on a terminal; there is no --yes.

It writes trust.json and one `config.trust` event in the history; `cairn undo` takes the
approval back. `cairn config trust ls` lists the approvals, `cairn config untrust` revokes them.

--from-repo approves an item a repository proposes in its .cairn.toml [hub] (shown as proposed,
never rendered until then): the whole repo file is shown, every line quoted. An executable item
is approved per tool at a hash that includes the repo file, so any change of the file makes it
proposed again. Any other item approves the repo file itself (the store `cairn task` uses for
its setup command, which that approval also covers). --project names the project when several
repositories propose the item. The approval of the file is shared with `cairn task`: approving
its setup command when a task is created also lets the repo's non-executable [hub] items render,
and confighub has no untrust for it (edit the file, or the task trust store, to take it back).
--preview prints what the prompt would show for each rendering and approves nothing: it
needs no terminal, takes no lock and writes nothing. Values that look like secrets are
hidden there (the prompt itself shows them exactly).
Exit codes: 0 approved, already approved or nothing to approve; 1 answered no, not a
terminal, or an error.

## `cairn config trust ls`

List trust.json: per approval its key (<layer>:<item>@<tool>), the start of its hash, and
whether it approves what the hub renders now (current), an older content (stale: apply keeps
the item untrusted until it is approved again) or an item the hub no longer has (gone).
It writes nothing and starts no program.

## `cairn config untrust`

Revoke the approvals of one item (every layer and tool): apply then treats it as untrusted
and renders nothing new for it, and `cairn config exec` refuses to start it. Files already
written are not changed. It writes trust.json and one `config.trust` event; `cairn undo`
gives the approvals back. Exit codes: 0 done or nothing to revoke, 1 error.


## `cairn doctor`

What is wrong, each problem with its fix (`--all`: every check; `--json`; an area: `cairn doctor agents`).
Exit code 2 when a check is critical. These checks show only when something is wrong, so a healthy home
keeps the same list:

- **cairn directories**: the config, state or runtime directory is not writable or is on a read-only file
  system, its disk has under 64 MiB free (critical under 1 MiB), or one of cairn's own files
  (`cairn.toml`, `history.jsonl`, `history.damaged.jsonl`, `agents/conversations.jsonl`,
  `modules-baseline.json`) is not a regular file you can read and write. A read-only `cairn.toml` is a
  warning only: cairn reads it, and only `cairn settings` needs to write it.
- **cairn config**: `cairn.toml` does not parse (named with its line), or a value has the wrong type (fix:
  `cairn settings <key> --unset`).
- **Modules baseline**: a damaged `modules-baseline.json` was recovered (see [modules.md](modules.md)).
- **History**: unreadable `history.jsonl` lines, or their copies kept in `history.damaged.jsonl`
  (delete that file once checked; the `damaged` events left behind show nothing).
- **Conversation records**: unreadable record lines, or conversations with times in the future.
- **Dead panes**: panes cairn sync does not restart, with what restarts them.
- **Secrets in transcripts**: `N conversation(s) hold secrets in their transcripts`, fix
  `cairn doctor secrets` (below). Doctor scans for at most 2 s per run; what it read is cached, so the
  next run goes on where it stopped (`at least N … scan not finished` until then).

When a command fails, its last line is one `cairn: …` line; when the cause is the environment it ends in
the fix, which `cairn doctor` checks too:

| Failure | The line ends with |
|---|---|
| no tmux | `fix: install tmux 3.2 or newer (cairn doctor checks it)` |
| tmux server died while asked | `fix: cairn doctor checks the tmux server; cairn up starts it again` |
| tmux server stopped during a sync or up | `cairn: tmux server stopped during sync; fix: cairn up starts it again and creates what is missing …` |
| some projects failed to sync | `cairn: 1 of 3 projects failed; fix: run cairn sync again (it only creates what is missing); …` |
| tmux's socket directory unusable | `fix: tmux's socket directory <dir> must be owned by you with mode 0700: chmod 700 <dir> (or set TMUX_TMPDIR …)` |
| full disk (`no space left on device`) | `fix: the disk is full: free space there and retry (cairn doctor shows the space left)` |
| permission denied | `fix: make <dir> writable by you: chmod u+rwx <dir> …` (a file: `chmod u+rw <file>`) |
| read-only file system | `fix: the file system of <dir> is mounted read-only: remount it read-write, or set XDG_CONFIG_HOME / XDG_STATE_HOME …` |
| a directory where cairn's file belongs | `fix: <path> is not a regular file: move it away (mv <path> <path>.old) and retry …` |
| broken TOML | the file and line, then `fix: correct the file (cairn doctor lists every file it cannot read), or cairn undo the last change` |
| a program cairn runs is missing | `fix: install <program> or add it to PATH (cairn doctor --all lists the programs cairn uses)` |
| no network | `fix: check the network connection; cairn works offline except for what needs it (cairn doctor)` |
| a bug (panic) | `internal error: …; run cairn doctor, and report it with the trace from CAIRN_DEBUG=1 cairn …` |

A broken project file is skipped by every command with `skipped <file>: line N: …; fix: cairn project
edit <id>`; the other projects keep working, and `plan`/`sync` with nothing to do end in `nothing to do
for N projects; skipped: <file> (fix: cairn project edit <id>)` instead of a bare `nothing to do` (exit 0;
each skipped file is named once). `status` names a dead pane in PROBLEM (`dead pane demo/main/1 · cairn
doctor`; the whole text with the fix is in `status --json`): `cairn sync` for a pane its config restarts,
otherwise `tmux respawn-pane -k -t <pane>` or a restart policy.

`agent new` checks that tmux can be used before it records anything; a later failure leaves the
conversation `failed`, never `starting`. An agent tool that is not installed ends its pane with
`<name>: claude is not installed or not on PATH; fix: install it, then r resumes`. Damaged lines of the
conversation records never cost more than themselves: compaction moves them to
`<state>/agents/conversations.damaged.jsonl` and `cairn agent import` finds those conversations again
from their transcripts. Damaged history lines are moved to `<state>/history.damaged.jsonl` at the next
change, each replaced by a `damaged` event that keeps its id taken (a fresh id, naming the old one, when
another event has that id); if the move fails the change is still recorded and the next change tries
again. A bare `cairn undo` never undoes past a damaged event to an older one: it refuses and names
`cairn undo <id>`. After upgrading, restart cairn's services (`cairn-web`, open TUIs): a process of the
older version still running could lose an event it appends while a newer one moves damaged lines aside.
Times from the future read as age
`0 s`. Several cairn processes at once are safe: writers take locks, and a command that waited too long
says so (`try again in a moment`).

## `cairn doctor secrets`

`cairn doctor secrets [--project P] [--since 90d] [--json]` finds API keys, tokens and private keys that
leaked into your conversations' transcripts (a `.env` the agent read, `printenv`, a pasted credential), so
you can revoke them before a transcript is shared or committed:

```
01KX…                      env debug                    claude@work      api
    line 2      openai-key            sk-p…j0Kl
    /home/me/.claude/projects/-home-me-api/5f1c….jsonl
2 conversation(s) hold 2 secret(s) (148 transcript(s) scanned)
fix: revoke each key at its provider and make a new one; cairn never changes transcripts
```

- **Rules**: `anthropic-key`, `openai-key`, `github-token`, `aws-key`, `private-key`, `jwt`, `other-token`
  (Stripe, Slack, GitLab, Hugging Face, npm, Google and other known formats) and `generic-high-entropy`
  (a random-looking string of 32 to 256 characters right after a word such as `key`, `token`, `secret` or
  `password`). These are the patterns cairn's redactor masks. Ids, signatures, encrypted reasoning and
  inline images in the transcript are skipped, and so are publishable keys (`pk_live_…`), placeholders
  (`…EXAMPLE`, `0123456789…`), git hashes, UUIDs, checksums (`h1:`, `sha256-`, `sha512-`), nix store hashes,
  SSH public keys, claude subagent ids (`agent-…`) and paths. A base64 key with `/` in it is still found.
- **Earlier transcripts**: when the tool continued a conversation under a new id (claude does on resume, so
  after `cairn up`, `agent switch` or an auto-switch), the transcripts of its earlier ids are scanned too and
  listed under the same conversation.
- **Never whole**: each secret shows only its first and last four characters (a private key its `BEGIN`
  line). Nothing is written but the scan cache, `~/.cache/cairn/agents/secrets-scan.json` (0600), which holds
  line numbers, rule names and short hashes, never a secret or a part of one. Nothing is sent anywhere.
- **Incremental**: a transcript is read again only from where the last scan stopped; one that shrank or was
  rewritten is read again whole. Entries of transcripts no longer listed are dropped from the cache after a
  full scan. The first scan reads about 100 MiB/s; doctor's row stops at its 2 s budget inside a file too.
- **Committed?** A transcript inside a git work tree is flagged with the command that shows whether it
  was committed (`git -C <root> log --oneline -- <file>`).
- `--project` and `--since` (an age like `90d`, `36h`, or a date) select conversations as `agent find` does;
  archived conversations are included. Exit code 1 when a secret is found, else 0.

## `cairn init`

Sets cairn up in up to four questions, numbered as asked; Enter takes the default, `--yes` takes
every default without asking (needed when standard input is not a terminal):

1. which repositories with conversations become projects (the 8 most recent; numbers, `a` for
   all, Enter for none): each runs `cairn project add <id> --root <dir> --template shell`, shown;
2. the tmux server outside tmux: `own` (yours, `tmux.socket = "default"`) or `separate`
   (`tmux.socket = "cairn"`, reached with `tmux -L cairn attach`); Enter writes no `tmux.socket`,
   so cairn keeps the server the first-run rule picks (named in the question; see
   [modules.md](modules.md#tmux-server));
3. asked only when `~/.claude` exists: install cairn's hooks for agents you start by hand; yes
   runs `cairn agent hooks install --tool claude`, which shows its diff and asks again (it writes
   the main account's `~/.claude/settings.json`, not `$CLAUDE_CONFIG_DIR`);
4. the phone push URL, an ntfy topic or a webhook (`notify.url`); empty skips it, one that
   `notify.url` refuses (plain `http://` beyond localhost, no host) is asked again.

It writes one commented `~/.config/cairn/cairn.toml` (at most 30 lines, mode 0600) listing every
module commented out with a link to the modules guide, as one history event (`cairn undo` removes
it), then pins the picked repositories and installs the hooks; a step that fails is reported and
the rest still runs. On the first run it imports your conversations first (read-only on the tools'
files).

It never touches a home that is set up: when `cairn.toml` exists (a file, a link, even a broken
one), the projects directory has a project file, the config directory cannot be read, cairn was used
on this home before (its upgrade stamp says `v2`, or would: history, accounts; a damaged stamp kept
aside) or cairn's user units are installed, it says so, exits 1 and changes nothing; change settings with `cairn settings <key> <value>` then. The main help
lists `init` only while it would run. The old `cairn init --host` still writes the detected host
values (now `cairn system init --host`).

## `cairn note confirm`

Re-bases the stale anchors of a managed note (or only the --anchor ones) to the
current HEAD. A moved anchor takes its new path, a deleted one is removed, an
anchor without a baseline gets one. cairn undo reverts it.

## `cairn note mcp`

Serve notes to an agent as an MCP server over stdio: tools knowledge_search, knowledge_get,
knowledge_list_stale and knowledge_notes_for_path. Read-only and redacted. By default an agent
sees the notes of the project it was started in (its root or task worktree) plus notes without
a project; --project P or --all widen or set that explicitly.

Register it, e.g.: claude mcp add cairn-knowledge -- cairn note mcp

## `cairn project rename`

`cairn project rename <id> <new-id>` renames the project file (`<new-id>.toml`, id set, comments kept),
the live tmux session (its name when it was the id — a `session` set in the file stays — and every
cairn marker on it) and the project of its conversations, as one history event. Refused when
`<new-id>` exists, when another tmux session already has the new name, or while the project has
tasks (their worktrees and branches carry the id). `cairn undo` brings the old file and project back
and renames the live session back.

## `cairn project window add`

`cairn project window add <p> <name> [--cwd D] [--cmd C] [--at N]` adds a window (key = the name as
a slug) with one pane: a shell, or `--cmd` (role command; split on spaces, run by `sh -c` when it
has shell syntax) in `--cwd` (relative to the root, absolute, or `~/`). `--at` is its position among
the windows, from 1 (default: last). In a running session the window is created at once and, with
`--at`, moved into place. `window rm <p> <window>` removes it from the file and closes the live window
only when all its panes are idle shells; `window rename <p> <window> <new-name>` keeps the key (an
implied one is written out) and renames the live window (undo and redo rename it back); `window mv <p> <window> --at N` reorders the
file and moves the live managed windows into the same order (`move-window`; the windows between keep their order).
`<window>` is a key or a name. Each is one history event; each takes `--expect-rev` (the file's) and
`--json` (`project`, `rev` after the change, `changed`, `lines`).

## `cairn project dir add`

`cairn project dir add <p> <dir>` / `dir rm <p> <dir>` edit the project's `dirs` (directories beside
the root whose conversations belong to it). `~/` and relative paths (to the root) are kept as given,
absolute ones cleaned. Adding one that is there, or removing one that is not, changes nothing.

## `cairn project archive`

Sets `status = "archived"`: cairn stops managing the project; its tmux session is left as it is.
With `--kill` the session is closed too, refused while one of the project's conversations runs
unless `--yes`. `project unarchive` makes it active again; `project rm` removes an archived one.

## `cairn project stop`

`cairn project stop <p>` closes the project's tmux session: its windows and the tools running in
them. Only the session cairn manages for the project (its marker names the project) is ever
closed; a session of the same name made by hand is left alone. It asks y/N, naming the session,
its windows and the conversations it stops; off a terminal it needs `--yes`. `--plan` only says what
would be closed. Not undoable: `cairn open <p>` starts the session again and its conversations
resume in their panes. The project file is not changed (`cairn project archive` also stops managing
it). The terminal UI's `s` and the web's Stop session run it.

## `cairn settings`

Your settings in `~/.config/cairn/cairn.toml`, git-config style:

```
cairn settings                          # every setting: key = value, and the layer when not the default
cairn settings ui.web.port              # one value
cairn settings ui.web.port 8080         # write it (comments and layout of the file kept)
cairn settings ui.web.port --unset      # remove it: the default applies again
cairn settings modules.servers true     # turn a module on (false: off; --unset: detect it)
cairn settings --schema                 # every setting with its type, default and group
```

A list (`tasks.gate_banned`, `knowledge.ignore`, ...) is given comma separated. The value is
checked before anything is written: a wrong type, a value outside its choices or one that
`cairn config validate` would reject writes nothing (exit 1); a negative number goes after
`--` (`cairn settings agents.max_running -- -1`). Only the key's line (or the lines of its
multi-line value) changes, its trailing comment stays and new lines take the file's line ending; a
new key goes at the end of its table (beside the dotted keys that define it, when no header does),
a top-level key above the first table and its comments, a new table at the end of the file.
Unsetting the last key of a table cairn added (a bare `[table]` after a blank line) removes that
header too; a table of yours stays. Anything else is checked and refused rather than guessed
(an inline table, for example): edit that by hand. When `cairn.toml` is a link (dotfiles), the
file it links to is written and the link stays; the file keeps its mode, and a new `cairn.toml`
is created 0600. Lists of
tables (`host.disk.cache`, `host.disk.tmp`, `host.backup.target`) are edited by hand too, and an
account default is set with `cairn account default <tool> <account>`.

Each change is one `settings` history event (`cairn undo` restores the file's bytes) and shows in
every open view. When the environment (`CAIRN_…`) or a profile sets the same key, the write still
lands in `cairn.toml` and a note says which layer wins. `--json` prints the setting (or every
setting) with its layer, default and group, plus the file and its `rev` for `--expect-rev`
(exit 3 when `cairn.toml` changed since). Setting a value it already has, or unsetting one that is
not in the file, writes nothing.

## `cairn system demo`

A throw-away cairn to try, record or screenshot: it builds a made-up home in a new directory of
`$TMPDIR` (or `--dir`, which must not exist): 120 claude and 30 codex conversations in 6 repositories
(`api`, `web`, `cli` and `infra` declared, the rest implicit), the accounts claude `main` and `work`
with made-up plan usage, and stand-ins for `claude` and `codex` with no model and no network. It starts a tmux server of
its own (`TMUX_TMPDIR` inside the directory, socket `demo`) with one conversation asking permission
(Needs you), one working, and cairn in session `cairn`, then attaches to it. Leaving that session
(`q` in cairn, or detaching) stops the server and removes the directory, unless `--keep`; so does
Ctrl-C, `TERM` or a hangup while it builds or while attached. Removing it (`--clean <dir>` too) stops
its tmux server and every process of the demo: on Linux those whose environment holds the demo's
`HOME`, elsewhere the process groups of the demo server's panes. A viewer of a demo file, a shell
inside the directory or the command that removes it is left alone. `--clean` refuses a directory
without the demo's marker and a link.

Nothing of yours is read or changed: every command in the demo runs through `<dir>/in-demo`, which
sets its own `HOME`, XDG dirs, tmux server and `PATH` and drops your `CAIRN_*`, `TMUX`,
`CLAUDE_CONFIG_DIR` and `CODEX_HOME`.

```
cairn system demo                      # build, attach; leaving removes it
cairn system demo --no-attach          # build and leave it running; it prints:
<dir>/in-demo tmux -L demo attach -t cairn
<dir>/in-demo cairn web                # the browser half, on the made-up data
cairn system demo --clean <dir>        # stop and remove (refused for a directory it did not make)
```

`vhs docs/demo.tape` records the README GIF from it (`docs/img/demo-terminal.gif`); the README screenshots come from
`CAIRN_DEMO_SHOTS=<dir> go test -tags e2e -run TestDemoShots ./internal/e2e/`.

## `cairn system event`

Appends the event to <state>/agents/events/<id>.jsonl and updates the conversation's state.
Kinds: working, waiting, idle, done, failed, stopped, ready, activity. Extra arguments are ignored.
Always exits 0; problems are reported on stderr.

## `cairn system poke`

`cairn system poke <kind> [<id>...]` tells every open cairn view (web pages, terminal UIs) that
something of kind changed, so they refetch the screens that show it at once. Kinds: project,
window, conv, account, settings, usage, server, tmux, history. You rarely need it: every cairn
command that writes announces its own changes when it exits, or just before it hands over to
another program (`cairn open` attaching tmux). Scripts and tmux hooks that change
cairn's state behind its back can run it, e.g. `cairn system poke tmux` after renaming a window.

The bus lives in the runtime directory (`$XDG_RUNTIME_DIR/cairn/bus/`, 0700): `seq` is the number
of the last change, `changes.jsonl` the last 1000 changes (seq, time, kind, ids; at most 64 ids of
up to 128 bytes, else none). A new bus starts its seq at the time in microseconds, so seqs only
grow; a view that sees a gap refetches every screen. It is gone after a reboot, and nothing reads
it for history.

## `cairn system tmux hooks`

`cairn sync` sets six global hooks at the fixed index 77 on the tmux server it manages
(`session-renamed window-renamed window-linked window-unlinked session-closed pane-exited`), each
running `run-shell -b "CAIRN_ORIGIN=tmux [CAIRN_TMUX_SOCKET=<socket>] <cairn> system poke tmux >/dev/null 2>&1 || true"`
(silent: a failing job would put the pane into view mode): open views then see a hand change at once.
Never in tmux.conf; hooks at other indexes are untouched. `cairn up` sets them too (after a reboot).
`status` lists them and names missing ones, `off` removes them (`set-hook -gu '<hook>[77]'`), `on` sets
them now. `cairn sync`/`up` set them again after `off`, or remove them when `cairn.toml` has
`[sync] tmux_hooks = false`. With `[sync] adopt_tmux_renames = true` the poke also writes hand renames of
managed sessions and windows into their project files (origin `tmux`); a project whose renames cannot
be kept is skipped and noted in `<state>/workspace/poke-failures.txt`, which `cairn doctor` shows. By
default renames are drift that `cairn project import <p> --keep` keeps. Refused: a cairn path or socket
name that would need quoting, and a cairn in the temp directory, a Go build directory or a source
tree/worktree.

## `cairn system trash`

`ls [--json]` lists the transcripts agent rm --purge moved to the trash (newest first; id, time,
size, conversation, original path). `restore <id>...` moves them back, never over another file
(cairn undo moves them to the trash again). `empty [<id>...]` deletes them for good after asking
(--yes off a terminal); it is the only delete and cannot be undone. Nothing expires on its own.

## `cairn system tmux service install`

Install and enable cairn-tmux.service and cairn-up.service for --socket
(or $CAIRN_TMUX_SOCKET). Nothing is started now; they run at your next login.

There is one set of units per user: installing for a different socket
replaces the existing ones and needs --force or an interactive confirmation.
Prefer an explicit --socket: its unit stops its own server with kill-server.
On the default socket the unit never runs kill-server, but if it started the
server itself (no tmux was running at login) stopping the unit or logging out
ends that server and its sessions.

The unit starts the server with your own tmux.conf (no -f) and only when no
server with the session cairn-base is running yet, so restarting it or
installing it beside a running server is harmless.

## `cairn system tmux sync-env`

Copy WAYLAND_DISPLAY, DISPLAY, XDG_SESSION_TYPE, XDG_CURRENT_DESKTOP and
HYPRLAND_INSTANCE_SIGNATURE, those set in the systemd user manager (else in this
process), into the tmux server's global environment. Panes created afterwards get
them. cairn-tmux.service runs it at start; cairn sync does it too.

## `cairn task finish`

Shows every step first; nothing is ever implied, so exactly one mode is required.
    --merge    merge the branch into its base locally (not undoable), then remove the worktree
    and the merged branch.
    --pr       push the branch and open a pull request with tasks.pr_tool (gh or glab; not
    undoable), then remove the worktree; the branch stays.
    --abandon  remove the worktree, and the branch when it has no commits beyond its base.
The task's conversations are archived (cairn agent open brings one back).

Nothing that holds work is removed: uncommitted, changed or ignored files in the worktree,
or commits that exist nowhere else, make finish refuse and list them. --force --yes lets
exactly the listed work go. A main checkout (--here task) is never cleaned: its uncommitted
changes block the finish even with --force. Steps marked "not undoable" need --yes or a
yes on a terminal.

--dry-run prints the steps, what would be lost and why the finish would be refused (a running
conversation, a missing pull request tool), then stops: it takes no lock, writes nothing and
runs no git command that writes. It exits 0 even when the finish would be refused; --json
prints the same as JSON with the files the task changed.

## `cairn task new`

Creates branch <tasks.branch_prefix>/<slug> from --from (default: what the project's checkout
has checked out) and, with --worktree, a worktree under tasks.worktree_root with the files of
.worktreeinclude copied in; with --here the main checkout switches to the branch. The setup
command of the repo's .cairn.toml runs once you approved it (asked on a terminal, or
--approve-setup; remembered per project until the file changes). Then the task is recorded
and gets a window with an agent pane.

If anything fails, what was created is removed again (a worktree only when clean, the branch
only without new commits) and what remains is reported. cairn undo does the same later.

## `cairn task record`

A finished task has a draft record (shown by task finish, kept in <State>/agents/drafts).
This checks the text against the quality gate (at most 120 words, at least 2 concrete
references such as files, commits or commands, no TODO and no filler phrases; extend the
filler list with tasks.gate_banned) and writes it to <knowledge.root>/<project>/<slug>.md
only when every check passes, as a knowledge note of type record whose anchors (the files
the text names) are taken at the task's finish commit. --edit opens the draft in $VISUAL/$EDITOR first;
--text-file takes the text from FILE (- is standard input). Running it again redoes the
record; the write is recorded in history, so cairn undo restores the previous one.

## `cairn task recover`

Removes the branch and worktree an interrupted task new made, under the usual rules: a
worktree only when nothing in it is work, a branch only without new commits. --force also lets
ignored files in the worktree go (they are listed). What remains is reported.

## `cairn task review`

Runs the viewer (--viewer, else tasks.diff_viewer; default "git diff") in the task's worktree
(or the main checkout). The command is split on spaces and run directly, never by a shell.
Arguments may contain {base} {branch} {range} {repo} {worktree}; each is replaced
inside its argument. Without placeholders, git gets the range <base>...<branch> appended, and
any other viewer (delta, less, ...) reads the diff on its input.

## `cairn undo`

Undo a config change (the latest one by default).

Undoing a task new also removes its worktree (only when nothing in it is work) and its branch
(only without new commits). --force lets ignored files in the worktree go as well (they are
listed); with an already undone task new it retries that removal.

Undoing a `config untrust` (or a `config rm` that revoked an approval) approves those items
again at the content they were approved at: it names them and asks on a terminal, refuses
without one (approval is never given by a script), and prints each approval it gave back.

## `cairn web`

Serves the dashboard on 127.0.0.1 until Ctrl-C and prints its URL with a per-launch token.
A second cairn web prints the running server's URL instead. --listen beyond loopback needs
--insecure-remote and is always read-only: there is no TLS.

`cairn web pair` prints a one-time pairing code (6 digits, 5 minutes, 5 tries) that signs a phone in.
`cairn web phone [--yes] [--off]` runs `tailscale serve` to the web port (`ui.web.port`, else the
installed service's 7878), sets `ui.web.origin`, restarts the installed web service so it reads it,
keeps the login token and prints the address and a code; `--off` undoes it. See [phone.md](phone.md).

## `cairn task review`

Runs the viewer (--viewer, else tasks.diff_viewer; default "git diff") in the task's worktree
(or the main checkout). The command is split on spaces and run directly, never by a shell.
Arguments may contain {base} {branch} {range} {repo} {worktree}; each is replaced
inside its argument. Without placeholders, git gets the range <base>...<branch> appended, and
any other viewer (delta, less, ...) reads the diff on its input.

## `cairn status`

Shows each active project's session and the agent conversations waiting or working.
--tmux prints only the agent badge (`● 2 ◐ 1`: waiting in amber, working in muted grey, a red
`!` first when a risky profile runs; empty when none) for a tmux status line: it reads cairn's
records only, never tmux, and is fast enough (under 50 ms) for `#(cairn status --tmux)`.
With --usage it also prints the fullest plan window of any account (`claude@work 92%`, ok,
warn or crit colour; muted with `~` when the cache is older than 5 minutes), read from the
usage cache only (`cairn account usage`).
Add it beside the existing quota segment, for example:

    set -g status-right "#(cairn status --tmux)   #(ai_usage_report.py --tmux-right '#{session_name}') "

