package cli

import (
	"context"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/doctor"
)

// The view's Doctor is doctorResults on the env's tmux server.
func TestViewEnvDoctorUsesSocket(t *testing.T) {
	hostTestEnv(t)
	t.Setenv("TMUX", "")
	t.Setenv("CAIRN_TMUX_SOCKET", "cairn-test-viewenv")
	old := workspaceChecks
	t.Cleanup(func() { workspaceChecks = old })
	var got []string
	workspaceChecks = func(_ context.Context, socket string) ([]doctor.Check, error) {
		got = append(got, socket)
		return []doctor.Check{check{"workspace.x", "X", func(context.Context) doctor.Result {
			return doctor.Result{Status: doctor.Warn, Evidence: "e"}
		}}}, nil
	}
	e, err := viewEnv(NewRootCmd())
	if err != nil {
		t.Fatal(err)
	}
	rs, err := e.Doctor(context.Background(), "workspace")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].ID != "workspace.x" || rs[0].Status != doctor.Warn {
		t.Fatalf("results %+v", rs)
	}
	base, err := baseEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := base.Doctor(context.Background(), "workspace"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "cairn-test-viewenv" || got[1] != "" || e.Socket != "cairn-test-viewenv" {
		t.Fatalf("sockets %q, env socket %q", got, e.Socket)
	}
}
