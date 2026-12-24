package board

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/history"
)

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func newStore(t *testing.T) (Store, *[]history.FileChange) {
	t.Helper()
	var rec []history.FileChange
	var mu sync.Mutex
	s := Store{Dir: Dir(t.TempDir()), Record: func(kind, summary string, c history.FileChange) error {
		mu.Lock()
		defer mu.Unlock()
		if kind != KindTask && kind != KindNote || summary == "" {
			t.Errorf("record %q %q", kind, summary)
		}
		rec = append(rec, c)
		return nil
	}}
	return s, &rec
}

func TestAddStartDoneReopenEditRemove(t *testing.T) {
	s, rec := newStore(t)
	f, err := s.Update("api", func(f *File) (string, error) {
		_, err := f.Add("  write the docs ", "", t0)
		return "add", err
	})
	if err != nil || len(f.Tasks) != 1 || f.Tasks[0].ID != "1" || f.Tasks[0].Title != "write the docs" || f.Tasks[0].Status != Todo {
		t.Fatalf("add: %+v %v", f, err)
	}
	if _, err := s.Update("api", func(f *File) (string, error) { _, err := f.Add("second", "conv-1", t0); return "add", err }); err != nil {
		t.Fatal(err)
	}
	f, err = s.Update("api", func(f *File) (string, error) {
		_, err := f.SetStatus("#1", Doing, t0.Add(time.Minute))
		return "start", err
	})
	if err != nil || f.Tasks[0].Status != Doing {
		t.Fatalf("start: %+v %v", f, err)
	}
	f, err = s.Update("api", func(f *File) (string, error) { _, err := f.SetStatus("1", Done, t0.Add(time.Hour)); return "done", err })
	if err != nil || f.Tasks[0].DoneAt == nil || !f.Tasks[0].DoneAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("done: %+v %v", f, err)
	}
	if _, err := s.Update("api", func(f *File) (string, error) { _, err := f.SetStatus("1", Done, t0); return "done", err }); err == nil {
		t.Fatal("done twice: no error")
	}
	f, err = s.Update("api", func(f *File) (string, error) { _, err := f.SetStatus("1", Todo, t0); return "reopen", err })
	if err != nil || f.Tasks[0].DoneAt != nil || f.Tasks[0].Status != Todo {
		t.Fatalf("reopen: %+v %v", f, err)
	}
	if _, err := s.Update("api", func(f *File) (string, error) { _, err := f.Edit("2", "renamed", t0); return "edit", err }); err != nil {
		t.Fatal(err)
	}
	f, err = s.Update("api", func(f *File) (string, error) { _, err := f.Remove("1"); return "rm", err })
	if err != nil || len(f.Tasks) != 1 || f.Tasks[0].Title != "renamed" || f.Tasks[0].Conv != "conv-1" {
		t.Fatalf("rm: %+v %v", f, err)
	}
	// Ids are never reused.
	f, _ = s.Update("api", func(f *File) (string, error) { _, err := f.Add("third", "", t0); return "add", err })
	if f.Tasks[1].ID != "3" {
		t.Fatalf("id reused: %+v", f.Tasks)
	}
	if len(*rec) != 8 {
		t.Fatalf("%d records, want 8 (a failed change records nothing)", len(*rec))
	}
	if (*rec)[0].BeforeExists || !(*rec)[1].BeforeExists {
		t.Fatalf("before states: %+v", (*rec)[:2])
	}
	// 0600 file, 0700 dir.
	for p, want := range map[string]os.FileMode{s.Dir: 0o700, s.TasksPath("api"): 0o600} {
		st, err := os.Stat(p)
		if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != want {
			t.Fatalf("%s: %v %v, want %v", p, st.Mode().Perm(), err, want)
		}
	}
	again, err := s.Load("api")
	if err != nil || len(again.Tasks) != 2 || again.Next != 4 {
		t.Fatalf("load: %+v %v", again, err)
	}
}

func TestValidation(t *testing.T) {
	for _, bad := range []string{"", "  ", "a\nb", "a\rb", "x\x1b[31m", strings.Repeat("я", MaxTitle+1)} {
		if CheckTitle(bad) == nil {
			t.Errorf("title %q accepted", bad)
		}
	}
	if CheckTitle(strings.Repeat("я", MaxTitle)) != nil {
		t.Error("200 runes refused")
	}
	if CheckNotes(make([]byte, MaxNotes+1)) == nil || CheckNotes([]byte{0xff}) == nil || CheckNotes([]byte("a\x00")) == nil {
		t.Error("bad notes accepted")
	}
	for _, k := range []string{"../x", "API", "", "~zz", "a/b", ".lock"} {
		if ValidKey(k) {
			t.Errorf("key %q valid", k)
		}
	}
	if !ValidKey(KeyOf("x", "/home/u/repo")) || KeyOf("api", "") != "api" {
		t.Error("KeyOf")
	}
	s, _ := newStore(t)
	if _, err := s.Load("../etc"); err == nil {
		t.Error("load ../etc")
	}
}

func TestNotes(t *testing.T) {
	s, rec := newStore(t)
	if n, tr, err := s.Notes("api", 0); err != nil || n != nil || tr {
		t.Fatalf("missing notes: %q %v %v", n, tr, err)
	}
	ch, err := s.SetNotes("api", "note", func(old []byte) ([]byte, error) { return append(old, "# api\n"...), nil })
	if err != nil || !ch {
		t.Fatal(ch, err)
	}
	ch, err = s.SetNotes("api", "note", func(old []byte) ([]byte, error) { return old, nil })
	if err != nil || ch {
		t.Fatalf("unchanged notes written: %v %v", ch, err)
	}
	if _, err := s.SetNotes("api", "note", func([]byte) ([]byte, error) { return make([]byte, MaxNotes+1), nil }); err == nil {
		t.Fatal("over 256 KiB accepted")
	}
	n, tr, _ := s.Notes("api", 3)
	if string(n) != "# a" || !tr {
		t.Fatalf("truncated read: %q %v", n, tr)
	}
	st, _ := os.Stat(s.NotesPath("api"))
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 || len(*rec) != 1 {
		t.Fatalf("mode %v, %d records", st.Mode().Perm(), len(*rec))
	}
}

func TestConcurrentWritersSerialized(t *testing.T) {
	s, _ := newStore(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Update("api", func(f *File) (string, error) { _, err := f.Add("t", "", t0); return "add", err }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	f, _ := s.Load("api")
	if len(f.Tasks) != 20 || f.Next != 21 {
		t.Fatalf("%d tasks, next %d: a lost write", len(f.Tasks), f.Next)
	}
}

func TestSummarize(t *testing.T) {
	var f File
	for i := range 9 {
		tk, _ := f.Add("t", "", t0.Add(time.Duration(i)*time.Minute))
		switch {
		case i < 2:
			_, _ = f.SetStatus(tk.ID, Doing, t0)
		case i < 8:
			_, _ = f.SetStatus(tk.ID, Done, t0.Add(time.Duration(i)*time.Hour))
		}
	}
	s := Summarize(f, 3, 5)
	if len(s.Doing) != 2 || len(s.Next) != 1 || len(s.Done) != 5 || s.Open != 3 || s.All != 9 {
		t.Fatalf("%+v", s)
	}
	if s.Done[0].ID != "8" || s.Done[4].ID != "4" {
		t.Fatalf("done order: %v %v", s.Done[0].ID, s.Done[4].ID)
	}
}

func TestSymlinkedFileRefused(t *testing.T) {
	s, _ := newStore(t)
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, s.TasksPath("api")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load("api"); err == nil {
		t.Fatal("a symlinked board file was read")
	}
}
