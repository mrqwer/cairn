package hubcli

import (
	"fmt"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// NewHubCmd is `hub`: run a team hub, invite and remove members, join one.
func NewHubCmd(env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hub",
		Short: "Team hub for handoffs: serve, invite, join, members, status",
	}
	cmd.AddCommand(newServeCmd(), newInviteCmd(env), newRemoveCmd(), newJoinCmd(env), newMembersCmd(env), newStatusCmd(env), newTokenCmd(env))
	return cmd
}

func newServeCmd() *cobra.Command {
	var c hub.Config
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the hub (TLS from --cert/--key, or --behind-proxy on loopback, or --insecure-http)",
		Example: `  hub serve --data /srv/cairn-hub --listen :8740 --cert hub.crt --key hub.key
  hub serve --data /srv/cairn-hub --behind-proxy          # nginx/caddy/tailscale serve in front
  hub serve --data ./hub --insecure-http --listen :8740   # trusted LAN or tests only`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if c.Listen == "" {
				c.Listen = ":8740"
				if c.BehindProxy {
					c.Listen = "127.0.0.1:8740"
				}
			}
			c.Log = cmd.ErrOrStderr()
			return hub.Serve(cmd.Context(), c)
		},
	}
	f := cmd.Flags()
	f.StringVar(&c.Listen, "listen", "", "address to listen on (default :8740; 127.0.0.1:8740 with --behind-proxy)")
	f.StringVar(&c.Data, "data", "", "directory of the hub's files (required)")
	f.StringVar(&c.Cert, "cert", "", "TLS certificate file (PEM)")
	f.StringVar(&c.Key, "key", "", "TLS key file (PEM)")
	f.BoolVar(&c.InsecureHTTP, "insecure-http", false, "serve plain HTTP: tokens travel in clear (trusted LAN or tests only)")
	f.BoolVar(&c.BehindProxy, "behind-proxy", false, "plain HTTP on loopback for a TLS reverse proxy on this machine")
	_ = cmd.MarkFlagRequired("data")
	return cmd
}

func newInviteCmd(env Env) *cobra.Command {
	var data, role string
	cmd := &cobra.Command{
		Use:     "invite NAME",
		Short:   "Invite a member: prints a one-time join code (24 h); run on the hub machine",
		Example: `  hub invite fay --role frontend --data /srv/cairn-hub`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := hub.CheckData(data); err != nil {
				return err
			}
			code, err := hub.Invite(data, args[0], role, time.Now())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "join code for %s (%s), valid 24 h, one use: %s\non their machine: %s hub join <hub url> %s\n",
				args[0], role, code, env.prog(), code)
			return err
		},
	}
	cmd.Flags().StringVar(&data, "data", "", "the hub's data directory (required)")
	cmd.Flags().StringVar(&role, "role", "other", "role: backend, frontend, qa, other or your own")
	_ = cmd.MarkFlagRequired("data")
	return cmd
}

func newRemoveCmd() *cobra.Command {
	var data string
	cmd := &cobra.Command{
		Use:   "remove NAME",
		Short: "Remove a member (their tokens stop working) or a pending invite; run on the hub machine",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := hub.CheckData(data); err != nil {
				return err
			}
			if err := hub.Remove(data, args[0]); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "removed %s; their handoffs stay\n", args[0])
			return err
		},
	}
	cmd.Flags().StringVar(&data, "data", "", "the hub's data directory (required)")
	_ = cmd.MarkFlagRequired("data")
	return cmd
}

func newJoinCmd(env Env) *cobra.Command {
	var ca string
	cmd := &cobra.Command{
		Use:   "join URL CODE",
		Short: "Join a hub with the code from hub invite; stores this member's tokens",
		Example: `  hub join https://hub.example.com:8740 ABCDE-FGHIJ
  hub join https://10.0.0.5:8740 ABCDE-FGHIJ --ca hub-ca.pem   # a self-signed or company CA`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, plain, err := checkURL(args[0])
			if err != nil {
				return err
			}
			state, err := env.StateDir()
			if err != nil {
				return err
			}
			if plain {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s is plain http: your token travels in clear (fine on a trusted LAN only)\n", u)
			}
			if ca != "" {
				if ca, err = filepath.Abs(ca); err != nil {
					return err
				}
			}
			hc, err := httpClient(ca)
			if err != nil {
				return err
			}
			c := &client.Client{URL: u, HTTP: hc}
			member, role, person, agent, err := c.Join(cmd.Context(), args[1])
			if err != nil {
				return err
			}
			if err := SaveToken(state, Token{URL: u, Member: member, Role: role, Person: person, Agent: agent, CA: ca, Joined: time.Now().UTC()}); err != nil {
				return err
			}
			if env.SetURL != nil {
				if err := env.SetURL(cmd, u); err != nil {
					return fmt.Errorf("joined, but hub.url was not saved: %w", err)
				}
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "joined %s as %s (%s); agent token in %s, person token in %s\n", u, sl(member), sl(role), TokenPath(state), PersonStore(state))
			return err
		},
	}
	cmd.Flags().StringVar(&ca, "ca", "", "PEM file of the CA that signed the hub's certificate (self-signed or company CA); kept for later calls")
	return cmd
}

func newMembersCmd(env Env) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "members",
		Short: "List the hub's members",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := env.Client(false)
			if err != nil {
				return err
			}
			ms, err := c.Members(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd, ms)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			for _, m := range ms {
				_, _ = fmt.Fprintf(tw, "%s\t%s\tjoined %s\n", sl(m.Name), sl(m.Role), m.Joined.Local().Format("2006-01-02"))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func newStatusCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the joined hub, who you are there and whether it answers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, t, err := env.Client(false)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "hub     %s\nmember  %s (%s)\n", t.URL, sl(t.Member), sl(t.Role))
			if state, err := env.StateDir(); err == nil {
				_, _ = fmt.Fprintf(out, "person token  %s\n", PersonStore(state))
			}
			if t.CA != "" {
				_, _ = fmt.Fprintf(out, "trusts CA     %s\n", t.CA)
			}
			me, err := c.Me(cmd.Context())
			if err != nil {
				return fmt.Errorf("hub unreachable: %w", err)
			}
			inbox, err := c.List(cmd.Context(), "inbox")
			if err != nil {
				return err
			}
			waiting := 0
			for _, v := range inbox {
				if v.WaitingOn == me.Member {
					waiting++
				}
			}
			_, err = fmt.Fprintf(out, "status  ok\ninbox   %d open, %d waiting on you\n", len(inbox), waiting)
			return err
		},
	}
}

func newTokenCmd(env Env) *cobra.Command {
	var to string
	cmd := &cobra.Command{
		Use:   "token --store file|keychain",
		Short: "Move your person token between the OS keychain and token.json (for SSH and headless use)",
		Long: `Moves the person token. The keychain needs a desktop session; over SSH, from cron or a
headless tmux it is out of reach. --store file keeps the token in token.json (0600) instead: any
program running as you, agents with a shell included, can read it there. Run --store file in the
desktop session, while the keychain is reachable.`,
		Example: `  hub token --store file       # before working over SSH
  hub token --store keychain   # back to the keychain`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			state, err := env.StateDir()
			if err != nil {
				return err
			}
			where, err := StorePerson(state, to)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "person token now in %s\n", where)
			return err
		},
	}
	cmd.Flags().StringVar(&to, "store", "", "where to keep the person token: file or keychain (required)")
	_ = cmd.MarkFlagRequired("store")
	return cmd
}

// who is "member" or "member (agent)".
func who(member string, agent bool) string {
	if agent {
		return sl(member) + " (agent)"
	}
	return sl(member)
}

func plural(n int, s string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, s)
	}
	return fmt.Sprintf("%d %ss", n, s)
}
