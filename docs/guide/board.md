# The project board

Per project, cairn keeps a short task list (todo, doing, done) and one Markdown notes file: where
things are, decisions, what comes next. It answers "what did I do last here" at a glance, next to the
project's conversations.

- **Tasks**: `cairn todo`. Each task has a short id (`#3`), a one-line title (up to 200 characters),
  a status, when it was made, changed and finished, and optionally the conversation it belongs to.
- **Notes**: `cairn note`. One Markdown file per project, up to 256 KiB.
- **Undo**: every change is in `cairn history`, and `cairn undo` reverts it, a removed task included.

## Which project

`[project]` is optional everywhere. Without it cairn uses the project containing the current directory
(the one `cairn project which` prints). In a git repository that is not a declared project, the board
belongs to that repository, like the "other repos" rows of the home view. A task is `<id>` or
`<project>/<id>`; a bare id is looked up on the current project's board first, then on the one board
that has it.

## Tasks

```
cairn todo add "write the docs"            # in the project's directory
cairn todo add api "fix login" --conv 01JW…  # another project, linked to a conversation
cairn todo ls                              # doing, then todo; outside a project: every board
cairn todo ls api --all --json             # done ones too, machine-readable
cairn todo start 3                         # todo → doing
cairn todo done api/3                      # → done (records when)
cairn todo reopen 3                        # back to todo
cairn todo edit 3 "fix login on Safari"
cairn todo rm 3                            # cairn undo brings it back
```

A title starting with `-` goes after `--`: `cairn todo add api -- "-v flag is ignored"`.

## Notes

```
cairn note                     # open in $VISUAL / $EDITOR (vi without either)
cairn note api --print         # print them
cairn note --append "- pool size is 20 (load test 2026-12)"
cairn note api --stdin < notes.md   # replace them
```

From the web (no terminal), `cairn note <project>` opens the editor in a new window of your tmux
client. If the notes change while you edit (another cairn wrote them), nothing is saved and you are
asked to edit again.

## In the terminal UI

The preview of a project (home, wide terminal or `Ctrl-/`) shows what is in progress, the next todos,
the last five done with their dates, and the first lines of the notes.

| Key | Does |
|---|---|
| `T` | add a task to the selected project (asks the title) |
| `E` | edit the project's notes in `$EDITOR` |
| `:` | start, finish, reopen, rename or remove a task (each entry shows its command) |

## In the browser and on the phone

The home row of a project shows its count of open tasks; a tap opens the project's **Board** tab:
the tasks (add, Start, Done, Reopen, edit the title, remove), the last conversations and the notes,
with an editor. Each button runs the `cairn todo` command the Commands panel shows; Save on the notes
runs `cairn note <project> --stdin`. Notes over 48 KiB are shown cut and are edited with `cairn note`.

## Files

`~/.local/state/cairn/board/<project>.json` (tasks) and `<project>.md` (notes), mode 0600 in a 0700
directory, written atomically under a lock so two cairns never lose each other's change. An implicit
project's files are named `~<hash>` and hold its root. They are plain files: back them up, sync or
read them as you like.
