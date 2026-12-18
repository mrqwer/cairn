package workspace_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/workspace"
)

func TestDirsDefaultsAndValidate(t *testing.T) {
	p := valid()
	p.Root = "/home/u/projects/qyzyk"
	p.Dirs = []string{"~/projects/qyzyk-lesson", "../qyzyk_study", "/abs/x"}
	p.ApplyDefaults("/home/u")
	want := []string{"/home/u/projects/qyzyk-lesson", "/home/u/projects/qyzyk_study", "/abs/x"}
	if !reflect.DeepEqual(p.Dirs, want) {
		t.Fatalf("dirs = %q, want %q", p.Dirs, want)
	}
	if errs := p.Validate(); len(errs) != 0 {
		t.Fatalf("validate: %v", errs)
	}
	if got := p.Paths(); !reflect.DeepEqual(got, append([]string{p.Root}, want...)) {
		t.Fatalf("paths = %q", got)
	}
}

func TestDirsValidateErrors(t *testing.T) {
	for name, dirs := range map[string][]string{
		"duplicate":     {"/a", "/a/"},
		"equal to root": {"/home/u/demo"},
		"empty":         {""},
		"control":       {"/a\nb"},
	} {
		t.Run(name, func(t *testing.T) {
			p := valid()
			p.Dirs = dirs
			p.ApplyDefaults("/home/u")
			errs := p.Validate()
			for _, e := range errs {
				if strings.HasPrefix(e.Key, "dirs[") {
					return
				}
			}
			t.Fatalf("want an error on dirs, got %v (dirs %q)", errs, p.Dirs)
		})
	}
}

func TestDirsMarshalRoundTrip(t *testing.T) {
	p := valid()
	p.Name = "Demo"
	p.Dirs = []string{"/home/u/other", "/srv/x"}
	data, err := workspace.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `dirs = ["/home/u/other", "/srv/x"]`) {
		t.Fatalf("marshal:\n%s", data)
	}
	got, err := workspace.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Dirs, p.Dirs) {
		t.Fatalf("dirs = %q", got.Dirs)
	}
}
