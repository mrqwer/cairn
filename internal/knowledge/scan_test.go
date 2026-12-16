package knowledge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/config"
)

func newStore(t *testing.T, ignore ...string) (Store, string) {
	t.Helper()
	d := testDirs(t)
	root := filepath.Join(d.Data, "knowledge")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(d, config.Knowledge{Ignore: ignore, StaleLines: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, s.Root.Resolved
}

func put(t *testing.T, root, rel, body string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func refresh(t *testing.T, s Store) Report {
	t.Helper()
	r, err := s.Refresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func skips(r Report) map[string]string {
	m := map[string]string{}
	for _, s := range r.Skipped {
		m[s.Ref] = s.Reason
	}
	return m
}

func refsOf(s Store) map[string]bool {
	m := map[string]bool{}
	for _, e := range s.Entries() {
		m[e.Ref] = true
	}
	return m
}

func TestNewStorePaths(t *testing.T) {
	s, _ := newStore(t)
	if !strings.HasSuffix(s.LockPath, "state/cairn/knowledge/lock") || !strings.HasSuffix(s.EditDir, "state/cairn/knowledge/edit") ||
		!strings.Contains(s.CacheDir, "cache/cairn/knowledge/"+RootKey(s.Root.Resolved)) {
		t.Fatalf("%+v", s)
	}
	if s.Limits != DefaultLimits || s.LockWait != 30*time.Second || s.StaleLines != 10 || s.Now == nil {
		t.Fatalf("%+v", s)
	}
	if DefaultLimits.MaxNotes != 50000 || DefaultLimits.MaxDepth != 32 || DefaultLimits.MaxNoteBytes != 1<<20 {
		t.Fatalf("%+v", DefaultLimits)
	}
}

func TestWalkSkipsAndReports(t *testing.T) {
	s, root := newStore(t, "private/", "**/*.draft.md")
	put(t, root, "a.md", "# A\nbody\n")
	put(t, root, "sub/b.md", "# B\n")
	put(t, root, "note.sync-conflict-20261201.md", "# Conflict\n")
	put(t, root, "readme.txt", "not a note")
	put(t, root, ".obsidian/x.md", "# no")
	put(t, root, ".git/y.md", "# no")
	put(t, root, "node_modules/z.md", "# no")
	put(t, root, "private/p.md", "# no")
	put(t, root, "sub/c.draft.md", "# no")
	put(t, root, "bin.md", "bin\x00ary\x00\xff\xfe text\n")
	put(t, root, "big.md", strings.Repeat("x", 1<<20+1))
	put(t, root, "exact.md", strings.Repeat("y", 1<<20))
	outside := t.TempDir()
	put(t, outside, "o.md", "# outside")
	if err := os.Symlink(filepath.Join(outside, "o.md"), filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	// Depth is the number of path segments: 32 is the last allowed.
	deep := "d1"
	for i := 2; i <= 31; i++ {
		deep += fmt.Sprintf("/d%d", i)
	}
	put(t, root, deep+"/ok.md", "# 32 segments")
	put(t, root, deep+"/d32/too.md", "# 33 segments")
	put(t, root, deep+"/d32/d33/way.md", "# 34 segments")

	r := refresh(t, s)
	refs := refsOf(s)
	for _, want := range []string{"a.md", "sub/b.md", "note.sync-conflict-20261201.md", "bin.md", "exact.md"} {
		if !refs[want] {
			t.Errorf("%s not indexed: %v", want, refs)
		}
	}
	for _, no := range []string{".obsidian/x.md", ".git/y.md", "node_modules/z.md", "private/p.md", "sub/c.draft.md", "readme.txt", "big.md", "link.md", "linkdir/o.md"} {
		if refs[no] {
			t.Errorf("%s indexed", no)
		}
	}
	sk := skips(r)
	if sk["link.md"] != "symlink, not followed" || sk["linkdir"] != "symlink, not followed" {
		t.Errorf("symlinks: %v", sk)
	}
	if sk["big.md"] != "larger than 1 MiB" {
		t.Errorf("big: %v", sk)
	}
	if refs[deep+"/d32/too.md"] || refs[deep+"/d32/d33/way.md"] || sk[deep+"/d32/too.md"] != "deeper than 32" {
		t.Errorf("deep: %v", sk)
	}
	if !refs[deep+"/ok.md"] {
		t.Errorf("32-segment file not indexed")
	}
	if r.Notes != len(refs) {
		t.Errorf("notes %d vs %d", r.Notes, len(refs))
	}
	if _, bad := sk[".obsidian"]; bad {
		t.Errorf("dot dir reported: %v", sk)
	}
}

func TestWalkNoteLimit(t *testing.T) {
	s, root := newStore(t)
	s.Limits.MaxNotes = 2
	for _, n := range []string{"a", "b", "c", "d"} {
		put(t, root, n+".md", "# "+n)
	}
	r := refresh(t, s)
	if r.Notes != 2 || len(r.Skipped) != 2 || r.Skipped[0].Reason != "over 2 notes" {
		t.Fatalf("%+v", r)
	}
}

func TestRefreshIncremental(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "# A\n")
	p := put(t, root, "b.md", "# B\n")
	put(t, root, "c/d.md", "# D\n")
	r := refresh(t, s)
	if r.Notes != 3 || r.Read != 3 || r.Unchanged != 0 {
		t.Fatalf("first %+v", r)
	}
	r = refresh(t, s)
	if r.Notes != 3 || r.Read != 0 || r.Unchanged != 3 {
		t.Fatalf("second %+v", r)
	}
	// Same size, new mtime.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
	r = refresh(t, s)
	if r.Read != 1 || r.Unchanged != 2 {
		t.Fatalf("touched %+v", r)
	}
	// Same size and mtime, different inode (replace through rename).
	st, _ := os.Stat(p)
	mt := st.ModTime()
	tmp := p + ".new"
	if err := os.WriteFile(tmp, []byte("# X\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(tmp, mt, mt)
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	r = refresh(t, s)
	if r.Read != 1 || r.Unchanged != 2 {
		t.Fatalf("inode %+v", r)
	}
	for _, e := range s.Entries() {
		if e.Ref == "b.md" && e.Summary.Title != "X" {
			t.Fatalf("title %q", e.Summary.Title)
		}
	}
	// Removal drops the entry and its text.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	r = refresh(t, s)
	if r.Notes != 2 || refsOf(s)["b.md"] {
		t.Fatalf("removed %+v", r)
	}
}

func TestRefreshCtimeChangeRereads(t *testing.T) {
	s, root := newStore(t)
	p := put(t, root, "a.md", "# A\n")
	refresh(t, s)
	time.Sleep(20 * time.Millisecond)
	if err := os.Chmod(p, 0o600); err != nil { // changes ctime only
		t.Fatal(err)
	}
	if r := refresh(t, s); r.Read != 1 {
		t.Fatalf("%+v", r)
	}
}

func cacheFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestCacheHoldsRedactedTextOnly(t *testing.T) {
	s, root := newStore(t)
	tok := "ghp_" + strings.Repeat("aB3dE5gH7j", 3) + "abcdef"
	api := "API_KEY=Zx9qLm4Rt7Vw2Yb8Nc5Kd1Hf6"
	put(t, root, "n.md", "---\ntags: [\""+api+"\"]\n---\n# Heading "+tok+"\n\ntoken "+tok+"\n"+api+"\n")
	refresh(t, s)
	files := cacheFiles(t, s.CacheDir)
	if len(files) < 2 {
		t.Fatalf("cache files: %v", files)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), tok) || strings.Contains(string(b), "Zx9qLm4Rt7Vw2Yb8Nc5Kd1Hf6") {
			t.Errorf("%s holds a secret:\n%s", f, b)
		}
	}
	e := s.Entries()[0]
	txt, err := s.Text(e)
	if err != nil || !strings.Contains(txt, "token") {
		t.Fatalf("text %q %v", txt, err)
	}
}

func TestRefreshReRedactsOlderVersion(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "n.md", "# N\n")
	refresh(t, s)
	m := s.loadManifest()
	e := m.Notes["n.md"]
	e.Redactor = "1"
	m.Notes["n.md"] = e
	if err := s.saveManifest(m); err != nil {
		t.Fatal(err)
	}
	if r := refresh(t, s); r.Read != 1 || r.Unchanged != 0 {
		t.Fatalf("%+v", r)
	}
	if r := refresh(t, s); r.Read != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestRefreshBusyUsesLastManifest(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "# A\n")
	put(t, root, "big.md", strings.Repeat("x", 1<<20+1))
	refresh(t, s)
	put(t, root, "b.md", "# B\n")
	release := holdLock(t, s)
	r := refresh(t, s)
	release()
	if !r.Busy || r.Notes != 1 || r.Read != 0 || len(r.Skipped) != 1 {
		t.Fatalf("busy %+v", r)
	}
	if refsOf(s)["b.md"] {
		t.Fatal("manifest changed while busy")
	}
	if r = refresh(t, s); r.Busy || r.Notes != 2 {
		t.Fatalf("after %+v", r)
	}
}

func holdLock(t *testing.T, s Store) func() {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(s.LockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.LockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	return func() { _ = f.Close() }
}

func TestCorruptManifestRebuilt(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "# A\n")
	refresh(t, s)
	if err := os.WriteFile(filepath.Join(s.CacheDir, "manifest.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := refresh(t, s); r.Read != 1 || r.Notes != 1 {
		t.Fatalf("%+v", r)
	}
	if got := s.Entries(); len(got) != 1 {
		t.Fatalf("%v", got)
	}
}

func TestCachePerms0700And0600(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "# A\n")
	refresh(t, s)
	for _, p := range []string{s.CacheDir, filepath.Join(s.CacheDir, "text"), filepath.Dir(s.LockPath)} {
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", p, st, err)
		}
	}
	_ = filepath.WalkDir(s.CacheDir, func(p string, d os.DirEntry, err error) error {
		st, _ := d.Info()
		switch {
		case d.IsDir() && st.Mode().Perm() != 0o700:
			t.Errorf("dir %s %v", p, st.Mode().Perm())
		case !d.IsDir() && st.Mode().Perm() != 0o600:
			t.Errorf("file %s %v", p, st.Mode().Perm())
		}
		return nil
	})
}

func TestOldRootCachesPruned(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "# A\n")
	parent := filepath.Dir(s.CacheDir)
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(parent, name)
		if err := os.MkdirAll(filepath.Join(p, "text"), 0o700); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldDir := mk("aaaaaaaaaaaaaaaa", 31*24*time.Hour)
	newDir := mk("bbbbbbbbbbbbbbbb", 29*24*time.Hour)
	refresh(t, s)
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("31-day cache kept: %v", err)
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Errorf("29-day cache removed: %v", err)
	}
	if _, err := os.Stat(s.CacheDir); err != nil {
		t.Errorf("own cache removed: %v", err)
	}
}

func snapshot(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		st, _ := os.Lstat(p)
		fmt.Fprintf(&b, "%s %v %d %d\n", p, st.Mode(), st.Size(), st.ModTime().UnixNano())
		return nil
	})
	return b.String()
}

func TestNothingWrittenInsideRoot(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "# A\n")
	put(t, root, "sub/b.md", "# B\n")
	before := snapshot(t, root)
	refresh(t, s)
	refresh(t, s)
	if after := snapshot(t, root); after != before {
		t.Fatalf("root changed:\n%s\n---\n%s", before, after)
	}
}

func TestRefreshMissingRootIsEmpty(t *testing.T) {
	s, root := newStore(t)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if r := refresh(t, s); r.Notes != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestRefreshCancelled(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "# A\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Refresh(ctx); err == nil {
		t.Fatal("cancelled context ignored")
	}
}

func TestRefreshRereadsWhenProjectSetChanges(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "api/a.md", "# A\n")
	s.Projects = []Project{{ID: "web"}}
	refresh(t, s)
	if got := s.Entries()[0].Summary.Project; got != "" {
		t.Fatalf("project %q", got)
	}
	if r := refresh(t, s); r.Read != 0 {
		t.Fatalf("same set re-read: %+v", r)
	}
	s.Projects = []Project{{ID: "web"}, {ID: "api"}}
	if r := refresh(t, s); r.Read != 1 {
		t.Fatalf("changed set: %+v", r)
	}
	if got := s.Entries()[0].Summary.Project; got != "api" {
		t.Fatalf("project %q", got)
	}
}

func TestManifestSkipsCappedButReportCounts(t *testing.T) {
	s, root := newStore(t)
	s.Limits.MaxNotes = 1
	n := maxStoredSkips + 50
	for i := 0; i < n+1; i++ {
		put(t, root, fmt.Sprintf("n%05d.md", i), "# x\n")
	}
	r := refresh(t, s)
	if len(r.Skipped) != n {
		t.Fatalf("report skips %d, want %d", len(r.Skipped), n)
	}
	st := s.Skipped()
	if len(st) != maxStoredSkips+1 || !strings.Contains(st[len(st)-1].Reason, "50 more skipped") {
		t.Fatalf("stored %d, last %+v", len(st), st[len(st)-1])
	}
}

func TestManifestRedactsSkipsButKeepsNoteIdentity(t *testing.T) {
	s, root := newStore(t)
	skipTok := "ghp_" + strings.Repeat("aB3dE5gH7j", 3) + "abcdef"
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, skipTok+"-link")); err != nil {
		t.Fatal(err)
	}
	refresh(t, s)
	for _, f := range cacheFiles(t, s.CacheDir) {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), skipTok) {
			t.Errorf("%s holds the token in a skip", f)
		}
	}
}

// A file name that matches a redaction pattern is still the note's identity:
// found, unchanged on the next run and openable by its Entry.Ref.
func TestNoteWithRedactableNameStaysOpenable(t *testing.T) {
	s, root := newStore(t)
	name := "sk_" + "test_" + strings.Repeat("4eC39HqLyjWDarjtT1zdp7dc", 1) + "XyZ"
	if index.Redact(name) == name {
		name = "ghp_" + strings.Repeat("aB3dE5gH7j", 3) + "abcdef"
	}
	if index.Redact(name) == name {
		t.Fatal("test name is not redactable")
	}
	put(t, root, "dir/"+name+".md", "# Secret named\n")
	refresh(t, s)
	r := refresh(t, s)
	if r.Notes != 1 || r.Unchanged != 1 || r.Read != 0 {
		t.Fatalf("%+v", r)
	}
	es := s.Entries()
	if len(es) != 1 || es[0].Ref != "dir/"+name+".md" {
		t.Fatalf("%+v", es)
	}
	data, _, err := s.FS.ReadFileBeneath(s.Root.Resolved, es[0].Ref, 1<<20)
	if err != nil || !strings.Contains(string(data), "Secret named") {
		t.Fatalf("open: %v", err)
	}
	if txt, err := s.Text(es[0]); err != nil || !strings.Contains(txt, "Secret named") {
		t.Fatalf("text: %q %v", txt, err)
	}
}

// The redaction pool must index every note, mask the planted secret, and
// leave a manifest that a second refresh reproduces byte for byte (run with
// -race).
func TestRefreshParallelDeterministic(t *testing.T) {
	s, root := newStore(t)
	for i := 0; i < 150; i++ {
		put(t, root, fmt.Sprintf("d%d/n%03d.md", i%7, i),
			fmt.Sprintf("---\ncairn: 1\nid: n%03d\ntitle: note %d\n---\ntoken ghp_Abcdefghijklmnopqrstuvwxyz0123456789 body %d\n", i, i, i))
	}
	r := refresh(t, s)
	if r.Notes != 150 || r.Read != 150 {
		t.Fatalf("report %+v", r)
	}
	for _, e := range s.Entries() {
		txt, err := s.Text(e)
		if err != nil || strings.Contains(txt, "Abcdefghijklmnopqrstuvwxyz0123456789") {
			t.Fatalf("%s: %v %q", e.Ref, err, txt)
		}
	}
	first, err := os.ReadFile(filepath.Join(s.CacheDir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if r := refresh(t, s); r.Read != 0 || r.Unchanged != 150 {
		t.Fatalf("second refresh %+v", r)
	}
	second, _ := os.ReadFile(filepath.Join(s.CacheDir, manifestFile))
	if string(first) != string(second) {
		t.Fatal("manifest changed on an unchanged refresh")
	}
}
