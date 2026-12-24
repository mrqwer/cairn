package fsx

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var (
	// ErrUnsafePath is returned for a relative path that is empty, absolute,
	// or contains ".", "..", empty segments or control characters.
	ErrUnsafePath = errors.New("unsafe path")
	// ErrSymlink is returned when a path component is a symlink; symlinks
	// below a confined base are never followed.
	ErrSymlink = errors.New("symlink, not followed")
	// ErrTooLarge is returned when a file exceeds the caller's size limit.
	ErrTooLarge = errors.New("file too large")
)

const staleTemp = time.Hour

// tempRe matches exactly the names tempName generates.
var tempRe = regexp.MustCompile(`^\..+\.tmp[0-9a-f]{12}$`)

// CleanRel refuses relative paths that could leave their base or hide
// something: empty, absolute, "." or ".." segments, empty segments and
// control characters.
func CleanRel(rel string) error {
	if rel == "" || rel[0] == '/' {
		return fmt.Errorf("%w: %q", ErrUnsafePath, rel)
	}
	for _, c := range []byte(rel) {
		if c < 0x20 || c == 0x7f {
			return fmt.Errorf("%w: %q has a control character", ErrUnsafePath, rel)
		}
	}
	// On Windows a backslash is a separator and ":" names a drive or a stream.
	if runtime.GOOS == "windows" && strings.ContainsAny(rel, `\:`) {
		return fmt.Errorf("%w: %q", ErrUnsafePath, rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: %q", ErrUnsafePath, rel)
		}
	}
	return nil
}

func split(rel string) (dir []string, name string) {
	parts := strings.Split(rel, "/")
	return parts[:len(parts)-1], parts[len(parts)-1]
}

func tempName(name string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "." + name + ".tmp" + hex.EncodeToString(b[:]), nil
}
