package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/account"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// The upgrade stamp (stampFile, in the state dir, written once): whether
// the home had cairn state before (v2) or was fresh, and on a fresh home
// the tmux server chosen outside tmux. The file keeps the name it had
// when it also decided the optional modules (removed in v4).
const (
	BaselineV2    = "v2"
	BaselineFresh = "fresh"
	BaselineFile  = "modules-baseline.json"
)

// stampBaseline writes the upgrade stamp (BaselineFile) once; root
// PersistentPreRunE runs it before any command writes. A seam: tests that
// run with the real environment must not write there.
var stampBaseline = writeBaseline

// writeBaseline creates the stamp when it is missing: "v2" when cairn state
// from before the stamp existed (history, a project file, the accounts
// registry), else "fresh". It is created exclusively and atomically, so a
// race or a crash leaves no stamp or a whole one; any error is ignored
// (the next run tries again, and baseline reads the same signals).
//
// A stamp that cannot be read (EACCES, a directory) is never touched:
// baseline resolves without it and doctor names it. One that reads but
// does not parse is recovered (baseline: salvaged value, else the home's
// evidence, which resolves toward v2) and rewritten; its bytes are kept
// first under a name of their own (damagedStampPrefix), never overwritten.
func writeBaseline() {
	dirs, err := stateDirs()
	if err != nil {
		return
	}
	p := filepath.Join(dirs.State, BaselineFile)
	st, raw, kind := loadStamp(p)
	switch kind {
	case stampOK, stampUnreadable:
		return
	case stampMissing:
		// A fresh home also records its tmux server now, while nothing
		// shows earlier use (firstRunSocket): a project added next does
		// not move it.
		st := stampFile{From: baseline(dirs)}
		if st.From == BaselineFresh {
			st.Socket = freshSocket(st, dirs)
		}
		b, _ := json.Marshal(st)
		if err := os.MkdirAll(dirs.State, 0o700); err != nil {
			return
		}
		_ = wsRoot.CreateExclusiveBeneath(dirs.State, BaselineFile, append(b, '\n'), 0o600)
	case stampDamaged:
		if keepDamagedStamp(p, raw) != nil {
			return // never rewrite what could not be kept
		}
		salvaged := st.From != ""
		if !salvaged {
			st.From = inferBaseline(dirs)
		}
		if st.From == BaselineFresh && st.Socket == "" {
			// A stamp whose bytes still say fresh keeps cairn's server
			// while nothing else shows earlier use (the copy just kept
			// is not use; an earlier damaged copy is). An inferred one
			// keeps the default server: freshSocket sees the kept copy as
			// earlier use.
			if salvaged && len(damagedStamps(dirs)) == 1 && !usedBeforeBesidesStamps(dirs) && !hostState(dirs) {
				st.Socket = stampSocketCairn
			} else {
				st.Socket = freshSocket(st, dirs)
			}
		}
		b, _ := json.Marshal(st)
		_ = wsRoot.WriteAtomic(p, append(b, '\n'), 0o600)
	}
}

// How the stamp read.
type stampKind int

const (
	stampMissing stampKind = iota
	stampOK
	stampUnreadable // a read error: EACCES, EISDIR, EIO
	stampDamaged    // read, but not a valid stamp
)

var (
	stampFromRe   = regexp.MustCompile(`"from"\s*:\s*"(v2|fresh)"`)
	stampSocketRe = regexp.MustCompile(`"socket"\s*:\s*"(default|cairn)"`)
)

// loadStamp reads the stamp at p. A damaged one comes back with what its
// bytes still say (salvaged from and socket, each "" when unreadable).
func loadStamp(p string) (stampFile, []byte, stampKind) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return stampFile{}, nil, stampMissing
	}
	if err != nil {
		return stampFile{}, nil, stampUnreadable
	}
	var v stampFile
	if json.Unmarshal(b, &v) == nil && (v.From == BaselineV2 || v.From == BaselineFresh) {
		return v, b, stampOK
	}
	v = stampFile{}
	if m := stampFromRe.FindSubmatch(b); m != nil {
		v.From = string(m[1])
	}
	if m := stampSocketRe.FindSubmatch(b); m != nil {
		v.Socket = string(m[1])
	}
	return v, b, stampDamaged
}

// damagedStampPrefix starts the name of each kept damaged stamp:
// modules-baseline.json.damaged-<time>[-n].
const damagedStampPrefix = BaselineFile + ".damaged-"

// keepDamagedStamp writes raw to a new file beside p (exclusive create:
// an earlier copy, or another process's, is never overwritten).
func keepDamagedStamp(p string, raw []byte) error {
	base := p[:len(p)-len(BaselineFile)] + damagedStampPrefix + time.Now().UTC().Format("20060102T150405.000000000")
	for i := 0; i < 100; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := f.Write(raw); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	}
	return errors.New("no free name for the damaged stamp")
}

// damagedStamps lists the kept damaged stamps of dirs.
func damagedStamps(dirs xdg.Dirs) []string {
	ms, _ := filepath.Glob(filepath.Join(dirs.State, damagedStampPrefix+"*"))
	return ms
}

// inferBaseline is the home's origin when the stamp cannot say: v2 when
// any sign of an earlier cairn exists — history, a project file, the
// accounts registry (earlierState), cairn.toml, or a cairn-up, cairn-tmux
// or cairn-web user unit; fresh only when none does. (A declared project's
// session on the default server needs a project file, which already says
// v2.) Wrongly fresh would move the owner's sessions to cairn's own tmux
// server: unknown resolves toward v2.
func inferBaseline(dirs xdg.Dirs) string {
	if earlierState(dirs) == BaselineV2 || wsRoot.Exists(filepath.Join(dirs.Config, "cairn.toml")) {
		return BaselineV2
	}
	for _, u := range []string{"cairn-up", "cairn-tmux", "cairn-web"} {
		if ms, _ := filepath.Glob(filepath.Join(workspace.UserUnitDir(dirs), u+"*")); len(ms) > 0 {
			return BaselineV2
		}
	}
	return BaselineFresh
}

// earlierState is the baseline the current files imply.
func earlierState(dirs xdg.Dirs) string {
	projects, _ := filepath.Glob(filepath.Join(dirs.Config, "projects", "*.toml"))
	if len(projects) > 0 || wsRoot.Exists(filepath.Join(dirs.State, "history.jsonl")) ||
		wsRoot.Exists(account.RegistryPath(dirs)) {
		return BaselineV2
	}
	return BaselineFresh
}

// baseline is the stamp's value. Missing, it is what the files imply
// (earlierState) — unless a damaged copy shows it was there, then the
// home's evidence; unreadable, or damaged with nothing salvageable, the
// home's evidence too (inferBaseline: never fresh while cairn's config or
// projects exist).
func baseline(dirs xdg.Dirs) string {
	st, _, kind := loadStamp(filepath.Join(dirs.State, BaselineFile))
	switch {
	case kind == stampOK || kind == stampDamaged && st.From != "":
		return st.From
	case kind == stampMissing && len(damagedStamps(dirs)) == 0:
		return earlierState(dirs)
	}
	return inferBaseline(dirs)
}

// cairnSocket is the tmux server cairn uses outside tmux on a home that
// did not ask for the default one (spec v3 §9.2): tmux -L cairn.
const cairnSocket = "cairn"

// outsideTmuxSocket is the tmux server of a command run outside tmux with
// no --socket or $CAIRN_TMUX_SOCKET (a seam). cairn never starts sessions
// on the default server unasked, so a fresh home gets socket cairn; a
// home upgraded from v2 (its sessions and cairn-up.service live on the
// default server) or one that used the host module of v3 (its tmux
// service starts the default server) keeps "" as before.
var outsideTmuxSocket = firstRunSocket

// Values of the stamp's socket field: the decision, once made, holds.
const (
	stampSocketDefault = "default"
	stampSocketCairn   = cairnSocket
)

// firstRunSocket decides once per home: a v2 home is never asked (it keeps
// the default server and its stamp is left as it is); a fresh one records
// the choice in the stamp the first time.
func firstRunSocket() string {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return ""
	}
	st := readStamp(dirs)
	if st.From == BaselineV2 || st.From == "" && earlierState(dirs) == BaselineV2 {
		return ""
	}
	switch st.Socket {
	case stampSocketDefault:
		return ""
	case stampSocketCairn:
		return cairnSocket
	}
	choice := freshSocket(st, dirs)
	if st.From != "" { // only a written stamp is updated (never created here)
		st.Socket = choice
		if b, err := json.Marshal(st); err == nil {
			_ = wsRoot.WriteAtomic(filepath.Join(dirs.State, BaselineFile), append(b, '\n'), 0o600)
		}
	}
	if choice == stampSocketDefault {
		return ""
	}
	return cairnSocket
}

// freshSocket is the server a home without a recorded one gets: cairn's
// own only on a home never used before. A stamp that says fresh beside a
// damaged one, or over earlier state, may be a rewrite: the owner's
// sessions stay on the default server (as on a home of the host module).
func freshSocket(st stampFile, dirs xdg.Dirs) string {
	if st.From != BaselineFresh || usedBefore(dirs) || hostState(dirs) {
		return stampSocketDefault
	}
	return stampSocketCairn
}

// usedBefore reports any sign of an earlier cairn on this home: a damaged
// stamp kept aside, projects (or a config dir it cannot read), history, accounts, conversation records, or
// cairn's systemd units.
func usedBefore(dirs xdg.Dirs) bool {
	return len(damagedStamps(dirs)) > 0 || usedBeforeBesidesStamps(dirs)
}

// usedBeforeBesidesStamps is usedBefore without the damaged stamps kept
// aside.
func usedBeforeBesidesStamps(dirs xdg.Dirs) bool {
	units, _ := filepath.Glob(filepath.Join(workspace.UserUnitDir(dirs), "cairn-*"))
	// A config or projects dir that cannot be read (permission, I/O) may
	// hold projects: it counts as used (Glob would hide the error).
	for _, d := range []string{dirs.Config, filepath.Join(dirs.Config, "projects")} {
		if _, err := os.ReadDir(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return earlierState(dirs) == BaselineV2 || len(units) > 0 ||
		wsRoot.Exists(filepath.Join(dirs.State, BaselineFile+".damaged")) ||
		wsRoot.Exists(filepath.Join(dirs.State, "agents", "conversations.jsonl"))
}

// hostState reports state the host module of v3 left (removed in v4; its
// files stay where they are): its tmux service started the default server.
func hostState(dirs xdg.Dirs) bool {
	return sysRoot.Exists("/etc/cairn") || sysRoot.Exists("/var/lib/cairn/host") || wsRoot.Exists(filepath.Join(dirs.State, "host"))
}

// stampFile is the upgrade stamp: where the home came from and, on a fresh
// home, the tmux server chosen outside tmux.
type stampFile struct {
	From   string `json:"from"`
	Socket string `json:"socket,omitempty"`
}

// readStamp reads the stamp (zero when missing or broken).
func readStamp(dirs xdg.Dirs) stampFile {
	var v stampFile
	if b, err := os.ReadFile(filepath.Join(dirs.State, BaselineFile)); err == nil {
		_ = json.Unmarshal(b, &v)
	}
	return v
}

// attachHint prints how to attach to socket cairn after a command outside
// tmux put sessions there (§9.2: "tmux -L cairn attach" printed).
func attachHint(w io.Writer, socket string) {
	if socket == cairnSocket && os.Getenv("TMUX") == "" {
		_, _ = fmt.Fprintln(w, "attach with: tmux -L "+cairnSocket+" attach")
	}
}
