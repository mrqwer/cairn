# Install and release

## Install

```
curl -fsSL https://raw.githubusercontent.com/mrqwer/cairn/main/install.sh | sh
brew install mrqwer/tap/cairn
go install github.com/mrqwer/cairn/v4/cmd/cairn@latest
yay -S cairn-cli-bin      # Arch Linux, from the AUR (any AUR helper, or makepkg)
```

Linux and macOS, amd64 and arm64 (Linux tested; macOS builds and passes CI; on Windows, WSL2 should
work but is untested). Reading your conversations needs nothing
else; project windows need tmux 3.2 or newer; desktop notifications use `notify-send` (Linux) or
`osascript`/`terminal-notifier` (macOS) when present.

On a Mac, every step from Homebrew to the phone: [macos.md](macos.md). What each feature does:
[features.md](features.md). Upgrading from v3 (what v4 removed, and what to do if you used
`cairn host apply`): [upgrade-v4.md](upgrade-v4.md).

`install.sh` is a POSIX sh script. It downloads `cairn_<os>_<arch>.tar.gz` and `checksums.txt` from
the release, refuses to install when the archive's sha256 does not match (or `checksums.txt` lacks
it, or there is no sha256 tool), checks the signature of `checksums.txt` with cosign first when
cosign is installed, and installs the binary to `~/.local/bin/cairn`. It never uses sudo: a
directory it cannot write is an error. Settings, as environment variables:

| Variable | Default | What |
|---|---|---|
| `CAIRN_TOOL` | `cairn` | `cairn-desk` installs cairn-desk instead (same as `--desk`; [desk.md](desk.md#install)) |
| `CAIRN_VERSION` | latest | a release such as `v3.0.0` |
| `CAIRN_INSTALL_DIR` | `~/.local/bin` | where the binary goes |
| `CAIRN_RELEASE_URL` | the GitHub release | a URL or a local directory holding the release files |
| `CAIRN_NO_COSIGN` | unset | `1` skips the signature check even with cosign installed |

To check a download by hand: `sha256sum -c checksums.txt --ignore-missing`, and
`cosign verify-blob --certificate checksums.txt.pem --signature checksums.txt.sig
--certificate-identity-regexp '^https://github\.com/mrqwer/cairn/\.github/workflows/release\.yml@refs/tags/v'
--certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt`.

The release is signed with cosign v2 (certificate and signature files). cosign v3 moved to
sigstore bundles; if your cosign v3 refuses the certificate and signature, check the sha256 by
hand as above, or install with `CAIRN_NO_COSIGN=1`. A bundle (`sign-blob --bundle`) is planned
once the release workflow moves to cosign v3.

Then: `cairn` (the home), `cairn web` (the browser), optionally `cairn init`
([commands.md](commands.md#cairn-init)). To look around first without your own data:
`cairn system demo` ([commands.md](commands.md#cairn-system-demo)).

## Release (maintainers)

A `v*` tag runs `.github/workflows/release.yml`: vet and tests, then goreleaser
(`.goreleaser.yaml`) builds the four archives, `checksums.txt`, an SBOM per archive (syft),
the changelog from the commits, and signs `checksums.txt` keyless with cosign (the workflow's
GitHub OIDC identity). The release is a **draft**: check it, then publish it. Publishing runs the
`tap` job: it downloads the published `checksums.txt`, renders the formula with
`packaging/homebrew/formula.sh <version> checksums.txt [cairn|cairn-desk]` and pushes
`Formula/cairn.rb` and `Formula/cairn-desk.rb` to `mrqwer/homebrew-tap` in one commit (needs the `HOMEBREW_TAP_TOKEN` secret, a token that can push to the tap;
without it the job says so and does nothing).

The AUR package `cairn-cli-bin` is pushed by hand after publishing (pacman versions take no hyphen, so a
pre-release such as `v3.1.0-rc1` is not packaged):

```
gh release download v3.0.0 --repo mrqwer/cairn --pattern checksums.txt --dir dist
git clone ssh://aur@aur.archlinux.org/cairn-cli-bin.git aur-cairn-cli-bin
sh packaging/aur/pkgbuild.sh 3.0.0 dist/checksums.txt aur-cairn-cli-bin
cd aur-cairn-cli-bin && makepkg --verifysource && git add PKGBUILD .SRCINFO && git commit -m 3.0.0 && git push
```

A packaging-only fix of the same release bumps pkgrel: a fourth argument (`… aur-cairn-cli-bin 2`, default
1). `pkgbuild.sh` writes `PKGBUILD` and `.SRCINFO` (the same `makepkg --printsrcinfo` prints) with the
sha256 of both linux archives; the package installs the binary, the license, the README and the
bash, zsh and fish completions. It conflicts with the AUR's unrelated `cairn` package (both
install `/usr/bin/cairn`) and does not provide it.

The actions are pinned by commit; goreleaser, cosign and syft by version through `go install`
(the Go checksum database verifies them). `go test ./packaging/` runs `install.sh` against a
release directory it builds (sh, and bash in POSIX mode), renders the formula and the AUR package and checks that the
archive names agree and every action is pinned. Locally, with goreleaser installed:
`goreleaser check` and `goreleaser release --snapshot --clean --skip=sign,sbom,publish`.
