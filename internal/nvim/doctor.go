package nvim

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// ID and title of the doctor row.
const (
	ID    = "nvim"
	Title = "Neovim"
)

// MarkerPath is the file the plugin's setup() writes: <State>/nvim/loaded.json.
func MarkerPath(d xdg.Dirs) string { return filepath.Join(d.State, "nvim", "loaded.json") }

// Marker is what setup() recorded: the Neovim version, the plugin's
// runtime dir and the cairn binary Neovim resolved ("" when not found).
type Marker struct {
	Nvim   string `json:"nvim"`
	Plugin string `json:"plugin"`
	Cairn  string `json:"cairn"`
}

const maxMarker = 64 << 10

// readMarker returns the marker and its time; ok is false when there is
// none, it is unreadable, or the plugin dir it names is gone.
func readMarker(p string) (Marker, time.Time, bool) {
	var m Marker
	f, err := os.Open(p)
	if err != nil {
		return m, time.Time{}, false
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return m, time.Time{}, false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxMarker))
	if err != nil || json.Unmarshal(b, &m) != nil || m.Plugin == "" {
		return m, time.Time{}, false
	}
	if _, err := os.Stat(filepath.Join(m.Plugin, "lua", "cairn", "init.lua")); err != nil {
		return m, time.Time{}, false
	}
	return m, fi.ModTime(), true
}

// Check is the doctor row "Neovim". Nil seams use the real ones.
type Check struct {
	Dirs     xdg.Dirs
	LookPath func(string) (string, error)
	// Version returns the output of `<nvim> --version`.
	Version func(ctx context.Context, nvim string) (string, error)
	Now     func() time.Time
}

// RunVersion runs `nvim --version` with a 5 s limit.
func RunVersion(ctx context.Context, nvim string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, nvim, "--version").Output()
	return string(out), err
}

// parseVersion takes "NVIM v0.13.0" from the first line ("" when absent).
func parseVersion(out string) string {
	line, _, _ := strings.Cut(out, "\n")
	v, ok := strings.CutPrefix(strings.TrimSpace(line), "NVIM v")
	if !ok {
		return ""
	}
	return v
}

// olderThan010 reports a version below 0.10 (vim.system appeared there).
func olderThan010(v string) bool {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return major == 0 && minor < 10
}

func (Check) ID() string    { return ID }
func (Check) Title() string { return Title }

func (c Check) Run(ctx context.Context) doctor.Result {
	look, version, now := c.LookPath, c.Version, c.Now
	if look == nil {
		look = exec.LookPath
	}
	if version == nil {
		version = RunVersion
	}
	if now == nil {
		now = time.Now
	}
	res := func(st doctor.Status, ev, fix string) doctor.Result {
		return doctor.Result{ID: ID, Title: Title, Status: st, Evidence: ev, Fix: fix}
	}
	nvim, err := look("nvim")
	if err != nil {
		return res(doctor.Skip, "nvim not installed", "")
	}
	out, verErr := version(ctx, nvim)
	ver := parseVersion(out)
	dir := Dir(c.Dirs)
	state := State(dir)
	m, at, loaded := readMarker(MarkerPath(c.Dirs))
	head := "nvim " + ver
	spec := fmt.Sprintf(`{ dir = %s, config = function() require("cairn").setup() end }`, strconv.Quote(dir))
	switch {
	case state == StateMissing && !loaded:
		return res(doctor.Skip, head+" · plugin not installed (optional)", "cairn system nvim install")
	case state == StateOutdated && (!loaded || m.Plugin == dir):
		return res(doctor.Warn, head+" · plugin in "+dir+" is older than this cairn", "cairn system nvim install")
	case verErr != nil || ver == "":
		why := "no version line"
		if verErr != nil {
			why = verErr.Error()
		}
		return res(doctor.Warn, "nvim at "+nvim+": cannot read the version ("+ui.SafeLine(why)+")", "run: nvim --version")
	case olderThan010(ver):
		return res(doctor.Warn, "nvim "+ver+" is older than 0.10 (the plugin needs vim.system)", "upgrade Neovim to 0.10 or newer")
	case !loaded:
		return res(doctor.Warn, head+" · plugin in "+dir+" never loaded by Neovim",
			"add to your Neovim config (lazy.nvim): "+spec)
	}
	self, selfErr := look("cairn")
	switch {
	case m.Cairn == "":
		p := self
		if selfErr != nil {
			p = "/path/to/cairn"
		}
		return res(doctor.Warn, head+" · Neovim cannot find cairn on its PATH",
			fmt.Sprintf(`require("cairn").setup({ cmd = %s })`, strconv.Quote(p)))
	case selfErr != nil:
		return res(doctor.Warn, head+" · cairn is not on PATH (Neovim uses "+ui.SafeLine(m.Cairn)+")",
			"add the directory of the cairn binary to PATH")
	}
	return res(doctor.OK, fmt.Sprintf("%s · plugin %s (loaded %s) · cairn %s", head, ui.SafeLine(m.Plugin),
		view.Ago(now(), at), ui.SafeLine(m.Cairn)), "")
}
