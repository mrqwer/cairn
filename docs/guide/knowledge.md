# Knowledge guide

Notes about your projects that know which code they describe. They are plain Markdown files, so
any editor works. When the code a note is anchored to changes, cairn marks the note stale.

## Quickstart

1. Pick the folder. The default is `~/.local/share/cairn/knowledge`; to use your own (an Obsidian
   vault, a repo) set it in `~/.config/cairn/cairn.toml`:
   ```toml
   [knowledge]
   root = "~/notes"          # absolute or ~/; must exist
   ```
   Check with `cairn config explain knowledge.root`.
2. Write a note: `cairn knowledge add "pgxpool max 20" --type decision --project api`
   (opens `$EDITOR`; `--text-file FILE` or `-` takes the body instead). `kb` is short for `knowledge`.
3. Link it to code: add `--anchor api:internal/db/pool.go#L12-40` (repeatable), or later
   `cairn knowledge adopt` / edit the `anchors:` list. `#L12-40` and a directory are optional.
4. See what went stale: `cairn knowledge status`. Nothing printed but `stale 0` means all is true.
5. Say a note is still true: `cairn knowledge confirm api/pool-max-20`.
6. Search: `cairn knowledge find pool connections` (every word must match), `ls`, `show <note>`.
7. Give it to your agents: see MCP below.

A finished task writes its record here too (`cairn task record`, see the [agents guide](agents.md)).

## Notes

A note is a `.md` file with a short frontmatter. `<note>` in a command is its `id` or its path under
the root, with or without `.md`.

- **Managed** notes start with `cairn: 1` (plus `id`, `title`, `type`, `project`, `tags`,
  `anchors`, ...). cairn changes only its own keys; the rest of the file stays byte for byte.
- **Foreign** notes (no `cairn: 1`) are read, found and may be edited or deleted, never rewritten
  behind your back. `cairn knowledge adopt <note>` makes one managed.
- Types: `decision`, `runbook`, `how-to`, `record`, `incident`, `note`.
- `archive` / `unarchive` hide a managed note from find, ls, status and MCP.

If you used cairn before and `<State>/records` exists while the default folder does not, cairn
keeps using the old folder and `cairn doctor` prints the exact `mv` and config line. It never
moves files itself.

## Anchors and states

`cairn knowledge status` compares each anchor with `HEAD` of the project's main checkout.

| State | Meaning | Stale |
|---|---|---|
| `fresh` | the file is as it was | no |
| `touched` | small or whitespace-only change | no |
| `pending` | the change is on a local branch, not merged yet | no |
| `changed` | enough lines changed (or the `#L` range, or the symbol) | yes |
| `moved` / `deleted` | the file was renamed / is gone | yes |
| `unknown` | no baseline, repo gone, old commit pruned | yes |

"Enough" is `knowledge.stale_lines` (default 10; also a quarter of the file, whichever is less):

```toml
[knowledge]
stale_lines = 20
```

`confirm` re-bases stale anchors to now (a moved file gets its new path, a deleted one is dropped).
`--anchor TARGET` limits it to one.

## Undo

Every write (`add`, `edit`, `archive`, `rm`, `confirm`, `adopt`, `task record`) is one history
event: `cairn undo` restores the previous bytes, and brings back a deleted note.
A change made by another program while cairn was working is refused, not overwritten.
`rm` asks first (`--yes` skips it).

## Search index

The index is a cache under `~/.cache/cairn/knowledge/` and is rebuilt any time
(`cairn knowledge reindex`). It holds redacted text only. Never indexed:

- secrets: private keys, tokens (`ghp_`, `sk-`, `AKIA`...), passwords, URL credentials are masked
  before anything is stored, and again in every result;
- symlinks, dot-folders (`.obsidian`, `.git`, `.trash`), `node_modules`, non-`.md` files;
- notes over 1 MiB, more than 50 000 notes, folders deeper than 32; they are listed as skipped;
- paths you list in `knowledge.ignore` (gitignore-style, no `!`):
  ```toml
  [knowledge]
  ignore = ["private/", "*.draft.md"]
  ```

The first search over a big vault is slow (about 30 s for 10 000 notes / 50 MB, because of the
redaction); later ones take well under a second.

## MCP: let agents read your notes

`cairn knowledge mcp` serves four read-only tools over stdio: `knowledge_search`, `knowledge_get`,
`knowledge_list_stale`, `knowledge_notes_for_path`. Everything is redacted and marked as untrusted
text. Agents cannot write notes.

Claude Code:

```
claude mcp add cairn-knowledge -- cairn knowledge mcp
```

Codex, in `~/.codex/config.toml`:

```toml
[mcp_servers.cairn-knowledge]
command = "cairn"
args = ["knowledge", "mcp"]
```

Scope: the agent sees the notes of the project it was started in (its root or task worktree) plus
notes without a project. `--project api` fixes it, `--all` serves every project:

```
claude mcp add cairn-knowledge -- cairn knowledge mcp --project api
```

Remove it with `claude mcp remove cairn-knowledge`, or delete the Codex block. `cairn` must be on
the `PATH` of the tool.
