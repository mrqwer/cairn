package main

import (
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestExecuteTurnsAPanicIntoOneLine: a panic in a command is one error
// line naming cairn doctor, not a trace; CAIRN_DEBUG lets it through.
func TestExecuteTurnsAPanicIntoOneLine(t *testing.T) {
	t.Setenv("CAIRN_DEBUG", "")
	boom := func() *cobra.Command {
		return &cobra.Command{Use: "x", SilenceErrors: true, SilenceUsage: true, RunE: func(*cobra.Command, []string) error { panic("boom\nsecond line") }}
	}
	err := execute(context.Background(), boom())
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "internal error: boom second line") || !strings.Contains(err.Error(), "cairn doctor") {
		t.Fatalf("err = %v", err)
	}
	t.Setenv("CAIRN_DEBUG", "1")
	defer func() {
		if recover() == nil {
			t.Fatal("CAIRN_DEBUG=1 did not let the panic through")
		}
	}()
	_ = execute(context.Background(), boom())
}
