package drafts_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
	"github.com/mrqwer/cairn/v4/internal/hub/hubtest"
)

func TestStoreCRUD(t *testing.T) {
	dir := t.TempDir()
	s := drafts.New(dir)
	if ds, err := s.List(); err != nil || len(ds) != 0 {
		t.Fatalf("empty list: %v %v", ds, err)
	}
	a, err := s.Save(drafts.Draft{New: &client.NewHandoff{To: "bob", Title: "t", Kind: handoff.KindSpec, Spec: "s"}, Note: "check"})
	if err != nil || a.ID == "" || a.Created.IsZero() {
		t.Fatalf("save: %+v %v", a, err)
	}
	b, err := s.Save(drafts.Draft{HandoffID: "3", Msg: &handoff.Message{Op: "note", Text: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	ds, err := s.List()
	if err != nil || len(ds) != 2 || ds[0].ID != a.ID || ds[1].ID != b.ID {
		t.Fatalf("list: %+v %v", ds, err)
	}
	got, err := s.Get(a.ID)
	if err != nil || got.New.Title != "t" || got.Note != "check" {
		t.Fatalf("get: %+v %v", got, err)
	}
	p := filepath.Join(dir, "drafts", a.ID+".json")
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("file mode: %v %v", fi, err)
		}
		di, _ := os.Stat(filepath.Dir(p))
		if di.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode %v", di.Mode())
		}
	}
	if err := s.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(a.ID); !errors.Is(err, drafts.ErrNotFound) {
		t.Fatalf("get deleted: %v", err)
	}
	if err := s.Delete(a.ID); !errors.Is(err, drafts.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	// Leftover temp files and junk are not drafts.
	_ = os.WriteFile(filepath.Join(dir, "drafts", ".draft.tmp123"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "drafts", "Bad.json"), []byte("{}"), 0o600)
	if ds, _ := s.List(); len(ds) != 1 {
		t.Fatalf("list with junk: %+v", ds)
	}
}

func TestStoreRefusesBadInput(t *testing.T) {
	s := drafts.New(t.TempDir())
	for _, d := range []drafts.Draft{
		{},
		{New: &client.NewHandoff{}, Msg: &handoff.Message{}},
		{New: &client.NewHandoff{}, HandoffID: "1"},
		{Msg: &handoff.Message{}},
	} {
		if _, err := s.Save(d); err == nil {
			t.Errorf("saved %+v", d)
		}
	}
	for _, id := range []string{"../x", "a/b", "", "A", "a.b", `a\b`} {
		if _, err := s.Get(id); !errors.Is(err, drafts.ErrNotFound) {
			t.Errorf("get %q: %v", id, err)
		}
		if _, err := s.Save(drafts.Draft{ID: id, HandoffID: "1", Msg: &handoff.Message{Op: "note", Text: "x"}}); err == nil && id != "" {
			t.Errorf("save with id %q", id)
		}
	}
}

func TestSend(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	h.Join("be1", "backend")
	s := drafts.ForState(qa.State)
	ctx := context.Background()

	d, err := s.Save(drafts.Draft{New: &client.NewHandoff{To: "backend", Title: "500 on /cart", Kind: handoff.KindBug, Spec: hubtest.Spec, Ref: "SHOP-42"}})
	if err != nil {
		t.Fatal(err)
	}
	// The agent token cannot create: the hub refuses and the draft stays.
	if _, err := s.Send(ctx, qa.Agent, d); err == nil {
		t.Fatal("agent token created a handoff")
	}
	if _, err := s.Get(d.ID); err != nil {
		t.Fatalf("draft lost after a refused send: %v", err)
	}
	v, err := s.Send(ctx, qa.Person, d)
	if err != nil || v.ID == "" || v.Ref != "SHOP-42" {
		t.Fatalf("send: %+v %v", v, err)
	}
	if _, err := s.Get(d.ID); !errors.Is(err, drafts.ErrNotFound) {
		t.Fatalf("draft kept after send: %v", err)
	}
	if _, err := s.Send(ctx, qa.Person, d); !errors.Is(err, drafts.ErrNotFound) {
		t.Fatalf("second send: %v", err)
	}

	r, err := s.Save(drafts.Draft{HandoffID: v.ID, Msg: &handoff.Message{Op: "note", Text: "more logs attached in SHOP-42", By: handoff.Actor{Member: "forged"}}})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.Send(ctx, qa.Person, r)
	if err != nil || len(v2.Msgs) != 1 || v2.Msgs[0].By.Member != "qa1" || v2.Msgs[0].By.Agent {
		t.Fatalf("reply: %+v %v", v2.Msgs, err)
	}
}
