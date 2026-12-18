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
cairn todo add write the docs              # in the project's directory: every word is the title
cairn todo add -p api fix login --conv 01JW…  # another project, linked to a conversation
cairn todo ls                              # doing, then todo; outside a project: every board
cairn todo ls api --all --json             # done ones too, machine-readable
cairn todo start 3                         # todo → doing
cairn todo done api/3                      # → done (records when)
cairn todo reopen 3                        # back to todo
cairn todo edit 3 "fix login on Safari"
cairn todo rm 3                            # cairn undo brings it back
```

The project of `todo add` is `-p <project>`, or the one word before `--`; without either, all the
words are the title and the task goes to the project of the current directory (`cairn todo add api
is slow` adds "api is slow" there). A title starting with `-` goes after `--`:
`cairn todo add api -- -v flag is ignored`. A task id that a hand-edited board file holds twice is
refused until the file gives each task its own id.

## Notes

```
cairn note                     # open in $VISUAL / $EDITOR (vi without either)
cairn note api --print         # print them
cairn note --append "- pool size is 20 (load test 2026-12)"
cairn note api --stdin < notes.md   # replace them
cairn note api --stdin --base 3f2a…  # replace them only if still at that revision (exit 3 if not)
```

From the web (no terminal), `cairn note <project>` opens the editor in a new window of your tmux
client. If the notes change while you edit (another cairn wrote them), nothing is saved and you are
asked to edit again.

## In the terminal UI

The preview of a project (home, wide terminal or `Ctrl-/`) shows what is in progress, the next todos,
the last five done with their dates, and the first lines of the notes.

| Key | Does |
|---|---|
| `T` | add a task to the selected (declared) project (asks the title) |
| `E` or `N` | edit the project's notes in `$EDITOR` |
| `:` | start, finish, reopen, rename or remove a task (each entry shows its command) |

## In the browser and on the phone

The home row of a project shows its count of open tasks; a tap opens the project's **Board** tab:
the tasks (add, Start, Done, Reopen, edit the title, remove), the last conversations and the notes,
with an editor. Each button runs the `cairn todo` command the Commands panel shows; Save on the notes
runs `cairn note <project> --stdin --base <revision>`: if the notes changed elsewhere since you
opened the editor (another device, the terminal), nothing is overwritten. The page says "notes changed
elsewhere" and keeps your text; Reload loads the new notes, Save anyway replaces them with yours.
Notes up to 256 KiB save from the page, Russian text included (it is URL-encoded on the way, so the
notes route takes a larger request than the rest of the page; the page refuses longer notes with a
message and keeps the text). Notes over 48 KiB are shown cut and are edited with `cairn note`. The
board is not redrawn while you type in it.

## Files

`~/.local/state/cairn/board/<project>.json` (tasks) and `<project>.md` (notes), mode 0600 in a 0700
directory, written atomically under a lock so two cairns never lose each other's change. An implicit
project's files are named `~<hash>` and hold its root. They are plain files: back them up, sync or
read them as you like.

`cairn project rename` moves the project's board (both files) with it, in the same history event,
so `cairn undo` moves it back; it refuses when the new id has a board already. In the history a
change to a long board file is kept as the lines that changed: `cairn undo` reverts it,
`cairn history restore` of such an event is refused (it has no whole file to write).
