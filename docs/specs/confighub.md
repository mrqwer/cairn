# Spec: confighub — one source of truth for AI tool configuration

Status: **design** · Module dir: `internal/confighub/` · Depends on: foundation (config,
inventory, history, doctor, fsx), agents (adapters, doctor runner, redactor) · Date: 2026-12-05

## 1. Intent

A developer who uses Claude Code, Codex and agy keeps the same knowledge three times: context
files (CLAUDE.md, AGENTS.md, GEMINI.md, rules), MCP servers, skills, slash commands,
subagents, hooks and settings, each in its own format and directory. Copies drift, a token
gets pasted into a JSON file, a server added to one tool is missing in the next. `confighub`
keeps one declared source in cairn's config directory and renders it into each tool's
**native** files the way the reconciler renders projects into tmux (principle 2): plan first,
change only what cairn owns, record every write, undo it, and report drift instead of
overwriting a file a person wrote.

## 2. Goals

1. An item (context section, MCP server, skill …) declared once reaches every chosen tool in
   that tool's own format and location; `cairn config apply` shows the diff first.
2. A file, block or entry cairn did not write is never changed without a command naming it;
   hand edits to rendered output are detected and shown, never silently replaced.
3. An existing setup comes under management without a byte changing (`config adopt`).
4. No secret value is stored in the hub, rendered into a tool file, put on argv or printed.
5. Nothing that executes code (MCP stdio servers, hooks, plugins, command-valued settings) is
   rendered before the user approved its exact content; a repo cannot enable one by itself.
6. Every write is atomic, confined to declared targets, recorded in history and undoable.
7. A new tool, or a new release of one, is a descriptor file, not code (D4).

## 3. Non-goals and anti-goals

- Non-goal: cloud sync (the hub is a directory; git or Syncthing syncs it), a secret manager
  (cairn references env vars or a secret command), any GUI (`ui` builds on the JSON of §13).
- Non-goal (v1): generic hook events or a generic settings schema across tools (both are per
  tool, §6); Gemini CLI, Cursor and other tools (each is a later descriptor); a cairn-owned
  Claude plugin as carrier (§20).
- Anti-goal: writing a file a tool rewrites with its own state (`~/.claude.json`); cairn runs
  the tool's own command for it (principle 3).
- Anti-goal: approving on a tool's behalf. cairn never writes Claude
  `enableAllProjectMcpServers`/`enabledMcpjsonServers`, Codex `[projects.*].trust_level` or
  `hooks.state.*.trusted_hash`, nor agy's trusted workspaces. The tool's own prompt stays.
- Anti-goal: following a symlink it was not told to follow, chmod-ing a read-only file,
  "repairing" a malformed tool file, reformatting bytes outside what it owns.

## 3a. How it feels to use

| You want to | You do | What happens |
|---|---|---|
| Start | `cairn config init` | empty hub in `~/.config/cairn/hub/`; no tool file touched |
| Keep what you have | `cairn config adopt` | lists what each tool has; chosen items are copied into the hub; tool files unchanged |
| Add an MCP server everywhere | edit `hub.toml`, `cairn config apply` | plan per tool, trust prompt for the command, then written |
| See what is out of line | `cairn config status` | per item and tool: in sync, pending, edited, untrusted, skipped |
| Change your mind | `cairn undo` | the last config apply is reverted target by target |

No new noun (principle 14): the hub is "your agent settings", unused until wanted.

## 4. Concepts

```
Hub (layers: user → profile → project override → repo proposal)
 └─ Item          kind.id, e.g. mcp.github; tools[]; scope user | project:<id>
     └─ Rendering  one per (item, tool, scope) → Target: tool, absolute path, key path,
                   ownership file | block | entry | native        (inventory, §8.1)
```

- **Kinds.** Portable: `context` (Markdown section), `rule` (Markdown + optional path globs),
  `mcp`, `skill` (directory with `SKILL.md`), `command` (slash command Markdown), `agent`
  (subagent Markdown). Per tool: `hook`, `setting`, `plugin`, `snippet` (tmux/nvim text).
- **Item id:** `[a-z0-9][a-z0-9_-]{0,63}`, also the rendered name (server name, skill dir,
  command file), so the user types the same name in every tool.
- **Executable items:** `mcp` with a `command`, every `hook`, `plugin` and `snippet`, and a
  `setting` whose key the descriptor lists in `exec_keys` (Claude `statusLine.command`,
  `apiKeyHelper`, `awsAuthRefresh`, `awsCredentialExport`, `otelHeadersHelper`, `env`,
  `enabledPlugins`, `extraKnownMarketplaces`; Codex `notify`, `shell_environment_policy`).
  They need trust (§12).

## 5. Storage

| What | Where | Format | Why |
|---|---|---|---|
| Hub source | `$XDG_CONFIG_HOME/cairn/hub/` (`hub.toml`, `context/`, `rules/`, `skills/<id>/`, `commands/`, `agents/`, `snippets/`) | TOML + Markdown | desired state (R2), human-edited, can be a git repo |
| Profile layer | `$XDG_CONFIG_HOME/cairn/profiles/<profile>/hub/` | same | per-machine differences |
| Project override | `$XDG_CONFIG_HOME/cairn/hub/projects/<project-id>.toml` | TOML | the user's own per-project changes |
| Repo proposal | `<repo>/.cairn.toml` `[hub]` | TOML | team-shared, untrusted (§12) |
| Ownership | `$XDG_STATE_HOME/cairn/confighub/managed.json` (0600) | `internal/inventory` | which bytes are cairn's |
| Trust | `$XDG_STATE_HOME/cairn/confighub/trust.json` (0600) | JSON | approved hashes |
| Lock / history | `<State>/confighub/lock` (flock); `<State>/history.jsonl` | existing store, kinds `config.*` | one writer; undo |
| Tool descriptors | embedded `internal/confighub/targets/<tool>.toml`; overrides in `$XDG_CONFIG_HOME/cairn/hub/targets/` | TOML | new tool = file |

- Decision: the hub lives under cairn's config directory, not inside a tool's, because it is
  desired state that travels with the user's cairn config and dotfiles.
- Decision: no cache; every command computes the plan from source and targets, because the
  inputs are small (§15 targets).
- New `cairn.toml` keys in `defaults.toml` (so `config explain` knows them):
  `confighub.tools = []` (empty: every tool whose binary or config dir is found) and
  `confighub.follow_roots = []` (§14).

## 6. Source format

```toml
version = 1                        # ~/.config/cairn/hub/hub.toml

[context.base]                     # shared section: rendered into every chosen tool
file = "context/base.md"
tools = ["claude", "codex", "agy"] # default: confighub.tools
order = 10

[mcp.github]
command = "github-mcp-server"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" }, LOG = "warn" }

[mcp.docs]
url = "https://mcp.example.com/mcp"
headers = { Authorization = { secret_cmd = ["pass", "show", "docs"], prefix = "Bearer " } }

[skill.review]                     # skills/review/ copied verbatim; likewise rules/<id>.md
[rule.go-style]                    # (paths = globs), commands/<id>.md, agents/<id>.md

[hook.claude.notify]               # per tool; event names are the tool's own
event = "Notification"
command = ["notify-send", "claude needs you"]

[setting.codex]                    # key paths in the tool's own settings file
model_reasoning_effort = "high"    # also [plugin.claude.<id>] source, [snippet.tmux.<id>] file
```

- **Values.** A string is a literal. `{ env = "NAME" }` and `{ secret_cmd = [argv] }` (optional
  `prefix`) are references, allowed only in `env` and `headers`. Decision: only there, because
  those are the only places target formats take credentials.
- **Layers** resolve user → profile (`profile` of `cairn.toml`) → project override → repo
  proposal; items of the last two have scope `project:<id>`. Decision: a later layer replaces
  a whole item (`disabled = true` removes it), never deep-merges, because merging argv or env
  from two files yields commands nobody wrote.
  `cairn config explain hub.mcp.github` names layer and file (extends `config.Explain`).
- **Validation** (principle 5), all problems listed at once with file:line: strict decode
  (unknown key = error), ids, kinds, tools known to a descriptor, referenced files below the
  hub, skill frontmatter `name` = id and non-empty `description` (knowledge's YAML-subset
  reader, no YAML dependency), the literal-secret check (§11) and the limits of §14.
- **Shared sections.** A target's managed block is every applicable `context` section in
  (`order`, id) order, each headed `<!-- cairn:section <id> -->`. Decision: no include syntax
  of our own, because each tool has its own or none and a third dialect is one more thing to
  learn. Decision: a `setting` cannot be disabled by a later layer, because each top-level
  key under `[setting.<tool>]` is the tool's own key (`disabled` is an ordinary key); a later
  layer replaces the key's value instead.
  Codex receives `rule` items folded into its block (it has no Markdown rules).

## 7. Targets — where each tool keeps what

Descriptors map (kind, tool, scope) to path, format and ownership. Status: **V** = seen on the
reference machine (Claude Code 2.1.336, Codex 0.167.0, agy 1.0.16; for agy also its built-in
docs); **U** = public docs or memory, unverified (§18). C = `{env:CLAUDE_CONFIG_DIR|~/.claude}`,
X = `{env:CODEX_HOME|~/.codex}`, G = agy's global root `~/.gemini/config`.

| Kind | Claude Code | Codex | agy |
|---|---|---|---|
| context, user | `C/CLAUDE.md` block (V) | `X/AGENTS.md` block (U) | `G/GEMINI.md` block (U) |
| context, project | `{repo}/CLAUDE.md` block (V) | `{repo}/AGENTS.md` block (U) | `{repo}/AGENTS.md`, shared with Codex (V docs) |
| rule | `C/rules/<id>.md`, `paths:` frontmatter (U) | folded into the AGENTS.md block | `G/rules/<id>.md`, `{repo}/.agents/rules/<id>.md` (V docs) |
| mcp, user | `~/.claude.json` `mcpServers.<id>`, native command (V file, U flags) | `X/config.toml` `[mcp_servers.<id>]` (V) | `G/mcp_config.json` `mcpServers.<id>` (V docs) |
| mcp, project | `{repo}/.mcp.json` `mcpServers.<id>` (U) | not in v1 | `{repo}/.agents/mcp_config.json` (U) |
| skill | `C/skills/<id>/` (V) | `X/skills/<id>/` (V) | `G/skills/<id>/`, `{repo}/.agents/skills/<id>/` (V docs) |
| command | `C/commands/<id>.md` (U) | `X/prompts/<id>.md` (U) | unsupported |
| agent | `C/agents/<id>.md` (U) | unsupported in v1 | unsupported in v1 |
| hook | `C/settings.json` `hooks.<Event>[]` element (V) | unsupported in v1 | `G/hooks.json` member `"<id>"` (V docs) |
| setting | `C/settings.json` key path (V) | `X/config.toml` key path (V) | `~/.gemini/antigravity-cli/settings.json` (V) |
| plugin | `claude plugin install/enable/disable` (V) | `codex plugin …` (U subcommands) | `agy plugin install/enable/disable` (V) |
| snippet | tmux: `$XDG_CONFIG_HOME/cairn/tmux/hub.conf`, sourced from the generated `cairn.conf`; nvim: `$XDG_CONFIG_HOME/cairn/nvim/hub.lua`, loaded by one line shown in the guide | | |

- MCP shapes: Claude `{"type":"stdio","command","args","env"}` / `{"type":"http","url",
  "headers"}` (U); Codex `command`, `args`, `env_vars = [names]`, `url`,
  `bearer_token_env_var` (U); agy `command`, `args`, `env` / `serverUrl` (V docs).
- Decision: two tools mapping to one file (`{repo}/AGENTS.md` for Codex and agy) get one block
  holding the union of their sections, because a file holds one truth; status lists both tools.
- Decision: an MCP field the target's shape lists no key for above (Codex: literal `env`
  values and any header but an `Authorization` env reference with prefix `Bearer `; agy: any
  header) makes that item `unsupported` for that target, with the field named, because a
  guessed key is a silent no-op at best. A Codex stdio server rendered through the `cairn
  config exec` wrapper may have literal env values: the wrapper sets them, no key is written.
  Likewise a target whose value shape is not V (agy
  `hooks.json` member) ships `enabled = false` until verified.
- Decision: never write Codex `X/rules/*.rules`, because they are command-approval policies
  (V: `default.rules`), not context.
- Decision: a kind a tool lacks is `unsupported` for that tool in plan and status, never
  approximated (no hook "translated" into another tool's event).
- agy also keeps `~/.gemini/antigravity/mcp_config.json` and `~/.gemini/antigravity-cli/mcp/`
  here; cairn writes only `G/mcp_config.json`; doctor lists the others "present, not managed".
- Descriptor fields per target: `format` (`markdown`, `json`, `toml`, `dir`, `native`),
  `ownership`, `rewritten_by_tool` (the tool rewrites the file itself: Codex `config.toml`,
  Claude `settings.json`), `context_max_bytes` (Codex 32 KiB, U), `exec_keys`, `min_version`,
  `tested_versions`, `enabled`, and for `native` the argv templates `add`/`remove` plus the
  file and key path to read back. User descriptors replace built-ins by tool name.

## 8. Ownership and writing

### 8.1 Ownership modes

| Mode | Used for | cairn owns | Identified by |
|---|---|---|---|
| `file` | files cairn created (rules, commands, agents, snippets, skill files); context files adopted whole | whole file | inventory path + hash |
| `block` | context files (the user's file may exist or appear later) | bytes between `<!-- cairn:begin hub -->` and `<!-- cairn:end hub -->` | markers + inventory hash |
| `entry` | JSON member or array element, TOML table or top-level key | that value | inventory path + key + semantic hash |
| `native` | `~/.claude.json` MCP servers, plugins | what the tool's command created | read-back path and key + hash of the value read back |

- `inventory.Entry` gains `Key` (JSON pointer or dotted TOML path; for a native value its
  read-back file and key, e.g. `~/.claude.json` + `mcpServers.<id>`, which keeps file and
  scope and is what adopt records for it); uniqueness
  becomes (Path, Key); format version stays 1 (omitempty; host entries have none). New classes
  `hub-file`, `hub-block`, `hub-entry`, `hub-native`, `hub-adopted` (§10).
- Decision: ownership needs an inventory record; a marker alone never makes bytes ours,
  because a marker copied from a dotfiles repo to another machine would otherwise license
  overwriting a file cairn never wrote there.
- Decision: hashes cover normalized content (BOM removed, CRLF → LF; entries: canonical JSON
  of the parsed value) and the writer reproduces the file's BOM and line endings, because an
  editor's line-ending churn is not a change of meaning.
- Decision: a Claude hook's inventory key is `hooks.<Event>[<id>]` (not a strict JSON pointer),
  so two cairn hooks on one event stay distinct. Its element is located by that record first
  (the element with the recorded hash, else the one element with the item's matcher that no
  other cairn hook claims), then compared by value: a located element that differs is
  `edited`, and `--overwrite` replaces it in place, never appending a second copy; when
  several candidates match, nothing is overwritten.
- Decision: rules folded into a context block (Codex) are headed `<!-- cairn:section
  rule.<id> -->`, because a rule and a context section may share an id. A rule's `paths`
  reach only a target with `paths:` frontmatter (Claude); elsewhere they become an "Applies
  to files matching" line and the plan warns that the rule applies to every file.
- Decision: a skill directory is one `file` record at the directory's path whose hash is
  `DirHash` (sorted names, sha256 of each file's raw bytes, no line-ending normalisation),
  because skill files are copied byte for byte, may be binary, and are written and removed
  together.
- Decision: a block's hash covers the begin-marker line through the end-marker line; an end
  marker that is the file's last line without a newline counts as ending in one. A marker
  indented four or more spaces (an indented code block) is text, not a marker.
- Owned array elements (hook handlers) are found by value hash, not index, because the user
  and the tool insert elements around them.
- Files cairn creates start with a "managed by cairn: edit the hub, then `cairn config apply`"
  comment where the syntax allows (in `SKILL.md` after the frontmatter; none in JSON).

### 8.2 Surgical editors

- **Markdown block:** appended at end of file after one blank line, or replaced between the
  markers. Two begin markers, an end without begin, or a marker inside a code fence →
  `malformed`, nothing written.
- **JSON:** a span editor over `encoding/json` token offsets replaces, inserts (indent inferred,
  else 2 spaces) or deletes one member or element with its comma. Comments, trailing commas or
  duplicate keys → `malformed` (JSONC is not guessed at).
- **TOML:** edits whole tables (`[mcp_servers.github]` with its sub-tables, a contiguous run of
  lines) or a top-level key (placed before the first header). A table defined inline or by
  dotted keys elsewhere → skipped, `cannot edit surgically (line N)`.
- **Invariant of every structured write:** parse before and after; every path the change does
  not own is deep-equal and every byte outside the edited span is identical, else the write
  aborts. Decision: this check instead of decode/re-encode, because re-encoding with
  `go-toml`/`encoding/json` drops comments, order and the unknown keys of newer tool releases.

### 8.3 Write protocol

`apply` takes the lock (≤ 30 s, else "busy", exit 1) and builds the plan. Per target: re-read
(≤ 8 MiB) and compare with the bytes the plan used (compare-and-swap), edit, check the
invariant, write with `fsx.WriteAtomicBeneath` (new: `CreateExclusiveBeneath`, delete:
`RemoveBeneath`) below the target's resolved base, re-read and verify. One history event per
apply, kind `config.apply`: file snapshots plus a module `ops` list (target, key, before/after
value hash); `history.Event` gains `Ops json.RawMessage` and history a per-kind-prefix undo
hook. Decision: `config.*` undo applies the inverse per entry, because a whole-file restore
conflicts as soon as the tool touched an unrelated key; an entry someone else changed is a
conflict for that target only, with `cairn history restore` offered.

- **Native targets:** descriptor argv, no shell, cwd a temp dir (project root for project
  scope), minimal env plus `HOME`, 30 s, process group killed on timeout. The JSON on argv
  holds references (`${GITHUB_TOKEN}`) only. An update is `remove` + `add`; a failed `add`
  re-adds the before value and the target is reported. The file is then read back and must hold
  the desired value, else `native-mismatch`.
- **`rewritten_by_tool` targets:** CAS narrows but cannot close the window between check and
  rename. Apply names running tools (process scan by binary) and continues; a read-back that
  differs from what was written is reported `raced`; the next `status` shows the truth.
- A context file over `context_max_bytes` is a validation warning (Codex truncates, U).
- **Undo and restore scope (hard requirement for the apply engine, plan Task 7).** Tool bases
  (tool directories and `{repo}` project roots) are allowed and confined for `config.*` events
  only (and for undo or restore events that reverted one), never for knowledge, project, task
  or workspace events; a path with a `.git` component below them is refused. The `config.*`
  undo hook and a `history restore` of a `config.*` event re-check every path against a
  currently resolved, currently enabled descriptor target and refuse a path no such target
  produces, instead of trusting the paths recorded in the event or its `ops`. A base that
  equals or contains the home or one of cairn's XDG directories is never a tool base for
  undo. Decision: the history file is trusted only as far as it names targets cairn would
  write today, because a stale or edited event must not turn undo into a general file writer.
  An event recorded without ops is undone whole-file only for plain files and blocks; a
  structured (entry, native) or executable target is never restored from it.
- **Inventory after redo and restore (known limitation).** Undo of an undo event and `history
  restore` write files whole and leave `managed.json` as it is; the next plan shows the target
  `conflict` or `edited`, so nothing is overwritten, and the user adopts it or applies with
  `--overwrite`. Native targets have no snapshots: a redo or `history restore` changes
  nothing of them (re-apply the hub instead).
- **Snapshots hold the user's own bytes.** History snapshots are byte-exact copies of the
  target files, including any secret the user typed into parts cairn does not own; they stay
  only in the 0600 `history.jsonl` until pruned, and `history show`, diffs and `--json` must
  keep never rendering snapshot values unredacted.
- **Entries before the structured editors (tracking, plan Task 11).** Until JSON/TOML entries
  are written, their steps are reported skipped with a warning, so `apply` on a hub with
  settings, hooks or MCP servers exits 4; Task 11 removes this.
- **A hub with errors removes nothing.** When a hub layer does not parse or an item fails
  validation, no output is planned for removal and `apply`/`rm` refuse until it is fixed: a
  typo in `hub.toml` must never read as "every item was removed". A dangling `hub.toml` or
  layer-directory symlink is such an error. Output recorded for a layer that is not there now
  (a misspelt or unsynced profile) is kept and `apply` refuses, saying which layer.
- **Mass removal needs `--prune-all`.** When an `apply` would remove the output of every
  managed item, or of more than half of them, at once, nothing is removed and `apply` refuses,
  naming `cairn config apply --prune-all`. Removing fewer items needs no flag.

## 9. Plan, status, drift, undo

| State (per item, tool, scope) | Meaning | `apply` |
|---|---|---|
| `in-sync` | target equals desired | nothing |
| `pending` | desired changed, target as cairn last wrote it | writes |
| `edited` | owned bytes differ from inventory and desired (hand edit) | skips; `--overwrite <path>` or `adopt --from` |
| `missing` | owned file, block or entry removed by someone | skips; `--overwrite` recreates |
| `conflict` | path/key exists and is not ours (the user has `mcp_servers.github`) | skips; adopt or rename |
| `untrusted` / `proposed` | executable, not approved at this hash / from a repo (§12) | skips; `config trust` |
| `unsupported`, `malformed`, `read-only`, `symlinked`, `too-large` | as named | skips with the fix |
| `outside-roots` | the base resolves outside every allowed root (§14) | skips; `cairn config doctor` |

- `read-only` replaces only `pending` and `missing`; an `edited` or `conflict` target that is
  also read-only keeps its state and is listed as read-only beside it.
- Decision: an unreadable or corrupt `managed.json` fails closed: the plan carries an error
  (`ErrInventoryCorrupt`) and writes nothing; `apply` and `diff` refuse, `status` and
  `doctor` show it as a problem and still list every target, because without the inventory
  no byte can be known to be cairn's.

- **Cross-tool drift** (`config drift`): (a) a shared section whose rendered copies differ
  between tools; (b) per project, unmanaged context files of different tools whose normalized
  text differs, unless one only imports the other (a CLAUDE.md that is `@AGENTS.md` is linked);
  shown as a unified diff, information only. Claude `@path` imports are followed when reading
  (depth ≤ 5, inside the project or home), never written.
- **Capture back:** `config adopt --from <path>` turns an `edited` block, file, skill dir or
  entry into the source; refused for mappings that are not 1:1 (Codex's folded rules).
- **Release and removal:** `config release <item>` drops ownership, files untouched; `config rm
  <item>` removes the item and its output (created files deleted, blocks and entries removed,
  native `remove`). Output of `hub-adopted` items is only released, because it existed before
  cairn. `cairn uninstall` does the same per item (principle 11).

## 10. Adopt

`cairn config adopt [--tool T] [--project P] [--item tool:kind.id]... [--show …] [--yes]`

1. **Scan, read only,** every descriptor location of the chosen tools: ≤ 8 MiB per file, 2 000
   entries, depth 4 in skill dirs, no symlink followed; of `~/.claude.json` only `mcpServers`.
2. **Show** kind, id, location and one verdict: `can adopt`; `already managed`; `literal
   secret` (prints the env var name to export, never the value; adopt again after moving it);
   `executable` (accepting it also approves it, shown in full); `conflict` (same id, different
   content in two tools: choose with `--item claude:mcp.github`); `unsupported`; `malformed`.
   `--show` prints one item redacted, through `ui.SafeText`.
3. **Accept** (asked per item on a terminal, or `--item … --yes`): create the source in the hub
   (exclusive create; an existing hub item of that id is a conflict), record ownership of the
   current bytes as `hub-adopted`, record trust for accepted executable items; one history
   event `config.adopt`. No tool file is opened for writing.

- Decision: adopt never modifies a tool file, not even to add a marker, because the promise is
  "nothing changes until you accept a plan"; afterwards `config diff` is empty for every adopted
  item (tested invariant).
- A hand-written context file is adopted whole as section `<tool>-<scope>`, owned as `file`.
  Not adopted, it is only ever changed by appending the managed block; the first append to an
  existing hand-written file asks once per file (`--yes` accepts).

## 11. Secrets

- A literal in `env`/`headers` whose key matches the redactor's secret-name rules (`*TOKEN*`,
  `*KEY*`, `*SECRET*`, `*PASSWORD*`, `Authorization` …) or whose value `index.Redact` would
  mask is a validation error naming the key and the fix. Decision: reuse
  `internal/agents/index` rules, because a second rule set would drift.
- Decision: the literal check also covers what shares a rendered file with `env` and
  `headers`: a reference's `prefix` and `secret_cmd` arguments, mcp `command` and `args`,
  hook argv, and an mcp `url` (userinfo, or a query parameter named like a secret), because
  a token pasted there reaches the rendered file just the same. A plain number under a
  count-like key (`max_tokens`, `*_limit`, `*_count`, `*_size`, `*_ttl`, `*_timeout`,
  `*_max`) is not a credential; under any other secret key it is. Messages name the item
  and key, never the value.
- **Rendering references:** natively where the format expands them (Claude `"${NAME}"`; Codex
  `env_vars`/`bearer_token_env_var`, U); otherwise, and always for `secret_cmd`, the server
  is rendered as `cairn config exec <item> -- <command> <args>`, which resolves the references
  at launch (env lookup, or the secret command: argv, 10 s), sets them in the child's
  environment and `exec`s the server. Decision: a wrapper, because no target format can run a
  secret command and the value must never be written. The wrapper's command is the cairn binary's
  symlink-resolved path, so after an upgrade that moves it the wrappers show `pending` until the
  next apply. A tool that clears a server's environment (Codex) gets `env_vars` naming the
  referenced variables and what the wrapper needs (`HOME`, `PATH`, `XDG_*`, agent sockets). The wrapper re-checks the item against
  its trust record and refuses when it changed since approval.
- Values never appear on argv, in history `ops`, logs or JSON. Every diff, `show`, adopt
  preview and error passes `index.Redact`, then `ui.SafeText`.
- History snapshots of shared tool files stay byte-exact in the 0600 history file; `cairn
  history show` redacts. Decision: snapshots are not redacted, because a redacted snapshot would
  restore a broken file.

## 12. Trust for executable items

- `trust.json` maps `<layer>:<kind>.<id>@<tool>` to the sha256 of the canonical rendered value
  (argv, env names, url, event and matcher, plugin source and marketplace, target path).
  Approval is per item: `cairn config trust <item>`, or the `apply` prompt on a terminal that
  shows the exact argv and target. Any change needs a new approval, like engine R8 and the task
  `setup` approval.
- Decision: `apply --yes` never approves, because `--yes` runs in scripts and approval must be
  a human act.
- **Repo proposals:** items from `<repo>/.cairn.toml [hub]` are `proposed`, shown but never
  rendered until `cairn config trust <item> --from-repo` (the hash includes the repo file's).
  Non-executable repo sections and rules render once the repo file is trusted (`cairn trust`,
  R8). Decision: repo items need explicit approval, because a cloned repo is untrusted input
  that would otherwise write into the user's home and start programs there.

## 13. CLI and JSON

```
cairn config init | show [item] [--effective] [--project P] | status [--project P]
cairn config diff [item|path] | apply [--project P] [--item I]... [--overwrite PATH]...
                  [--dry-run] [--yes]
cairn config adopt … | drift | trust <item> [--from-repo] | untrust <item> | trust ls
cairn config release <item> | rm <item> | doctor [--tool T] | exec <item> -- argv
cairn config validate | explain <key>            # existing commands, extended to the hub
```

Every command but `exec` takes `--json`; `apply --dry-run` equals `diff`. Exit codes:

| Code | Meaning |
|---|---|
| 0 | done, or nothing differs |
| 1 | error: invalid hub, I/O failure, lock busy, refused, bad usage |
| 3 | `status`, `diff` or `drift` with `--exit-code` found a difference (like `git diff`) |
| 4 | `apply` wrote what it could and skipped at least one target (edited, conflict, untrusted …) |
| 130 | interrupted: the current target finishes, the rest does not start |

```json
{"items":[{"id":"mcp.github","kind":"mcp","layer":"user","source":"hub.toml:9","renderings":[
  {"tool":"codex","scope":"user","path":"/home/u/.codex/config.toml",
   "key":"mcp_servers.github","ownership":"entry","state":"pending","executable":true,
   "trusted":true,"tracked_by_git":false,"diff":"…redacted…","fix":""}]}],
 "skipped":[{"path":"…","reason":"symlinked","fix":"…"}]}
```

Human output passes `ui.SafeLine`; JSON strings are redacted and stripped of control characters
(`\n`, `\t` kept in `diff`). Go API, also the daemon's later `config.*` methods: `Load(dirs)
(Hub, []Problem)`, `Plan(ctx, Hub, Filter)`, `Apply(ctx, Plan, history.Store, Approver)`,
`Scan(ctx, Filter)` + `Adopt(ctx, Choice)`, `Drift(ctx, Hub)`.

## 14. Safety

- **Confinement.** Each target base (C, X, G, a project root, cairn's dirs) is resolved once
  with `filepath.EvalSymlinks`; every read and write below it uses the fsx `*Beneath` helpers
  (openat2 `RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS`, walk fallback). Ids and descriptor paths pass
  `fsx.CleanRel` before any I/O. A base must lie inside `$HOME`, a configured project root or
  cairn's XDG dirs, never in `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube` (as
  `checkKnowledgeRoot`). `history.Store.Confined` gains every base, so undo is as safe.
- **Symlinked dotfiles.** A base that is a symlink (`~/.claude -> ~/dotfiles/claude`) works. A
  symlink below a base is `symlinked` and skipped with the fix: add the link's root to
  `confighub.follow_roots`. Then cairn resolves the link, requires the result inside a follow
  root and writes the real file there (confined below that root); the link stays. Decision:
  opt-in per root, because a stow tree is the user's dotfiles repo and the change shows in its
  `git status`.
- **Limits and odd files.** Read ≤ 8 MiB per target, rendered file ≤ 1 MiB, skill dir ≤ 200
  files / 4 MiB, hub ≤ 2 000 items. Read-only file or dir → `read-only`, never chmod.
  Non-UTF-8 Markdown → `malformed`. A directory, FIFO or device where a file belongs → skipped.
- **Validating rendered output.** JSON and TOML must parse. tmux snippets are parsed with
  `source-file -n` on a private server (`tmux -S <tempdir>/sock -f /dev/null`, killed
  afterwards, never the default socket); Lua with `nvim --clean --headless -u NONE` calling
  `loadfile()` (compiles, never runs), `XDG_*` in a temp dir. No tmux/nvim: skipped, warned.

## 15. Doctor and probes

`cairn config doctor` (and a `confighub` section in `cairn doctor`) reuses the agents doctor
runner: argv only, empty temp cwd, env `PATH HOME LANG`, process group killed after 5 s,
output redacted. Checks: hub valid; per tool its version against `tested_versions` (outside →
`warn` "untested version"); bases exist and are confined; help probes show the subcommands and
flags cairn runs (`claude mcp add-json --help` lists `--scope`; `claude|codex|agy plugin
--help`); `codex mcp list --json` parses, but only once verified not to start servers (until
then `skip`); never `claude mcp list|get`, which health-check, i.e. start, servers (V: help
text); counts per state with the fix command. "Does the tool load this item?" needs a session:
`skip` with the manual check (`/mcp`, `/skills` in Claude; `codex mcp list`).

Targets: `status` over 200 items × 3 tools < 300 ms; no-op `apply` < 500 ms; `status`, `diff`,
`drift` and an unaccepted `adopt` start no tool process.

## 16. Testing

- **Isolation:** each test builds a fake home with C, X, G and XDG dirs under `t.TempDir()`;
  descriptors resolve `{home}` and `{env:…}` from an injected environment, and a helper fails
  the test if any resolved path lies outside its temp dir. No test reads the real HOME/XDG,
  runs real `claude`/`codex`/`agy`, or touches the default tmux server.
- **Fake tools** (extend `internal/agents/testtool`): `claude mcp add-json|remove`, `plugin
  install|enable`, `codex mcp list --json`, `agy plugin …`, writing into the fake home and
  recording argv; modes that fail, hang, or rewrite the file meanwhile.
- **Unit and fuzz:** the three editors against the §8.2 invariant over corpora with CRLF, BOM,
  comments, unknown keys, nested arrays, Unicode keys; hub decoding and layer replacement;
  literal-secret check; trust hash changes on any field; goldens per tool and kind, native argv.
- **Properties:** adopt → empty diff; apply twice → second a no-op; apply → hand edit → apply
  skips → `--overwrite` → undo restores the hand edit; crash between temp write and rename keeps
  the old bytes; a concurrent writer during apply → CAS refusal, its bytes kept; undo after the
  tool changed an unrelated key succeeds per entry.
- **e2e** (`internal/e2e`): init → adopt a fake Claude+Codex setup → add an MCP server → trust →
  apply → in sync → hand-edit a block → `edited` → capture back → undo.

## 17. Review focus — inputs most likely to bite

1. Rendered output edited by hand; markers deleted, duplicated, fenced or pasted elsewhere.
2. CRLF, UTF-8 BOM, a lone `\r`, NUL bytes, non-UTF-8 in context files.
3. Stowed dotfiles: file and directory symlinks, links to links, a link outside every follow
   root, `~/.claude` itself a link.
4. Read-only files (home-manager/Nix generated `settings.json`), read-only dirs, other owners.
5. The tool rewriting its config during apply (Codex trust and hook state, Claude `/config`,
   plugin installs); two cairn processes; Ctrl-C between native `remove` and `add`.
6. Unknown keys, comments, order and formatting from newer releases; TOML tables defined inline
   or by dotted keys; duplicate JSON keys; JSONC.
7. Huge files (`~/.claude.json` grows to many MiB), thousands of skills; malformed config left
   by a tool that crashed mid-write (reported, never repaired).
8. Version drift: renamed keys (MCP `type`), moved directories (Codex prompts → skills), new
   required fields, a descriptor older than the installed tool.
9. Secrets: a literal token in an adopted entry, in `headers`, in argv, in an error quoting
   a file.
10. A repo `.cairn.toml` proposing an MCP server or hook; a renamed item keeping old trust.
11. Same id with different content in two tools at adopt; `{repo}/AGENTS.md` read by Codex
    and agy alike, so a block meant for one reaches both.

## 18. Not verified against real tool versions

Each is checked on a real install (then `tested_versions` updated) or by the named probe; until
then its target ships with `enabled = false` in the descriptor:

- Claude: `C/rules/` and `paths:` frontmatter; `C/commands/` and `C/agents/` frontmatter keys;
  `.mcp.json` shape and `type` values; `${VAR}` / `${VAR:-default}` expansion in MCP `env` and
  `headers`; `claude mcp add-json <name> <json> --scope user|local` and `remove --scope` (help
  probe); `CLAUDE_CONFIG_DIR` also moving `~/.claude.json`; import depth 5.
- Codex: `X/AGENTS.md` as global context, `AGENTS.override.md`, `project_doc_max_bytes`
  default, absence of `@import`; `env_vars` and `bearer_token_env_var`; `X/prompts/` still
  read in 0.167; user-level hook files and their `hooks.state` trust; whether `codex mcp list
  --json` starts servers; `codex plugin` subcommands; project `.codex/config.toml`.
- agy: `G/GEMINI.md` or `G/AGENTS.md` as global context; which of its three MCP files the CLI
  reads; `env` expansion in `mcp_config.json`; `{repo}/.agents/mcp_config.json`;
  `.agents/agents/<name>/agent.json` subagents (binary strings only).
- tmux `source-file -n` (tmux ≥ 3.2 assumed).

Ruling (final review): the Codex user MCP target (`X/config.toml [mcp_servers.<id>]`, V) ships
enabled although `env_vars` is listed above. The only `env_vars` cairn writes is the `cairn config
exec` wrapper's own rendering (§11): cairn authors both that entry and the program it starts, and
the list names only what the wrapper needs passed through; it is not a user-authored field
translated into an unverified key. What stays unverified, and is therefore never rendered for a
hub item: `bearer_token_env_var` (a `url` server whose `Authorization` header is a reference is
`unsupported` for Codex, as is any other header), Codex expanding references natively, and
whether Codex keeps a variable `env_vars` names when it clears a server's environment (if it does
not, the wrapper reports the missing variable at launch; nothing is written with a value).

## 19. Milestones

Each is one implementation plan, usable on its own.

- **C1 — read side.** Hub loader (layers, strict decode, validation, literal-secret check),
  descriptors, path resolution and confinement, `config init|show|status|validate|explain`
  for every kind (states computed, nothing written), doctor section.
- **C2 — files and blocks.** Inventory `Key`, lock, CAS, Markdown block editor, `file`
  ownership (rules, commands, agents, skills, snippets with §14 checks), `diff`, `apply`,
  history `ops` and per-entry undo, `edited`/`missing`/`conflict`, `rm`, `release`.
- **C3 — structured entries.** JSON and TOML editors with the invariant; settings and MCP
  entries for Codex, agy and Claude `settings.json`; secret references and `config exec`.
- **C4 — executable items.** Trust store and prompts, hooks, MCP stdio trust, native targets
  (Claude MCP, plugins of all three tools), `native-mismatch`, `raced`.
- **C5 — adopt and drift.** Read-only scan per tool, verdicts, accept flow, capture back,
  cross-tool drift with import-aware comparison.
- **C6 — projects.** Project overrides and project-scope targets (`tracked_by_git` label, one
  confirmation per tracked file), repo proposals with R8 trust, `follow_roots`.

## 20. Open questions and builder's calls

- A cairn-owned Claude plugin as carrier (one directory, clean uninstall, but `cairn:`-prefixed
  names) vs native placement — revisit after C4.
- Generic hook events (cairn `on_waiting` → each tool's event) once agents' hook mapping has
  been used for a while.
- Builder's calls: package layout, descriptor field names beyond those named here, output
  wording, temp names, the running-tool scan and prompt text, within the principles.
