// Package backup resolves backup targets and builds the restic and rsync
// commands that the backup jobs run. Commands are argv slices, never shell
// strings, and the repository password never appears in argv or in an
// environment value: restic reads it through RESTIC_PASSWORD_COMMAND or
// RESTIC_PASSWORD_FILE.
package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Scheme is the url scheme of a backup target.
type Scheme string

// The supported target schemes.
const (
	SchemePath   Scheme = "path"
	SchemeSFTP   Scheme = "sftp"
	SchemeREST   Scheme = "rest"
	SchemeS3     Scheme = "s3"
	SchemeRclone Scheme = "rclone"
)

// Target is a normalised backup target with its expanded destination and
// absolute roots. Roots that do not exist are kept; the job drops them.
type Target struct {
	config.BackupTarget
	Scheme Scheme
	// Dest is the directory for path:, user@host:/path for sftp:, and the
	// full url otherwise.
	Dest  string
	Roots []string
}

// Snapshot reports a restic target.
func (t Target) Snapshot() bool { return t.Kind != "mirror" }

// Repository is the value of RESTIC_REPOSITORY.
func (t Target) Repository() string {
	if t.Scheme == SchemeSFTP {
		return "sftp:" + t.Dest
	}
	return t.Dest
}

// Resolve normalises t with the defaults from b, expands $USER and a leading
// ~/ in the url and roots, and fills the default root set when no roots are
// configured. Errors name the target, never the url.
func Resolve(t config.BackupTarget, b config.Backup, home, user string, projectRoots []string) (Target, error) {
	t = t.Normalized(b)
	if msg := config.CheckBackupURL(t.Kind, t.URL); msg != "" {
		return Target{}, fmt.Errorf("backup target %s: %s", t.Name, msg)
	}
	scheme, rest, _ := strings.Cut(t.URL, ":")
	rest = strings.ReplaceAll(rest, "$USER", user)
	out := Target{BackupTarget: t, Scheme: Scheme(scheme)}
	switch out.Scheme {
	case SchemePath:
		p := expandHome(rest, home)
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
			return Target{}, fmt.Errorf("backup target %s: path: needs an absolute clean directory", t.Name)
		}
		out.Dest = p
	case SchemeSFTP:
		host, dir, ok := strings.Cut(rest, ":")
		h := host[strings.LastIndex(host, "@")+1:]
		if !ok || h == "" || dir == "" || strings.HasPrefix(host, "-") || strings.HasPrefix(h, "-") {
			return Target{}, fmt.Errorf("backup target %s: sftp: needs user@host:/path", t.Name)
		}
		out.Dest = rest
	default:
		out.Dest = scheme + ":" + rest
	}
	roots := t.Roots
	if len(roots) == 0 {
		roots = defaultRoots(home, projectRoots)
	}
	seen := map[string]bool{}
	for _, r := range roots {
		p := expandHome(strings.ReplaceAll(r, "$USER", user), home)
		if !filepath.IsAbs(p) {
			return Target{}, fmt.Errorf("backup target %s: root %q is not absolute", t.Name, r)
		}
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			out.Roots = append(out.Roots, p)
		}
	}
	return out, nil
}

// defaultRoots is the §7 default set: project roots, $XDG_CONFIG_HOME,
// $XDG_STATE_HOME/nvim, AI tool histories and cairn's own state.
func defaultRoots(home string, projectRoots []string) []string {
	env := func(k, def string) string {
		if v := os.Getenv(k); filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(home, def)
	}
	state := env("XDG_STATE_HOME", ".local/state")
	out := append([]string(nil), projectRoots...)
	return append(out,
		env("XDG_CONFIG_HOME", ".config"),
		filepath.Join(state, "nvim"),
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".gemini"),
		filepath.Join(state, "cairn"),
	)
}

func expandHome(p, home string) string {
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	}
	return p
}

// Tools holds the absolute paths of the external tools; "" means missing.
type Tools struct{ Restic, Rsync, SSH, SecretTool, Gdbus string }

// DetectTools looks up every tool with lookPath (exec.LookPath in production).
func DetectTools(lookPath func(string) (string, error)) Tools {
	find := func(n string) string {
		p, err := lookPath(n)
		if err != nil {
			return ""
		}
		return p
	}
	return Tools{
		Restic:     find("restic"),
		Rsync:      find("rsync"),
		SSH:        find("ssh"),
		SecretTool: find("secret-tool"),
		Gdbus:      find("gdbus"),
	}
}

// Missing lists the tools tg needs that are not installed. Only restic
// targets read a password, so only they need secret-tool.
func (t Tools) Missing(tg Target) []string {
	var out []string
	if tg.Snapshot() {
		if t.Restic == "" {
			out = append(out, "restic")
		}
		if tg.Scheme == SchemeSFTP && t.SSH == "" {
			out = append(out, "ssh")
		}
		if !tg.Headless && t.SecretTool == "" {
			out = append(out, "secret-tool")
		}
		return out
	}
	if t.Rsync == "" {
		out = append(out, "rsync")
	}
	if tg.Scheme == SchemeSFTP && t.SSH == "" {
		out = append(out, "ssh")
	}
	return out
}

// PasswordSource tells restic where to read the repository password: a
// command (keyring) or a file (headless). It never holds the password.
type PasswordSource struct {
	Command []string
	File    string
}

// env is the restic environment addition for the source.
func (p PasswordSource) env() string {
	if p.File != "" {
		return "RESTIC_PASSWORD_FILE=" + p.File
	}
	return "RESTIC_PASSWORD_COMMAND=" + strings.Join(p.Command, " ")
}

// Password returns the password source of tg. A headless target needs
// <Config>/secrets/backup-<name>: a regular file (not a symlink), mode 0600,
// owned by the user. Other targets look the password up in the keyring
// (the caller checks the lock state first). Nothing here reads the password.
func Password(tg Target, d xdg.Dirs, tools Tools, root fsx.Root) (PasswordSource, error) {
	_ = tools // restic finds secret-tool on PATH; Missing reports its absence.
	if !tg.Headless {
		return PasswordSource{Command: []string{"secret-tool", "lookup", "service", "cairn-backup", "target", tg.Name}}, nil
	}
	p := filepath.Join(d.Config, "secrets", "backup-"+tg.Name)
	real := root.Path(p)
	fi, err := root.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return PasswordSource{}, fmt.Errorf("backup target %s: headless password file %s is missing; create it with mode 0600", tg.Name, real)
	}
	if err != nil {
		return PasswordSource{}, fmt.Errorf("backup target %s: headless password file: %w", tg.Name, err)
	}
	if !fi.Mode().IsRegular() {
		return PasswordSource{}, fmt.Errorf("backup target %s: headless password file %s is not a regular file", tg.Name, real)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return PasswordSource{}, fmt.Errorf("backup target %s: headless password file %s is not owned by you; run chown %d %s", tg.Name, real, os.Getuid(), real)
	}
	if fi.Mode().Perm() != 0o600 {
		return PasswordSource{}, fmt.Errorf("backup target %s: headless password file %s has mode %#o; run chmod 600 %s", tg.Name, real, fi.Mode().Perm(), real)
	}
	return PasswordSource{File: real}, nil
}
