package cli

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/web"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// newWebPairCmd is cairn web pair: a one-time code that signs a phone in.
func newWebPairCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pair",
		Short: "Print a one-time 6-digit code that signs a browser in (5 minutes, 5 tries)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			_, _, origin, err := configWeb(dirs)
			if err != nil {
				return err
			}
			return printPair(cmd.OutOrStdout(), dirs, origin)
		},
	}
}

// printPair makes a pairing code and prints it with the URL to open.
func printPair(out io.Writer, dirs xdg.Dirs, origin string) error {
	code, err := web.NewPairCode()
	if err != nil {
		return err
	}
	if err := web.WritePair(dirs, code, time.Now()); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "pairing code: %s %s (%d minutes)\n", code[:3], code[3:], int(web.PairTTL/time.Minute))
	if origin != "" {
		_, _ = fmt.Fprintf(out, "open %s and enter it\n", origin)
	}
	return nil
}
