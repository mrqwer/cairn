# Contributing to cairn

Thanks for helping. Bug reports with exact steps are as welcome as code. A small, focused pull
request with a test is the fastest way to get a change in.

## Before you start

- **A bug:** open an issue with the bug template. Paste `cairn --version`, `cairn doctor` output
  and the exact command you ran. Remove anything private first (paths, project names, tokens).
- **A feature, or anything that adds a command, key, screen or config key:** open an issue first,
  so the shape is agreed before you write the code. cairn keeps its daily surface small on purpose
  ([docs/principles.md](docs/principles.md), §14).
- **A security problem:** do not open an issue. See [SECURITY.md](SECURITY.md).

## Build and test

You need Go (the version in `go.mod`) and tmux 3.2 or newer.

```
go build ./...
go vet ./...
go test -p 4 ./...                         # unit tests
go test -p 4 -tags e2e ./internal/e2e/     # end-to-end, real tmux on private sockets
golangci-lint run                          # CI runs v2.16
```

The tests never touch your own setup: each one gets a temporary `HOME` and XDG tree and its own tmux
socket, and AI tools are stand-ins (`internal/agents/testtool`) that call no model and no network.
Run them from a shell outside tmux, or unset `TMUX`, `TMUX_PANE`, `CLAUDE_CONFIG_DIR` and `CODEX_HOME`
first. `just perf` runs the timed budgets (never under `-race`).

To try a change by hand without your own data: `go run ./cmd/cairn system demo` opens a throw-away
cairn with 150 made-up conversations on a tmux server of its own and removes it when you leave.
With your own config but a separate tmux server: `cairn --socket try …`.

## Where things are

| Path | What |
|---|---|
| `cmd/cairn` | the binary's entry point |
| `internal/cli` | every command (cobra); the help text is the reference for `docs/guide/commands.md` |
| `internal/ui/tui`, `internal/web` | the terminal UI and the web dashboard (`static/js/<screen>.js` per screen) |
| `internal/agents` | conversations, accounts, approvals, tasks; `adapter/builtin/*.toml` describe claude, codex and agy |
| `internal/workspace`, `internal/reconcile`, `internal/tmux` | declared projects and how tmux is made to match |
| `internal/confighub` | the config hub (one source, rendered into each tool's files) |
| `internal/host`, `internal/knowledge`, `internal/nvim` | optional modules |
| `profiles/examples` | example configurations, loaded and planned by `go test ./profiles/` |
| `docs/guide` | the user guide; `docs/specs` the designs; `docs/principles.md` the rules |

A new AI tool usually needs only an adapter file: copy `internal/agents/adapter/builtin/codex.toml`
to `~/.config/cairn/tools/<name>.toml`, adjust it, and run `cairn doctor agents`. Send it as a built-in
when it works.

## What a pull request needs

- **One topic.** Unrelated fixes go in their own pull request.
- **A test** that fails without the change. Tests use temp dirs and private tmux sockets only.
- **Docs** in `docs/guide/` for anything a user sees. Every action in the terminal UI or the web has
  the exact CLI command it runs, and the guide shows it.
- **No personal data** in code, tests or examples: no real paths, names, hosts or tokens. Something
  specific to one person or machine belongs in a profile, not in the product (principle 13).
- **No new runtime dependency** and no external web asset (fonts, CDNs, analytics) without an issue
  agreeing to it first. The web UI uses the palette in `internal/web/static/app.css`; a test checks it.
- **Commit messages** that say what changed and why, in the present tense, one line where it fits.
- `go build`, `go vet`, both test runs and `golangci-lint run` pass.

Reviews look at correctness first, then at whether the change adds a concept users must learn.
Expect questions; a "no" to a feature usually comes with a way to do it in a profile or an adapter.

## Releases

Maintainers tag `v*`; CI builds a draft release, and publishing it updates Homebrew. The AUR package
is rendered by `packaging/aur/pkgbuild.sh`. Details: [docs/guide/install.md](docs/guide/install.md#release-maintainers).

## License

By contributing you agree that your contribution is licensed under the project's
[LICENSE](LICENSE).
