# Security policy

cairn runs next to your AI tools and can send keys to their panes, start programs and serve a web
page, so security reports get priority over everything else.

## Reporting a vulnerability

Please **do not open a public issue.** Report it privately through GitHub's
[private vulnerability reporting](https://github.com/mrqwer/cairn/security/advisories/new)
("Report a vulnerability" on the Security tab).

Include the cairn version (`cairn --version`), your OS, and the steps or a proof of concept. You get an
answer within 7 days. A confirmed problem is fixed in a release as soon as it is ready, and the
advisory credits you unless you ask not to be named.

## Supported versions

Only the latest release gets security fixes. Upgrade with the way you installed
(`install.sh` again, `brew upgrade cairn`, your AUR helper, or `go install …@latest`).

## In scope

- The web dashboard: anything that lets another site, another local user or a network peer read
  data or run an action (token, cookie, Host/Origin/CSRF checks, the read-only `--listen` mode).
- Approvals: keys sent to a pane that does not show the prompt the user approved.
- Anything that copies, prints or sends login files or tokens, or a redaction that leaks a secret.
- Command execution from data cairn reads: transcripts, repository `.cairn.toml` files, adapter files,
  tmux names, notes.
- `install.sh` and the release artifacts (checksums, signatures).

Out of scope: problems that need an attacker who already runs code as your user, and the AI tools'
own behaviour (report those to their vendors).

## How cairn is built to be safe

The short version is in [docs/guide/ui.md](docs/guide/ui.md#security-in-short): loopback-only web
with a per-launch token, every action previews and runs only the argv it showed, transcripts are never
changed except by an explicit purge, approvals are bound to the prompt on screen, and there is no
"always allow".
