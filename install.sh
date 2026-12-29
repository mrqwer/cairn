#!/bin/sh
# Install cairn (or cairn-desk) from its GitHub release:
#
#   curl -fsSL https://raw.githubusercontent.com/mrqwer/cairn/main/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/mrqwer/cairn/main/install.sh | sh -s -- --desk
#
# (cairn-desk on Windows: install.ps1.)
# It picks the archive for this OS and CPU, checks it against the release's
# checksums.txt (sha256) before anything is installed, checks the signature
# of checksums.txt too when cosign is installed, and puts the binary in
# ~/.local/bin. It never uses sudo and writes nothing else.
#
# Settings (environment):
#   CAIRN_TOOL         cairn (default) or cairn-desk; --desk is CAIRN_TOOL=cairn-desk
#   CAIRN_VERSION      a release such as v3.0.0 (default: the latest)
#   CAIRN_INSTALL_DIR  where the binary goes (default: ~/.local/bin)
#   CAIRN_RELEASE_URL  where the release files are: a URL or a local
#                      directory (default: the GitHub release)
#   CAIRN_NO_COSIGN=1  skip the signature check even when cosign is installed
set -eu

# Everything runs from main, called on the last line: a download cut
# short runs nothing.

repo="mrqwer/cairn"

say() { printf 'cairn install: %s\n' "$*"; }
die() {
	printf 'cairn install: %s\n' "$*" >&2
	exit 1
}

# fetch NAME: the release file NAME into $tmp (1 when it is missing).
fetch() {
	case "$base" in
	/*)
		[ -f "$base/$1" ] || return 1
		cp "$base/$1" "$tmp/$1"
		;;
	*)
		if command -v curl >/dev/null 2>&1; then
			curl -fsSL --proto '=https,file' -o "$tmp/$1" "$base/$1" || return 1
		elif command -v wget >/dev/null 2>&1; then
			wget -q --https-only -O "$tmp/$1" "$base/$1" || return 1
		else
			die "neither curl nor wget is installed"
		fi
		;;
	esac
}

# sha256 FILE: the file's sha256 in hex.
sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d' ' -f1
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$1" | sed 's/^.*= *//'
	else
		die "no sha256 tool (sha256sum, shasum or openssl): refusing to install unchecked"
	fi
}

main() {
	tool="${CAIRN_TOOL:-cairn}"
	for a in "$@"; do
		case "$a" in
		--desk) tool=cairn-desk ;;
		*) die "unknown argument: $a (--desk installs cairn-desk)" ;;
		esac
	done
	case "$tool" in
	cairn | cairn-desk) ;;
	*) die "CAIRN_TOOL is $tool: cairn or cairn-desk" ;;
	esac

	os=$(uname -s)
	case "$os" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	MINGW* | MSYS* | CYGWIN*)
		[ "$tool" = cairn-desk ] || die "no release for $os (linux and darwin only; on Windows use WSL2, or cairn-desk)"
		die "on Windows install cairn-desk with install.ps1 in PowerShell: irm https://raw.githubusercontent.com/$repo/main/install.ps1 | iex"
		;;
	*) die "no release for $os (linux and darwin only; on Windows use WSL2)" ;;
	esac
	arch=$(uname -m)
	case "$arch" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "no release for the $arch CPU (amd64 and arm64 only)" ;;
	esac

	version="${CAIRN_VERSION:-latest}"
	if [ -n "${CAIRN_RELEASE_URL:-}" ]; then
		base="$CAIRN_RELEASE_URL"
	elif [ "$version" = latest ]; then
		base="https://github.com/$repo/releases/latest/download"
	else
		case "$version" in v*) ;; *) version="v$version" ;; esac
		base="https://github.com/$repo/releases/download/$version"
	fi
	asset="${tool}_${os}_${arch}.tar.gz"
	dir="${CAIRN_INSTALL_DIR:-${HOME:?HOME is not set}/.local/bin}"

	tmp=$(mktemp -d 2>/dev/null || mktemp -d -t cairn-install)
	new=""
	trap 'rm -rf "$tmp"; [ -z "$new" ] || rm -f "$new"' EXIT
	trap 'exit 130' INT TERM


	say "downloading $asset ($version) from $base"
	fetch checksums.txt || die "cannot download checksums.txt from $base"
	fetch "$asset" || die "cannot download $asset from $base"

	if [ -z "${CAIRN_NO_COSIGN:-}" ] && command -v cosign >/dev/null 2>&1; then
		fetch checksums.txt.sig && fetch checksums.txt.pem ||
			die "cosign is installed but the release has no signature for checksums.txt (CAIRN_NO_COSIGN=1 skips the check)"
		cosign verify-blob \
			--certificate "$tmp/checksums.txt.pem" --signature "$tmp/checksums.txt.sig" \
			--certificate-identity-regexp "^https://github\\.com/$repo/\\.github/workflows/release\\.yml@refs/tags/v" \
			--certificate-oidc-issuer https://token.actions.githubusercontent.com \
			"$tmp/checksums.txt" >/dev/null 2>&1 || die "the signature of checksums.txt does not verify: not installing"
		say "signature of checksums.txt verified (cosign)"
	fi

	want=$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/checksums.txt")
	[ -n "$want" ] || die "checksums.txt lists no $asset"
	got=$(sha256 "$tmp/$asset")
	[ "$got" = "$want" ] || die "checksum mismatch for $asset (want $want, got $got): not installing"
	say "sha256 verified"

	mkdir "$tmp/x"
	tar -xzf "$tmp/$asset" -C "$tmp/x" "$tool" || die "$asset holds no $tool binary"

	if ! mkdir -p "$dir" 2>/dev/null || [ ! -w "$dir" ]; then
		die "cannot write to $dir; pick a directory of yours with CAIRN_INSTALL_DIR=... (this script never uses sudo)"
	fi
	new="$dir/.$tool.new.$$"
	cp "$tmp/x/$tool" "$new"
	chmod 755 "$new"
	mv -f "$new" "$dir/$tool"
	new=""
	say "installed $("$dir/$tool" --version 2>/dev/null || echo "$tool") to $dir/$tool"

	case ":${PATH:-}:" in
	*":$dir:"*) ;;
	*) say "$dir is not on your PATH; add it: export PATH=\"$dir:\$PATH\"" ;;
	esac
	if [ "$tool" = cairn-desk ]; then
		say "run: cairn-desk (claude and codex must be on your PATH)"
	else
		say "run: cairn"
	fi
}

main "$@"
