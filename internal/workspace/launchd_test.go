package workspace

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/plan"
)

const testAgentDir = "/Users/u/Library/LaunchAgents"

func plistGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "launchd", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Errorf("%s mismatch\n--- want\n%s\n--- got\n%s", name, want, got)
	}
	if err := checkPlist(got); err != nil {
		t.Errorf("%s is not a valid property list: %v", name, err)
	}
}

// checkPlist validates b against the XML property list format as plutil
// -lint reads it: one <plist version="1.0"> holding a value, dict keys
// alternating with values, only the value elements of the DTD, character
// data only inside key/string/integer. CI also runs plutil -lint on macOS.
func checkPlist(b []byte) error {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = true
	var tok xml.Token
	next := func() error {
		for {
			t, err := d.Token()
			if err != nil {
				return err
			}
			if cd, ok := t.(xml.CharData); ok && len(bytes.TrimSpace(cd)) == 0 {
				continue
			}
			if _, ok := t.(xml.Comment); ok {
				continue
			}
			if _, ok := t.(xml.ProcInst); ok {
				continue
			}
			if _, ok := t.(xml.Directive); ok {
				continue
			}
			tok = xml.CopyToken(t)
			return nil
		}
	}
	var value func(start xml.StartElement) error
	text := func(name string) error {
		if err := next(); err != nil {
			return err
		}
		if _, ok := tok.(xml.CharData); ok {
			if err := next(); err != nil {
				return err
			}
		}
		if e, ok := tok.(xml.EndElement); !ok || e.Name.Local != name {
			return fmt.Errorf("<%s> must hold text only", name)
		}
		return nil
	}
	value = func(s xml.StartElement) error {
		switch s.Name.Local {
		case "string", "integer", "real", "date", "data":
			return text(s.Name.Local)
		case "true", "false":
			if err := next(); err != nil {
				return err
			}
			if _, ok := tok.(xml.EndElement); !ok {
				return fmt.Errorf("<%s/> must be empty", s.Name.Local)
			}
			return nil
		case "array":
			for {
				if err := next(); err != nil {
					return err
				}
				if _, ok := tok.(xml.EndElement); ok {
					return nil
				}
				st, ok := tok.(xml.StartElement)
				if !ok {
					return errors.New("text in <array>")
				}
				if err := value(st); err != nil {
					return err
				}
			}
		case "dict":
			var keys []string
			for {
				if err := next(); err != nil {
					return err
				}
				if _, ok := tok.(xml.EndElement); ok {
					return nil
				}
				st, ok := tok.(xml.StartElement)
				if !ok || st.Name.Local != "key" {
					return errors.New("<dict> needs <key> before each value")
				}
				if err := next(); err != nil {
					return err
				}
				cd, ok := tok.(xml.CharData)
				if !ok {
					return errors.New("empty <key>")
				}
				k := string(cd)
				if slices.Contains(keys, k) {
					return fmt.Errorf("duplicate key %q", k)
				}
				keys = append(keys, k)
				if err := next(); err != nil {
					return err
				}
				if err := next(); err != nil {
					return err
				}
				vs, ok := tok.(xml.StartElement)
				if !ok {
					return fmt.Errorf("key %q has no value", k)
				}
				if err := value(vs); err != nil {
					return err
				}
			}
		}
		return fmt.Errorf("unknown element <%s>", s.Name.Local)
	}
	if !bytes.HasPrefix(b, []byte(`<?xml version="1.0" encoding="UTF-8"?>`)) {
		return errors.New("no XML declaration")
	}
	if err := next(); err != nil {
		return err
	}
	root, ok := tok.(xml.StartElement)
	if !ok || root.Name.Local != "plist" || len(root.Attr) != 1 || root.Attr[0].Value != "1.0" {
		return errors.New(`root must be <plist version="1.0">`)
	}
	if err := next(); err != nil {
		return err
	}
	st, ok := tok.(xml.StartElement)
	if !ok {
		return errors.New("empty plist")
	}
	if err := value(st); err != nil {
		return err
	}
	if err := next(); err != nil {
		return err
	}
	if e, ok := tok.(xml.EndElement); !ok || e.Name.Local != "plist" {
		return errors.New("more than one value in <plist>")
	}
	if err := next(); err != io.EOF {
		return errors.New("content after </plist>")
	}
	return nil
}

func TestLaunchdGolden(t *testing.T) {
	const path = `/opt/homebrew/bin:/usr/bin:/odd <&> "q" 100%`
	for _, tc := range []struct{ name, socket string }{{"default", ""}, {"socket", "work"}} {
		acts := LaunchdActions(testSelf, tc.socket, testAgentDir, path)
		if len(acts) != 2 {
			t.Fatalf("%s: %d actions", tc.name, len(acts))
		}
		plistGolden(t, LaunchdTmux+"."+tc.name+".plist", fileContent(t, acts, PlistName(LaunchdTmux)))
		plistGolden(t, LaunchdUp+"."+tc.name+".plist", fileContent(t, acts, PlistName(LaunchdUp)))
		web := LaunchdWebActions(testSelf, tc.socket, testAgentDir, 7878, path)
		plistGolden(t, LaunchdWeb+"."+tc.name+".plist", fileContent(t, web, PlistName(LaunchdWeb)))
		for i, a := range append(acts, web...) {
			if err := plan.CheckUserAction(a); err != nil {
				t.Errorf("%s: action %d rejected: %v", tc.name, i, err)
			}
			if filepath.Dir(a.Path) != testAgentDir || a.Kind != plan.WriteFile {
				t.Errorf("%s: action %d: %+v", tc.name, i, a)
			}
		}
		if got := RecordedPlistSocket(fileContent(t, acts, PlistName(LaunchdTmux))); got != tc.socket {
			t.Errorf("RecordedPlistSocket = %q, want %q", got, tc.socket)
		}
		if got := PlistPath(fileContent(t, web, PlistName(LaunchdWeb))); got != path {
			t.Errorf("PlistPath round trip = %q", got)
		}
	}
	noPath := LaunchdWebActions(testSelf, "", testAgentDir, 7878, "")
	if c := fileContent(t, noPath, PlistName(LaunchdWeb)); bytes.Contains(c, []byte("EnvironmentVariables")) || PlistPath(c) != "" {
		t.Errorf("no PATH given, but the plist sets one:\n%s", c)
	}
	if err := checkPlist(fileContent(t, noPath, PlistName(LaunchdWeb))); err != nil {
		t.Error(err)
	}
}

func TestLaunchdRejectsUnsafeInput(t *testing.T) {
	for _, bad := range []struct {
		self, socket, path string
		port               int
	}{{"cairn", "", "", 7878}, {testSelf, "-x", "", 7878}, {testSelf, "a b", "", 7878}, {testSelf, "", "/bin\n<key>", 7878}, {testSelf, "", "", 0}, {testSelf, "", "", 70000}} {
		if bad.port == 7878 && LaunchdActions(bad.self, bad.socket, testAgentDir, bad.path) != nil {
			t.Errorf("LaunchdActions accepted %+v", bad)
		}
		if LaunchdWebActions(bad.self, bad.socket, testAgentDir, bad.port, bad.path) != nil {
			t.Errorf("LaunchdWebActions accepted %+v", bad)
		}
	}
}

func TestCheckPlistRejects(t *testing.T) {
	head := `<?xml version="1.0" encoding="UTF-8"?>` + "\n"
	for _, bad := range []string{
		head + `<plist version="1.0"><dict><key>a</key></dict></plist>`,
		head + `<plist version="1.0"><dict><string>x</string></dict></plist>`,
		head + `<plist version="1.0"><dict><key>a</key><string>x</string><key>a</key><true/></dict></plist>`,
		head + `<plist version="1.0"><dict><key>a</key><bogus/></dict></plist>`,
		head + `<plist version="1.0"><dict><key>a</key><string>x &amp y</string></dict></plist>`,
		head + `<plist version="1.0"><dict/><dict/></plist>`,
		`<plist version="1.0"><dict/></plist>`,
	} {
		if checkPlist([]byte(bad)) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestLaunchctlArgv(t *testing.T) {
	if got := LaunchctlBootstrap(501, testAgentDir+"/x.plist"); !slices.Equal(got, []string{"launchctl", "bootstrap", "gui/501", testAgentDir + "/x.plist"}) {
		t.Errorf("bootstrap %q", got)
	}
	if got := LaunchctlBootout(501, LaunchdWeb); !slices.Equal(got, []string{"launchctl", "bootout", "gui/501/" + LaunchdWeb}) {
		t.Errorf("bootout %q", got)
	}
}

func TestQueryAgents(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	for _, l := range []string{LaunchdTmux, LaunchdUp, LaunchdWeb} {
		if err := root.WriteAtomic(testAgentDir+"/"+PlistName(l), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exit113 := errors.New("exit status 113")
	r := &execx.FakeRunner{Responses: map[string]execx.Response{
		"launchctl print-disabled gui/501":       {Out: []byte("disabled services = {\n\t\"" + LaunchdUp + "\" => disabled\n\t\"other\" => enabled\n}\n")},
		"launchctl print gui/501/" + LaunchdTmux: {Out: []byte("gui/501/x = {\n\tstate = not running\n\tlast exit code = 0\n}\n")},
		"launchctl print gui/501/" + LaunchdUp:   {Err: exit113},
		"launchctl print gui/501/" + LaunchdWeb:  {Out: []byte("gui/501/x = {\n\tstate = running\n\tlast exit code = 1\n}\n")},
		"launchctl print gui/501/missing":        {Err: exit113},
	}}
	got := QueryAgents(context.Background(), r, root, testAgentDir, 501, LaunchdTmux, LaunchdUp, LaunchdWeb, "missing")
	want := []UnitStatus{
		{Unit: LaunchdTmux, File: true, Enabled: "enabled", Active: "active"},
		{Unit: LaunchdUp, File: true, Enabled: "disabled", Active: "inactive"},
		{Unit: LaunchdWeb, File: true, Enabled: "enabled", Active: "active"},
		{Unit: "missing", File: false, Enabled: "not-found", Active: "inactive"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	r.Responses["launchctl print gui/501/"+LaunchdTmux] = execx.Response{Out: []byte("\tlast exit code = 78\n")}
	if got := QueryAgents(context.Background(), r, root, testAgentDir, 501, LaunchdTmux); got[0].Active != "failed" {
		t.Errorf("non-zero exit: %+v", got[0])
	}
}
