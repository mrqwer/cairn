package plan

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

var unitName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_.\-]*\.(service|timer|path|socket|target|mount)$`)

// cleanAbs returns the cleaned form of an absolute path without ".." parts.
func cleanAbs(p string) (string, bool) {
	if !strings.HasPrefix(p, "/") {
		return "", false
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return "", false
	}
	return path.Clean(p), true
}

func userUnit(u string) bool { return unitName.MatchString(u) && strings.HasPrefix(u, "cairn-") }

func enableVerb(v string) bool { return v == "enable" || v == "disable" }

func userCommand(cmd []string) bool {
	switch {
	case slices.Equal(cmd, []string{"systemctl", "--user", "daemon-reload"}):
		return true
	case len(cmd) == 4 && cmd[0] == "systemctl" && cmd[1] == "--user" && (enableVerb(cmd[2]) || cmd[2] == "reenable" || cmd[2] == "restart"):
		return userUnit(cmd[3])
	}
	return false
}

// CheckUserAction validates one action for execution as the invoking user.
func CheckUserAction(a Action) error {
	switch a.Kind {
	case WriteFile, RemoveFile, MakeDir:
		if _, ok := cleanAbs(a.Path); !ok {
			return fmt.Errorf("%s %q: path must be absolute with no .. components", a.Kind, a.Path)
		}
		if _, err := fileMode(a.Mode, 0); err != nil {
			return fmt.Errorf("%s %q: %w", a.Kind, a.Path, err)
		}
	case EnableUnit, DisableUnit:
		if !a.UserUnit || !userUnit(a.Unit) {
			return fmt.Errorf("%s %q: only cairn-* user units are allowed", a.Kind, a.Unit)
		}
	case RunCommand:
		if !userCommand(a.Cmd) {
			return fmt.Errorf("RunCommand %q: command not allowed", a.Cmd)
		}
	default:
		return fmt.Errorf("%s: unknown action kind", a.Kind)
	}
	return nil
}

// unsafeSelfChars may not appear in the cairn binary path: it is embedded in
// unit files (where % is a specifier and whitespace splits arguments) and in
// shell and pacman hook lines.
const unsafeSelfChars = " \t\n\r\v\f%\"'\\$`;"

// CheckSelfPath rejects binary paths that cannot be embedded safely.
func CheckSelfPath(p string) error {
	if i := strings.IndexAny(p, unsafeSelfChars); i >= 0 {
		return fmt.Errorf("cairn binary path %q contains %q, which cannot be used in unit files and hooks; "+
			"install cairn to a path without whitespace, %%, quotes, backslash, $, backtick or ;", p, p[i])
	}
	return nil
}
