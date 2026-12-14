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
4. See what went stale: `cairn knowledge status`. When all is true it prints one line,
   `notes 1 · stale 0 · unknown 0 · skipped 0`. After the code changed it also lists the note:
   ```
   notes 1 · stale 1 · unknown 0 · skipped 0
   api/pgxpool-max-20.md  api:internal/db/pool.go  changed  21 lines changed in L12-40 across 1 commits since 11d98d4
     fix: cairn knowledge confirm api/pgxpool-max-20.md
   ```
5. Say a note is still true: `cairn knowledge confirm api/pgxpool-max-20`.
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
History keeps full, unredacted snapshots of the note (before and after) in
`~/.local/state/cairn/history.jsonl` (mode 0600) so that `cairn undo` can restore them. `rm` does
not purge them, and `cairn history show <id>` prints them (control characters removed). Keep
secrets out of notes.
`rm` asks first (`--yes` skips it).

## Search index

The index is a cache under `~/.cache/cairn/knowledge/` and is rebuilt any time
(`cairn knowledge reindex`). It holds redacted text only. Never indexed:

- secrets: private keys, tokens (`ghp_`, `sk-`, `AKIA`...), passwords, URL credentials are masked
  in the index and in every search or MCP result. Your note files themselves are not changed, and
  `show` prints the file as it is;
- symlinks, dot-folders (`.obsidian`, `.git`, `.trash`), `node_modules`, non-`.md` files;
- notes over 1 MiB, more than 50 000 notes, folders deeper than 32; they are listed as skipped;
- paths you list in `knowledge.ignore` (gitignore-style, no `!`):
  ```toml
  [knowledge]
  ignore = ["private/", "*.draft.md"]
  ```

The first search over a big vault is slow (about 8 s for 10 000 notes / 50 MB on 16 cores, because
of the redaction, which runs in parallel); later ones take well under a second.

### Point it at a DevLog / Obsidian vault

`knowledge.root` defaults to `~/.local/share/cairn/knowledge`. To search your own vault instead,
point it there and leave out the folders that are not your notes (other people's repositories, the
trash):

```toml
[knowledge]
root = "~/DevLog"
ignore = ["90_Library_Repos/", "99_System/_trash/"]
```

cairn reads such a vault; it writes notes only through `cairn knowledge` commands you run. The home
and the web read the project cockpit notes and today's daily from `~/DevLog` whatever the root is
(see the `note` key in the [workspace guide](workspace.md)).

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
