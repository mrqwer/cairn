package inventory

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/fsx"
)

func TestRoundTrip(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	inv := &Inventory{}
	inv.Upsert(Entry{Path: "/etc/b.conf", Policy: "sleep", Class: DropIn, SHA256: "bb"})
	inv.Upsert(Entry{Path: "/etc/a.conf", Policy: "sleep", Class: Mask, Upstream: "/usr/lib/a", UpstreamSHA256: "aa", Backup: "/var/b", Previous: "x"})
	if err := inv.Save(root, "/var/inv.json"); err != nil {
		t.Fatal(err)
	}
	got, err := Load(root, "/var/inv.json")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Entries, inv.Entries) {
		t.Fatalf("got %+v want %+v", got.Entries, inv.Entries)
	}
	if got.Entries[0].Path != "/etc/a.conf" {
		t.Fatalf("not sorted: %+v", got.Entries)
	}
	st, _ := os.Stat(root.Path("/var/inv.json"))
	if st.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestUpsertReplacesByPath(t *testing.T) {
	inv := &Inventory{}
	inv.Upsert(Entry{Path: "/a", SHA256: "1"})
	inv.Upsert(Entry{Path: "/a", SHA256: "2"})
	if len(inv.Entries) != 1 {
		t.Fatalf("len %d", len(inv.Entries))
	}
	e, ok := inv.Get("/a")
	if !ok || e.SHA256 != "2" {
		t.Fatalf("%+v %v", e, ok)
	}
	inv.Delete("/a")
	if _, ok := inv.Get("/a"); ok {
		t.Fatal("not deleted")
	}
}

func TestLoadMissingIsEmpty(t *testing.T) {
	inv, err := Load(fsx.Root{Dir: t.TempDir()}, "/nope.json")
	if err != nil || inv == nil || len(inv.Entries) != 0 {
		t.Fatalf("%+v %v", inv, err)
	}
}

func TestLoadMalformedErrors(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	if err := root.WriteAtomic("/bad.json", []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(root, "/bad.json")
	if err == nil || !strings.Contains(err.Error(), "/bad.json") {
		t.Fatalf("err %v", err)
	}
}

// Hub entries share a path (one settings.json, many keys): uniqueness and
// order are by (Path, Key), and Get/Delete keep meaning the keyless entry.
func TestEntriesUniqueByPathAndKey(t *testing.T) {
	inv := &Inventory{}
	inv.Upsert(Entry{Path: "/s.json", Key: "mcpServers.b", Class: HubEntry, SHA256: "1"})
	inv.Upsert(Entry{Path: "/s.json", Key: "mcpServers.a", Class: HubEntry, SHA256: "2"})
	inv.Upsert(Entry{Path: "/s.json", Class: HubFile, SHA256: "3"})
	inv.Upsert(Entry{Path: "/s.json", Key: "mcpServers.a", Class: HubEntry, SHA256: "4"})
	inv.Upsert(Entry{Path: "/a.md", Key: "native:x", Class: HubNative})
	var got []string
	for _, e := range inv.Entries {
		got = append(got, e.Path+"|"+e.Key)
	}
	want := []string{"/a.md|native:x", "/s.json|", "/s.json|mcpServers.a", "/s.json|mcpServers.b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if e, ok := inv.GetKey("/s.json", "mcpServers.a"); !ok || e.SHA256 != "4" {
		t.Fatalf("GetKey %+v %v", e, ok)
	}
	if e, ok := inv.Get("/s.json"); !ok || e.SHA256 != "3" || e.Key != "" {
		t.Fatalf("Get %+v %v", e, ok)
	}
	if _, ok := inv.Get("/a.md"); ok {
		t.Fatal("Get found a keyed entry")
	}
	inv.Delete("/s.json")
	if _, ok := inv.GetKey("/s.json", "mcpServers.a"); !ok || len(inv.Entries) != 3 {
		t.Fatalf("Delete removed keyed entries: %+v", inv.Entries)
	}
	inv.DeleteKey("/s.json", "mcpServers.a")
	if _, ok := inv.GetKey("/s.json", "mcpServers.a"); ok || len(inv.Entries) != 2 {
		t.Fatalf("DeleteKey: %+v", inv.Entries)
	}
	for c, s := range map[Class]string{HubFile: "hub-file", HubBlock: "hub-block", HubEntry: "hub-entry", HubNative: "hub-native", HubAdopted: "hub-adopted"} {
		if string(c) != s {
			t.Fatalf("class %q", c)
		}
	}
}

// A managed.json written before Key existed loads and saves byte for byte.
func TestHostEntriesWithoutKeyUnchanged(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	old := `{
  "version": 1,
  "entries": [
    {
      "path": "/etc/a.conf",
      "policy": "sleep",
      "class": "mask",
      "sha256": "aa",
      "upstream": "/usr/lib/a",
      "upstream_sha256": "bb"
    },
    {
      "path": "/etc/b.conf",
      "class": "dropin",
      "sha256": "cc"
    }
  ]
}
`
	if err := root.WriteAtomic("/inv.json", []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	inv, err := Load(root, "/inv.json")
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := inv.Get("/etc/b.conf"); !ok || e.SHA256 != "cc" || e.Key != "" {
		t.Fatalf("%+v %v", e, ok)
	}
	if err := inv.Save(root, "/inv.json"); err != nil {
		t.Fatal(err)
	}
	if got, _ := root.ReadFile("/inv.json"); string(got) != old {
		t.Fatalf("not byte-identical:\n%s", got)
	}
}

// managed.json is private: SavePerm writes it 0600, also over an older 0644 file.
func TestSavePerm0600(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	inv := &Inventory{}
	inv.Upsert(Entry{Path: "/s.json", Key: "k", Class: HubEntry, Policy: "user:mcp.x@claude"})
	if err := root.WriteAtomic("/m.json", []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := inv.SavePerm(root, "/m.json", 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(root.Path("/m.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", st.Mode(), err)
	}
	got, err := Load(root, "/m.json")
	if err != nil || !reflect.DeepEqual(got.Entries, inv.Entries) {
		t.Fatalf("%+v %v", got, err)
	}
}

// Review fix 10: two entries for one (path, key) fail closed; the same path
// with different keys, or keyed and keyless, is fine.
func TestLoadRejectsDuplicatePathKey(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	for name, tc := range map[string]struct {
		body string
		ok   bool
	}{
		"dup keyless": {`{"version":1,"entries":[{"path":"/a"},{"path":"/a","sha256":"x"}]}`, false},
		"dup keyed":   {`{"version":1,"entries":[{"path":"/a","key":"k"},{"path":"/b"},{"path":"/a","key":"k"}]}`, false},
		"distinct":    {`{"version":1,"entries":[{"path":"/a"},{"path":"/a","key":"k"},{"path":"/a","key":"j"}]}`, true},
	} {
		if err := root.WriteAtomic("/m.json", []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(root, "/m.json")
		if tc.ok != (err == nil) {
			t.Fatalf("%s: %v", name, err)
		}
		if !tc.ok && (!strings.Contains(err.Error(), "duplicate entry") || !strings.Contains(err.Error(), "/m.json")) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
