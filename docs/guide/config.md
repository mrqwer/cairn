# Harness guide

What each AI tool (Claude Code, Codex, agy) is set up with: memory files, skills, slash commands,
plugins, MCP servers and hooks. cairn reads these files; it does not write them, except the hooks
you install with `cairn agent hooks install` (shown as a diff first).

## What each tool has (read-only)

`cairn config ls` needs no hub: it reads each tool's own directory and prints one row per memory file
(CLAUDE.md, AGENTS.md, GEMINI.md), skill, slash command, plugin, MCP server and cairn hook, one
column per tool (claude, codex, agy; an account only when it has an item of its own, one main lacks or has
with other content; accounts share main's by link). ✓ present, ✗ absent, ≠ same name with other content. MCP servers show program,
transport and environment variable *names*, never values. `--project <id|dir>` adds the project's own
items (claude's local-scope MCP servers of `~/.claude.json` included) and flags drift: an item one tool has and another could have but lacks, and CLAUDE.md vs
AGENTS.md differing in over 30% of lines. `--json` lists every path.

`cairn config memory [<project>]` lists the memory files every conversation there loads, from `~` down
to the project root (from `/` when it is outside `~`): lines, ≈ tokens (chars/4) and the total per
tool; a file over 200 lines is flagged. Neither command runs or writes anything; open a file with
`$EDITOR <path>`. The web shows both on its Harness page.

## cairn's own settings

`cairn settings` lists and changes cairn's keys, `cairn config explain [<key>]` shows each value and
the layer that set it, `cairn config validate` checks the merged configuration.

The config hub of v3 (`hub.toml`, `cairn config apply`, trust) was removed in v4. A `[confighub]`
section left in `cairn.toml` is ignored and named once by `cairn doctor`; the files it wrote into
the tools stay as they are, and `~/.config/cairn/hub/` is left untouched.
