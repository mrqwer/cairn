package cli

import (
	"runtime/debug"
	"testing"
)

// TestBuildVersion: the -ldflags version wins; a go install build reports
// its module version; a plain go build its commit.
func TestBuildVersion(t *testing.T) {
	vcs := func(rev, modified string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: "(devel)"},
			Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: rev}, {Key: "vcs.modified", Value: modified}}}
	}
	for _, tc := range []struct {
		ld   string
		info *debug.BuildInfo
		want string
	}{
		{"v3.0.0", vcs("0123456789abcdef", "true"), "v3.0.0"},
		{"dev", &debug.BuildInfo{Main: debug.Module{Version: "v3.1.0"}}, "v3.1.0"},
		{"dev", vcs("0123456789abcdef", "false"), "dev-0123456789ab"},
		{"dev", vcs("0123456789abcdef", "true"), "dev-0123456789ab-dirty"},
		{"dev", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "dev"},
		{"dev", nil, "dev"},
	} {
		if got := buildVersion(tc.ld, tc.info); got != tc.want {
			t.Errorf("%q %+v: %q, want %q", tc.ld, tc.info, got, tc.want)
		}
	}
	out, err := runDoctor(t, "--version")
	if err != nil || out != "cairn "+buildVersion(Version, readBuildInfo())+"\n" {
		t.Fatalf("--version: %q %v", out, err)
	}
}
