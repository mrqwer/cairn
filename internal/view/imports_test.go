package view

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestViewImportsNoSurface keeps internal/view below every surface: no file
// of it (tests aside) imports cobra, the cli, the TUI, the terminal renderer
// or the web server.
func TestViewImportsNoSurface(t *testing.T) {
	banned := []string{
		"github.com/spf13/cobra",
		"github.com/mrqwer/cairn/v4/internal/cli",
		"github.com/mrqwer/cairn/v4/internal/ui/tui",
		"github.com/mrqwer/cairn/v4/internal/ui/term",
		"github.com/mrqwer/cairn/v4/internal/web",
	}
	n := 0
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		n++
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			for _, b := range banned {
				if path == b || strings.HasPrefix(path, b+"/") {
					t.Errorf("%s imports %s", p, path)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("no source file parsed")
	}
}
