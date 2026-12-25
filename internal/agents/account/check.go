//go:build !windows

package account

// Check lives apart: agents/doctor (its findings) runs tools the Unix
// way, and cairn-desk builds this package for Windows too.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	agentsdoctor "github.com/mrqwer/cairn/v4/internal/agents/doctor"
)

// Check is the doctor of account name in dir (findings of tool
// "<tool>/<name>"): the directory exists, the
// tool is logged in, every shared base entry is linked, no link points
// outside the base dir, and no private entry is a link.
func Check(a adapter.Adapter, home, name, dir string) []agentsdoctor.Finding {
	f := func(check, level, detail string) agentsdoctor.Finding {
		return agentsdoctor.Finding{Tool: a.Name + "/" + name, Check: check, Level: level, Detail: detail}
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return []agentsdoctor.Finding{f("account-dir", agentsdoctor.LevelWarn,
			dir+" is missing; it is made on the next launch (then log in: cairn account login "+a.Name+" "+name+")")}
	}
	out := []agentsdoctor.Finding{f("account-dir", agentsdoctor.LevelOK, dir)}
	if LoggedIn(a, dir) {
		out = append(out, f("account-login", agentsdoctor.LevelOK, "logged in"))
	} else {
		out = append(out, f("account-login", agentsdoctor.LevelWarn, "not logged in: cairn account login "+a.Name+" "+name))
	}
	base := Base(a, home)
	names, err := sharedNames(a, base)
	if err != nil {
		return append(out, f("account-links", agentsdoctor.LevelWarn, err.Error()))
	}
	var missing []string
	for _, n := range names {
		if _, err := os.Lstat(filepath.Join(dir, n)); err != nil {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		out = append(out, f("account-links", agentsdoctor.LevelWarn, "not linked: "+strings.Join(missing, ", ")+
			" (cairn account ls links them; so does the next launch)"))
	} else {
		out = append(out, f("account-links", agentsdoctor.LevelOK, fmt.Sprintf("%d entries of %s linked", len(names), base)))
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return append(out, f("account-outside", agentsdoctor.LevelWarn, err.Error()))
	}
	var outside, privLinks []string
	for _, e := range ents {
		if e.Type()&fs.ModeSymlink == 0 {
			continue
		}
		if a.Account.IsPrivate(e.Name()) {
			privLinks = append(privLinks, e.Name())
			continue
		}
		t, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(dir, t)
		}
		if r, err := filepath.Rel(base, filepath.Clean(t)); err != nil || r == "." || r == ".." || strings.HasPrefix(r, "../") {
			outside = append(outside, e.Name()+" -> "+t)
		}
	}
	if own := ownEntries(a, ents); len(own) > 0 {
		out = append(out, f("account-shadow", agentsdoctor.LevelWarn, "real entries, not links into "+base+" (not shared; accounts rm refuses while they are there): "+strings.Join(own, ", ")))
	}
	if len(outside) > 0 {
		out = append(out, f("account-outside", agentsdoctor.LevelWarn, "links outside "+base+": "+strings.Join(outside, ", ")))
	}
	if len(privLinks) > 0 {
		out = append(out, f("account-private", agentsdoctor.LevelWarn, "private entries are links (the login may be shared): "+strings.Join(privLinks, ", ")))
	}
	return out
}
