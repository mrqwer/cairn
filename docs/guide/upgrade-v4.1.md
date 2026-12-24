# Upgrading to v4.1

Nothing breaks. Your conversations, accounts, projects, tasks and settings stay as they are, and cairn
without a hub works as v4.0 did. Upgrade the same way you installed.

## What is new

- **Team hub**: hand specs, bugs and verifications to teammates, with agents helping and people
  deciding. `cairn hub` and `cairn handoff` (listed in `cairn system --help`). Guide: [hub.md](hub.md).
- **cairn-desk**: claude and codex in a local web page on Windows, macOS and Linux, without tmux. A
  separate binary. Guide: [desk.md](desk.md).
- **Agent tools for handoffs** (MCP), added to claude and codex sessions only after you join a hub
  <!-- verify -->.
- A new setting, `hub.url`, written by `cairn hub join`.

## A new file: history.jsonl.lock

You will see `history.jsonl.lock` next to `history.jsonl` in cairn's state directory. It is an empty
lock file. Leave it there; do not commit or sync it on purpose.

## Windows status

- `cairn-desk` is the Windows program. Its Windows support is new: it is built and tested in CI
  <!-- verify -->, and has had little use on real machines. System notifications and opening the
  browser have not been tried by hand on Windows.
- `cairn` itself still needs Linux or macOS with tmux (WSL2 should work, untested).
- On Windows, file-safety checks against symlinks and junctions are weaker than on Linux and macOS:
  there is a small window between the check and the use.
