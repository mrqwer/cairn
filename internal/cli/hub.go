package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/notify"
	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/hubmcp"
	"github.com/mrqwer/cairn/v4/internal/hub/inbox"
	"github.com/mrqwer/cairn/v4/internal/hub/notifypolicy"
	"github.com/mrqwer/cairn/v4/internal/mcp"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// hubEnv is cairn's side of the shared hub/handoff commands: tokens under the state dir,
// hub.url in cairn.toml (written like cairn settings, so it is undoable).
func hubEnv() hubcli.Env {
	return hubcli.Env{
		Prog: "cairn",
		StateDir: func() (string, error) {
			dirs, err := xdg.Resolve(os.Getenv)
			return dirs.State, err
		},
		URL: func() (string, error) {
			cfg, _, err := loadConfig()
			if err != nil {
				return "", err
			}
			return cfg.Hub.URL, nil
		},
		SetURL: func(cmd *cobra.Command, url string) error {
			return writeSetting(cmd, "hub.url", url, false, nil, false)
		},
		ContractDir: func() (string, error) {
			ws, err := loadWorkspace()
			if err != nil {
				return "", err
			}
			p, err := projectFor(ws, "")
			if err != nil {
				return "", fmt.Errorf("%w (or give the folder: cairn handoff contract ID --save DIR)", err)
			}
			cfg, _, err := loadConfig()
			if err != nil {
				return "", err
			}
			return filepath.Join(p.Root, filepath.FromSlash(cfg.Handoff.ContractDir)), nil
		},
		DefaultMode: func() string {
			cfg, _, err := loadConfig()
			if err != nil {
				return "" // the hub's default; a broken config is reported by every other command
			}
			return cfg.Hub.Mode
		},
		StartWork: startWork,
	}
}

// startWork is cairn handoff work: the board task (once: a second run finds the open one) and
// the agent's first prompt. cairn agent new has no first-prompt option, so it prints the
// prompt and the command that starts the agent; the person pastes the prompt into it.
func startWork(cmd *cobra.Command, w hubcli.Work) error {
	ref, err := boardOf(w.Project)
	if err != nil {
		return err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	var t board.Task
	added := false
	_, err = ref.update(dirs, func(f *board.File) (string, error) {
		for _, x := range f.Tasks {
			if x.Title == w.Title && x.Status != board.Done {
				t = x
				return "handoff work " + ref.label(t.ID), nil // unchanged: nothing is written
			}
		}
		var err error
		t, err = f.Add(w.Title, "", boardNow())
		added = true
		return "handoff work " + ref.label(t.ID), err
	})
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	verb := "added"
	if !added {
		verb = "already on the board:"
	}
	_, _ = fmt.Fprintf(out, "%s %s: %s\n\n", verb, ref.label(t.ID), ui.SafeLine(t.Title))
	_, _ = fmt.Fprintf(out, "%s\n\n", ui.SafeText(w.Prompt))
	start := "cairn agent new " + w.Tool
	if ref.Root == "" {
		start += " --project " + ref.Key
	} else {
		start = "cd " + shellLine([]string{ref.Root}) + " && " + start
	}
	_, err = fmt.Fprintf(out, "Start the agent and paste the prompt above as its first message:\n  %s --name %s\n", start, shellLine([]string{"handoff-" + w.ID}))
	return err
}

// newHubCmds is cairn hub and cairn handoff.
func newHubCmds() []*cobra.Command { return hubcli.NewCmds(hubEnv()) }

// newMCPCmd is cairn mcp: the handoff tools for the agents cairn starts (stdio MCP server,
// agent token). cairn passes it to claude and codex per process once a hub is joined.
func newMCPCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "MCP server (stdio) with the hub handoff tools for agents (draft, inbox, show, reply) and prompts (review-handoff, draft-spec, verify-fix)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return mcp.ServeWith(ctxOf(cmd), cmd.InOrStdin(), cmd.OutOrStdout(), mcp.Options{Tools: hubmcp.Tools(hubEnv()), Prompts: hubmcp.Prompts()})
		},
	}
}

// hubMCPPath is the cairn-owned MCP config file claude reads (--mcp-config): cairn mcp.
func hubMCPPath(dirs xdg.Dirs) string {
	return filepath.Join(dirs.State, "agents", "mcp", "cairn.json")
}

// hubMCPArgs are the adapter's mcp_args for one launch: nil while no hub is joined (no token
// file) or the adapter has none. The config file is rewritten (0600) each time, so it always
// names this cairn binary.
func hubMCPArgs(a adapter.Adapter, dirs xdg.Dirs, self string) ([]string, error) {
	if len(a.MCPArgs) == 0 {
		return nil, nil
	}
	if _, err := os.Stat(hubcli.TokenPath(dirs.State)); err != nil {
		return nil, nil //nolint:nilerr // not joined (or unreadable): no hub tools
	}
	b, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"cairn": map[string]any{"command": self, "args": []string{"mcp"}}}})
	if err != nil {
		return nil, err
	}
	p := hubMCPPath(dirs)
	if err := wsRoot.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	if err := wsRoot.WriteAtomic(p, append(b, '\n'), 0o600); err != nil {
		return nil, err
	}
	return a.MCPArgsFor(p, self)
}

// hubInbox is cairn web's hub inbox: the JSON API behind /api/hub and the event follower whose
// toasts go the way agent notifications do (agents.notify.enabled: desktop; notify.url: push),
// under the same per-minute cap. Digest and quiet hours are read from the settings each time.
func hubInbox(ctx context.Context, dirs xdg.Dirs, errOut io.Writer) *inbox.Inbox {
	return inbox.New(inbox.Options{
		Env:       hubEnv(),
		Drafts:    drafts.ForState(dirs.State),
		StateFile: filepath.Join(dirs.State, "hub", "inbox-state.json"),
		Notify: func() notifypolicy.Config {
			cfg, _, err := loadConfig()
			if err != nil {
				return notifypolicy.Default()
			}
			c, err := notifypolicy.Parse(cfg.Hub.Digest, cfg.Hub.Quiet)
			if err != nil {
				return notifypolicy.Default()
			}
			return c
		},
		Toast: func(title, text string) { hubToast(ctx, dirs, errOut, title, text) },
	})
}

func hubToast(ctx context.Context, dirs xdg.Dirs, errOut io.Writer, title, text string) {
	cfg, _, err := loadConfig()
	if err != nil || !cfg.Agents.Notify.Enabled && cfg.Notify.URL == "" {
		return
	}
	if !noticeAllowed(dirs, cfg.Agents.Notify.MaxPerMinute, time.Now()) {
		_, _ = fmt.Fprintf(errOut, "hub notification held back: more than %d a minute (agents.notify.max_per_minute)\n", cfg.Agents.Notify.MaxPerMinute)
		return
	}
	if cfg.Agents.Notify.Enabled {
		if nf, err := notify.FindNotifier(notifyOS, notifyLookPath); err == nil {
			if err := notify.SendText(ctx, notifyRunner, nf, title, text); err != nil {
				_, _ = fmt.Fprintln(errOut, "notify:", ui.SafeLine(err.Error()))
			}
		}
	}
	if cfg.Notify.URL != "" {
		click := ""
		if cfg.UI.Web.Origin != "" {
			click = strings.TrimRight(cfg.UI.Web.Origin, "/") + "/#/hub"
		}
		if err := notify.PushPlain(ctx, pushClient, cfg.Notify.URL, title, text, click); err != nil {
			_, _ = fmt.Fprintln(errOut, "notify:", ui.SafeLine(err.Error()))
		}
	}
}
