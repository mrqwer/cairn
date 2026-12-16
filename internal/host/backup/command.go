package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Cmd is one external command. Env holds additions to the inherited
// environment only, as KEY=value.
type Cmd struct{ Argv, Env []string }

// credentialExcludes are never backed up and cannot be removed.
var credentialExcludes = []string{
	"auth.json", ".credentials.json", "oauth_creds.json", "credentials.json",
	"*.key", "*.pem", "*.p12", "id_rsa", "id_ecdsa", "id_ed25519",
	".netrc", ".git-credentials", ".pgpass",
}

// moreCredentialExcludes follow <Config>/secrets/: key stores and env files.
var moreCredentialExcludes = []string{".ssh", ".gnupg", "keyrings", ".env", ".env.*"}

// regenerableExcludes are the §7 default excludes.
var regenerableExcludes = []string{"node_modules", "target", ".venv", "dist", "build", "__pycache__", ".cache"}

// Excludes is the exclude list of every target: credentials first, then the
// regenerable directories, then b.Excludes. User patterns starting with "!"
// are dropped, so no negation can re-include a credential.
// ExcludeSet is the exclude list of every target. Credentials are matched
// case-insensitively and always come first; Other holds the regenerable
// directories and then the user's excludes.
type ExcludeSet struct{ Credentials, Other []string }

// Excludes builds the set from b. A user exclude is trimmed; one that would
// re-include files (restic "!", rsync "+ " or "!") or spans lines is an error.
func Excludes(b config.Backup, d xdg.Dirs) (ExcludeSet, error) {
	creds := append([]string(nil), credentialExcludes...)
	creds = append(creds, filepath.Join(d.Config, "secrets")+"/")
	creds = append(creds, moreCredentialExcludes...)
	other := append([]string(nil), regenerableExcludes...)
	for _, e := range b.Excludes {
		t := strings.TrimSpace(e)
		switch {
		case t == "":
			continue
		case strings.ContainsAny(t, "\r\n"):
			return ExcludeSet{}, fmt.Errorf("backup exclude %q spans lines", e)
		case strings.HasPrefix(t, "!") || strings.HasPrefix(t, "+"):
			return ExcludeSet{}, fmt.Errorf("backup exclude %q would re-include files; excludes can only exclude", e)
		}
		out := strings.TrimSpace(strings.TrimPrefix(t, "- "))
		other = append(other, out)
	}
	return ExcludeSet{Credentials: creds, Other: other}, nil
}

// clean drops entries that would span lines in an exclude file.
func clean(in []string) []string {
	var out []string
	for _, p := range in {
		if p != "" && !strings.ContainsAny(p, "\r\n") {
			out = append(out, p)
		}
	}
	return out
}

// Restic returns the --exclude-file lines (Other plus extra, e.g. the
// gitignore paths, all absolute as restic matches them) and the
// --iexclude-file lines (the credentials, matched case-insensitively).
func (s ExcludeSet) Restic(extra []string) (exclude, iexclude []string) {
	exclude = append(clean(s.Other), clean(extra)...)
	return exclude, append([]string(nil), s.Credentials...)
}

// Rsync returns the --exclude-from lines for a mirror sent with --relative
// from <home>/./: absolute paths under home become patterns anchored at the
// transfer root ("/<rel>"); paths elsewhere are already anchored (sent as
// /./<abs>). rsync has no case-insensitive match, so every letter of a
// credential pattern becomes a [xX] class.
func (s ExcludeSet) Rsync(home string, extra []string) []string {
	var out []string
	for _, p := range s.Credentials {
		out = append(out, foldCase(rsyncAnchor(home, p)))
	}
	for _, p := range append(clean(s.Other), clean(extra)...) {
		out = append(out, rsyncAnchor(home, p))
	}
	return out
}

func rsyncAnchor(home, p string) string {
	home = filepath.Clean(home)
	if rel, ok := strings.CutPrefix(p, home+"/"); ok && rel != "" {
		return "/" + rel
	}
	return p
}

func foldCase(p string) string {
	var b strings.Builder
	for _, r := range p {
		lo, up := unicode.ToLower(r), unicode.ToUpper(r)
		if lo != up {
			b.WriteString("[" + string(lo) + string(up) + "]")
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func restic(tg Target, pw PasswordSource, args ...string) Cmd {
	return Cmd{
		Argv: append([]string{"restic"}, args...),
		Env:  []string{"RESTIC_REPOSITORY=" + tg.Repository(), pw.env()},
	}
}

// ResticInit creates the repository.
func ResticInit(tg Target, pw PasswordSource) Cmd { return restic(tg, pw, "init") }

// ResticBackup backs up tg.Roots; the caller drops roots that do not exist.
func ResticBackup(tg Target, pw PasswordSource, excludeFile, iexcludeFile string) Cmd {
	args := []string{"backup", "--one-file-system", "--exclude-file", excludeFile}
	if iexcludeFile != "" {
		args = append(args, "--iexclude-file", iexcludeFile)
	}
	args = append(args, "--tag", "cairn", "--json", "--")
	return restic(tg, pw, append(args, tg.Roots...)...)
}

// ResticForget applies the retention k to cairn's snapshots.
func ResticForget(tg Target, pw PasswordSource, k config.Keep, prune bool) Cmd {
	args := []string{"forget", "--tag", "cairn",
		"--keep-hourly", strconv.Itoa(k.Hourly),
		"--keep-daily", strconv.Itoa(k.Daily),
		"--keep-weekly", strconv.Itoa(k.Weekly),
		"--keep-monthly", strconv.Itoa(k.Monthly)}
	if prune {
		args = append(args, "--prune")
	}
	return restic(tg, pw, args...)
}

// ResticCheck reads a 5% sample of the pack data.
func ResticCheck(tg Target, pw PasswordSource) Cmd {
	return restic(tg, pw, "check", "--read-data-subset=5%")
}

// ResticLs lists the files of snapshot as JSON.
func ResticLs(tg Target, pw PasswordSource, snapshot string) Cmd {
	return restic(tg, pw, "ls", "--json", "--", snapshot)
}

// ResticLsLatest lists, as JSON, the files of the latest cairn snapshot
// made on host, so a repository shared with another machine never
// answers with that machine's snapshot.
func ResticLsLatest(tg Target, pw PasswordSource, host string) Cmd {
	return restic(tg, pw, "ls", "--json", "--host", host, "--tag", "cairn", "--", "latest")
}

// ResticRestore restores includes (all when empty) of snapshot into target.
func ResticRestore(tg Target, pw PasswordSource, snapshot, target string, includes []string) Cmd {
	args := []string{"restore", "--target", target}
	for _, in := range includes {
		args = append(args, "--include", in)
	}
	return restic(tg, pw, append(args, "--", snapshot)...)
}

// ResticStats reports the repository's raw data size.
func ResticStats(tg Target, pw PasswordSource) Cmd {
	return restic(tg, pw, "stats", "--mode", "raw-data", "--json")
}

// ResticSnapshots lists the snapshots; `cairn host backup test` uses it to
// prove the repository opens with the password.
func ResticSnapshots(tg Target, pw PasswordSource) Cmd {
	return restic(tg, pw, "snapshots", "--json")
}

const sshCommand = "ssh -o BatchMode=yes -o ConnectTimeout=10"

func rsyncDest(tg Target) string { return strings.TrimSuffix(tg.Dest, "/") + "/" }

// relSource spells root for rsync --relative: under home as <home>/./<rel>,
// elsewhere as /./<abs>, so the destination keeps paths relative to home.
func relSource(home, root string) string {
	home = filepath.Clean(home)
	if root == home {
		return home + "/./"
	}
	if rel, ok := strings.CutPrefix(root, home+"/"); ok {
		return home + "/./" + rel
	}
	return "/." + root
}

// RsyncMirror copies tg.Roots to the mirror, relative to home.
func RsyncMirror(tg Target, home, excludeFile string) Cmd {
	argv := []string{"rsync", "-a", "--relative", "--partial", "--exclude-from=" + excludeFile}
	if tg.Delete {
		argv = append(argv, "--delete")
	}
	if tg.Scheme == SchemeSFTP {
		argv = append(argv, "-e", sshCommand)
	}
	argv = append(argv, "--")
	for _, r := range tg.Roots {
		argv = append(argv, relSource(home, r))
	}
	return Cmd{Argv: append(argv, rsyncDest(tg))}
}

// RsyncProbe lists the mirror's top directory without copying anything.
func RsyncProbe(tg Target) Cmd {
	argv := []string{"rsync", "--dry-run", "--list-only"}
	if tg.Scheme == SchemeSFTP {
		argv = append(argv, "-e", sshCommand)
	}
	return Cmd{Argv: append(argv, "--", rsyncDest(tg))}
}

// RsyncCompare lists, without copying, the files of listFile (relative to
// home) whose checksum differs on the mirror.
func RsyncCompare(tg Target, home, listFile string) Cmd {
	argv := []string{"rsync", "-a", "--dry-run", "--checksum", "--itemize-changes", "--files-from=" + listFile}
	if tg.Scheme == SchemeSFTP {
		argv = append(argv, "-e", sshCommand)
	}
	return Cmd{Argv: append(argv, "--", strings.TrimSuffix(filepath.Clean(home), "/")+"/", rsyncDest(tg))}
}

// GitIgnoreExcludes returns the absolute paths git ignores in every
// repository that is a root or directly under one. Missing roots are
// skipped; a failing repository is reported and the others still count.
func GitIgnoreExcludes(ctx context.Context, r execx.Runner, roots []string) ([]string, error) {
	var out []string
	var errs []error
	isRepo := func(dir string) bool {
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		return err == nil
	}
	for _, root := range roots {
		ents, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		repos := []string{}
		if isRepo(root) {
			repos = append(repos, root)
		}
		for _, e := range ents {
			if e.IsDir() && isRepo(filepath.Join(root, e.Name())) {
				repos = append(repos, filepath.Join(root, e.Name()))
			}
		}
		for _, repo := range repos {
			b, err := r.Run(ctx, "git", "-C", repo, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
			if err != nil {
				errs = append(errs, fmt.Errorf("git ignore list of %s: %w", repo, err))
				continue
			}
			for p := range bytes.SplitSeq(b, []byte{0}) {
				if len(p) == 0 {
					continue
				}
				out = append(out, filepath.Join(repo, strings.TrimSuffix(string(p), "/")))
			}
		}
	}
	return out, errors.Join(errs...)
}
