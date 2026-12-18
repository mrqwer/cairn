package wsdoctor

import (
	"context"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/doctor"
)

func TestHooksCheck(t *testing.T) {
	want := []string{"window-renamed", "session-closed"}
	cmd := `run-shell -b "CAIRN_ORIGIN=tmux /opt/cairn system poke tmux >/dev/null 2>&1 || true"`
	all := map[string]string{"window-renamed": cmd, "session-closed": cmd}
	exists := func(p string) bool { return p == "/opt/cairn" }
	run := func(have map[string]string, ex func(string) bool, fail string) doctor.Result {
		return HooksCheck(have, want, ex, fail).Run(context.Background())
	}
	if r := run(all, exists, ""); r.Status != doctor.OK {
		t.Fatalf("ok: %+v", r)
	}
	if r := run(all, func(string) bool { return false }, ""); r.Status != doctor.Warn || !strings.Contains(r.Evidence, "/opt/cairn, which is missing") {
		t.Fatalf("missing binary: %+v", r)
	}
	if r := run(map[string]string{"window-renamed": cmd}, exists, ""); r.Status != doctor.Warn || !strings.Contains(r.Evidence, "not set: session-closed") {
		t.Fatalf("partial: %+v", r)
	}
	if r := run(nil, exists, "t renames made in tmux not kept:\napi: bad\n"); r.Status != doctor.Warn || !strings.Contains(r.Evidence, "api: bad") {
		t.Fatalf("failures: %+v", r)
	}
}
