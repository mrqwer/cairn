package config

import (
	"slices"
	"testing"
)

func TestSchemaCoversEveryKey(t *testing.T) {
	s := Schema()
	byKey := map[string]Field{}
	for _, f := range s {
		if _, dup := byKey[f.Key]; dup {
			t.Errorf("duplicate field %s", f.Key)
		}
		byKey[f.Key] = f
		if !slices.Contains(Groups, f.Group) {
			t.Errorf("%s: group %q", f.Key, f.Group)
		}
		if f.Group != "Modules" && f.Doc == "" {
			t.Errorf("%s: no doc (the %s form shows one)", f.Key, f.Group)
		}
		if f.Editable != (f.Command != "") && f.Key != "agents.account.<tool>" {
			t.Errorf("%s: editable %v, command %q", f.Key, f.Editable, f.Command)
		}
	}
	for _, k := range Keys() {
		if _, ok := byKey[k]; !ok {
			t.Errorf("known key %s has no field", k)
		}
	}
	for _, m := range ModuleNames {
		if f := byKey["modules."+m]; f.Type != "bool" || f.Module != m || !f.Editable {
			t.Errorf("modules.%s: %+v", m, f)
		}
	}
	want := map[string]Field{
		"agents.max_running":         {Group: "Agents", Type: "int", Default: "4"},
		"agents.route":               {Group: "Agents", Type: "string", Default: "suggest"},
		"agents.auto_switch":         {Group: "Agents", Type: "bool", Default: "false"},
		"agents.notify.min_interval": {Group: "Notifications", Type: "duration", Default: "30s"},
		"ui.web.theme":               {Group: "Web", Type: "string", Default: "dark"},
		"tasks.gate_banned":          {Group: "Agents", Type: "list", Default: ""},
		"host.disk.watch.warn":       {Group: "Modules", Module: "host", Type: "percent", Default: "85%"},
		"host.wip.size_cap":          {Group: "Modules", Module: "host", Type: "size", Default: "500M"},
		"confighub.tools":            {Group: "Modules", Module: "hub", Type: "list"},
		"profile":                    {Group: "General", Type: "string"},
	}
	for k, w := range want {
		f := byKey[k]
		if f.Group != w.Group || f.Module != w.Module || f.Type != w.Type || f.Default != w.Default || !f.Editable {
			t.Errorf("%s: %+v, want %+v", k, f, w)
		}
	}
	if f := byKey["host.disk.cache"]; f.Type != "tables" || f.Editable {
		t.Errorf("host.disk.cache: %+v", f)
	}
	if f, ok := FieldOf("agents.account.claude"); !ok || f.Editable || f.Command != "cairn account default <tool> <account>" {
		t.Errorf("agents.account.claude: %+v", f)
	}
	if _, ok := FieldOf("modules.nope"); ok {
		t.Error("modules.nope has a field")
	}
	if s[0].Group != "General" || s[len(s)-1].Group != "Modules" {
		t.Errorf("order: %s first, %s last", s[0].Key, s[len(s)-1].Key)
	}
}

func TestLiteral(t *testing.T) {
	f := func(k string) Field { x, _ := FieldOf(k); return x }
	for _, c := range []struct {
		key, raw, want string
		bad            bool
	}{
		{"agents.max_running", "2", "2", false},
		{"agents.max_running", "two", "", true},
		{"agents.notify.enabled", "false", "false", false},
		{"agents.notify.enabled", "nah", "", true},
		{"tasks.gate_banned", " a, b ,,", "['a', 'b']", false},
		{"ui.web.theme", "auto", "'auto'", false},
		{"ui.web.theme", "pink", "", true},
		{"tasks.diff_viewer", `it's "q"`, `"it's \"q\""`, false},
		{"agents.notify.min_interval", "1min", "'1min'", false},
	} {
		got, err := Literal(f(c.key), c.raw)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%s %q: %q %v", c.key, c.raw, got, err)
		}
	}
}
