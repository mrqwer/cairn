package drafts_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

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
	a, err := s.Save(drafts.Draft{Author: "ann", New: &client.NewHandoff{To: "bob", Title: "t", Kind: handoff.KindSpec, Spec: "s"}, Note: "check"})
	if err != nil || a.ID == "" || a.Created.IsZero() {
		t.Fatalf("save: %+v %v", a, err)
	}
	b, err := s.Save(drafts.Draft{Author: "ann", HandoffID: "3", Msg: &handoff.Message{Op: "note", Text: "hi"}})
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
		{HandoffID: "1", Msg: &handoff.Message{Op: "note"}},                  // no author
		{Author: "ann", HandoffID: "1", Msg: &handoff.Message{Op: "accept"}}, // a person's op
		{Author: "ann", HandoffID: "1", Msg: &handoff.Message{Op: "note", By: handoff.Actor{Member: "bob"}}},
	} {
		if _, err := s.Save(d); err == nil {
			t.Errorf("saved %+v", d)
		}
	}
	for _, id := range []string{"../x", "a/b", "", "A", "a.b", `a\b`} {
		if _, err := s.Get(id); !errors.Is(err, drafts.ErrNotFound) {
			t.Errorf("get %q: %v", id, err)
		}
		if _, err := s.Save(drafts.Draft{Author: "ann", ID: id, HandoffID: "1", Msg: &handoff.Message{Op: "note", Text: "x"}}); err == nil && id != "" {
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
	as := drafts.SendOptions{Member: "qa1"}

	d, err := s.Save(drafts.Draft{Author: "qa1", New: &client.NewHandoff{To: "backend", Title: "500 on /cart", Kind: handoff.KindBug, Spec: hubtest.Spec, Ref: "SHOP-42"}})
	if err != nil {
		t.Fatal(err)
	}
	// The agent token cannot create: the hub refuses and the draft stays.
	if _, err := s.Send(ctx, qa.Agent, d.ID, as); err == nil {
		t.Fatal("agent token created a handoff")
	}
	if got, err := s.Get(d.ID); err != nil || got.Sending {
		t.Fatalf("draft lost after a refused send: %+v %v", got, err)
	}
	v, err := s.Send(ctx, qa.Person, d.ID, as)
	if err != nil || v.ID == "" || v.Ref != "SHOP-42" {
		t.Fatalf("send: %+v %v", v, err)
	}
	if _, err := s.Get(d.ID); !errors.Is(err, drafts.ErrNotFound) {
		t.Fatalf("draft kept after send: %v", err)
	}
	if _, err := s.Send(ctx, qa.Person, d.ID, as); !errors.Is(err, drafts.ErrSending) {
		t.Fatalf("second send: %v", err)
	}

	r, err := s.Save(drafts.Draft{Author: "qa1", HandoffID: v.ID, Msg: &handoff.Message{Op: "note", Text: "more logs attached in SHOP-42"}})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.Send(ctx, qa.Person, r.ID, as)
	if err != nil || len(v2.Msgs) != 1 || v2.Msgs[0].By.Member != "qa1" || v2.Msgs[0].By.Agent {
		t.Fatalf("reply: %+v %v", v2.Msgs, err)
	}
}

// A double click (or the web inbox and the CLI at once): exactly one handoff, the other
// sends get 409-style ErrSending.
func TestSendConcurrentOnce(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	h.Join("be1", "backend")
	ctx := context.Background()
	d, err := drafts.ForState(qa.State).Save(drafts.Draft{Author: "qa1", New: &client.NewHandoff{To: "backend", Title: "once", Kind: handoff.KindBug, Spec: hubtest.Spec}})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, busy := 0, 0
	for range 20 {
		wg.Go(func() {
			// Every request builds its store, as the apps' handlers do: still one lock.
			_, err := drafts.ForState(qa.State).Send(ctx, qa.Person, d.ID, drafts.SendOptions{Member: "qa1"})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, drafts.ErrSending):
				busy++
			default:
				t.Errorf("send: %v", err)
			}
		})
	}
	wg.Wait()
	vs, err := qa.Person.List(ctx, "all")
	if err != nil || len(vs) != 1 || ok != 1 || busy != 19 {
		t.Fatalf("handoffs %d (want 1), sent %d, busy %d, err %v", len(vs), ok, busy, err)
	}
}

// A draft the person sends long after the agent wrote it: the claim must not look like a
// crashed send to a concurrent Send (rename keeps the draft's old mtime).
func TestSendConcurrentOnceOldDraft(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	h.Join("be1", "backend")
	ctx := context.Background()
	st := drafts.ForState(qa.State)
	for round := range 20 {
		d, err := st.Save(drafts.Draft{Author: "qa1", New: &client.NewHandoff{To: "backend", Title: fmt.Sprint("old ", round), Kind: handoff.KindBug, Spec: hubtest.Spec}})
		if err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-2 * drafts.StaleSending)
		if err := os.Chtimes(filepath.Join(qa.State, "hub", "drafts", d.ID+".json"), old, old); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range 2 {
			wg.Go(func() {
				_, errs[i] = drafts.ForState(qa.State).Send(ctx, qa.Person, d.ID, drafts.SendOptions{Member: "qa1"})
			})
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case !errors.Is(err, drafts.ErrSending) && !errors.Is(err, drafts.ErrNotFound):
				t.Errorf("round %d send: %v", round, err)
			}
		}
		if ok != 1 {
			t.Fatalf("round %d: %d sends succeeded (want 1)", round, ok)
		}
	}
	vs, err := qa.Person.List(ctx, "all")
	if err != nil || len(vs) != 20 {
		t.Fatalf("handoffs %d (want 20), err %v", len(vs), err)
	}
}

// The file is the agent's to write: Send checks it again, binds it to what the person read,
// and sends only the member's own drafts.
func TestSendChecksTheFile(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	ctx := context.Background()
	v, err := qa.Person.Create(ctx, client.NewHandoff{To: "backend", Title: "x", Kind: handoff.KindBug, Spec: hubtest.Spec, Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	s := drafts.ForState(be.State)
	as := drafts.SendOptions{Member: "be1"}
	d, err := s.Save(drafts.Draft{Author: "be1", HandoffID: v.ID, Msg: &handoff.Message{Op: "note", Text: "looks fine"}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(be.State, "hub", "drafts", d.ID+".json")
	edit := func(old, new string) {
		b, _ := os.ReadFile(p)
		if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// What the person read is d.Hash; the agent swaps the text before the click.
	edit("looks fine", "looks great")
	if _, err := s.Send(ctx, be.Person, d.ID, drafts.SendOptions{Member: "be1", Hash: d.Hash}); !errors.Is(err, drafts.ErrChanged) {
		t.Fatalf("changed draft: %v", err)
	}
	for _, c := range []struct{ old, new string }{
		{`"op": "note"`, `"op": "accept"`},
		{`"op": "note"`, `"op": "cancel"`},
		{`"author": "be1"`, `"author": "qa1"`},
		{`"author": "be1"`, `"author": ""`},
	} {
		edit(c.old, c.new)
		if _, err := s.Send(ctx, be.Person, d.ID, as); !errors.Is(err, drafts.ErrRefused) {
			t.Errorf("%s: %v", c.new, err)
		}
		edit(c.new, c.old)
	}
	got, err := qa.Person.Get(ctx, v.ID)
	if err != nil || got.State != handoff.StateFinalCall || len(got.Msgs) != 0 {
		t.Fatalf("hub changed by a refused draft: %s %d %v", got.State, len(got.Msgs), err)
	}
	if _, err := s.Send(ctx, be.Person, d.ID, as); err != nil {
		t.Fatalf("send the restored draft: %v", err)
	}
}

// A ".sending" file a crash left behind is listed, refused while fresh, taken over once stale.
func TestStaleSending(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	h.Join("be1", "backend")
	s := drafts.ForState(qa.State)
	d, err := s.Save(drafts.Draft{Author: "qa1", New: &client.NewHandoff{To: "backend", Title: "crash", Kind: handoff.KindBug, Spec: hubtest.Spec}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(qa.State, "hub", "drafts", d.ID)
	if err := os.Rename(p+".json", p+".sending"); err != nil {
		t.Fatal(err)
	}
	if ds, _ := s.List(); len(ds) != 1 || !ds[0].Sending {
		t.Fatalf("list: %+v", ds)
	}
	as := drafts.SendOptions{Member: "qa1"}
	if _, err := s.Send(context.Background(), qa.Person, d.ID, as); !errors.Is(err, drafts.ErrSending) {
		t.Fatalf("fresh sending: %v", err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(p+".sending", old, old)
	if _, err := s.Send(context.Background(), qa.Person, d.ID, as); err != nil {
		t.Fatalf("stale sending: %v", err)
	}
}
