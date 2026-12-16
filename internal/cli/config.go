package cli

import (
	"errors"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func loadConfig() (*config.Config, config.Provenance, error) {
	if err := config.CheckEnv(os.Environ()); err != nil {
		return nil, nil, err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, nil, err
	}
	return config.Load(fsx.Root{Dir: "/"}, dirs, os.Getenv)
}

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Inspect cairn configuration"}
	cmd.AddCommand(&cobra.Command{
		Use:   "validate",
		Short: "Validate the merged configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, _, err := loadConfig()
			if err != nil {
				return err
			}
			errs := cfg.Validate()
			for _, e := range errs {
				cmd.PrintErrf("%s: %s\n", e.Key, e.Msg)
			}
			hubOK, err := validateHub(cmd)
			if err != nil {
				return err
			}
			if len(errs) > 0 || !hubOK {
				return errors.New("configuration is invalid")
			}
			cmd.Println("configuration ok")
			return nil
		},
	})
	cmd.AddCommand(newConfigExplainCmd(), newConfigLsCmd(), newConfigMemoryCmd())
	cmd.AddCommand(newConfigInitCmd(), newConfigShowCmd(), newConfigStatusCmd(), newConfigDoctorCmd(),
		newConfigDiffCmd(), newConfigApplyCmd(), newConfigRmCmd(), newConfigReleaseCmd(), newConfigExecCmd(),
		newConfigTrustCmd(), newConfigUntrustCmd(), newConfigAdoptCmd(), newConfigDriftCmd())
	return cmd
}

func newConfigExplainCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "explain [<key>]",
		Short: "Show the effective value of a key (or of every key) and the layer that set it",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := optionalArg(args)
			if strings.HasPrefix(key, "hub.") {
				if asJSON {
					return errors.New("--json does not apply to hub.* keys; run cairn config explain " + view.Safe(key))
				}
				return explainHub(cmd, key)
			}
			cfg, prov, err := loadConfig()
			if err != nil {
				return err
			}
			keys := config.Keys()
			if key != "" {
				// An unknown key is refused with the known ones.
				if _, err := config.Explain(cfg, prov, key); err != nil {
					return err
				}
				keys = []string{key}
			}
			if asJSON {
				out := []view.SettingJSON{}
				for _, k := range keys {
					out = append(out, view.Setting(cfg, prov, k))
				}
				return writeJSON(cmd.OutOrStdout(), out)
			}
			for _, k := range keys {
				line, err := config.Explain(cfg, prov, k)
				if err != nil {
					return err
				}
				if v, _ := cfg.Value(k); view.MaskSetting(k, v) != v {
					line = strings.Replace(line, v, view.MaskSetting(k, v), 1)
				}
				if key == "" {
					line = k + "  " + line
				}
				cmd.Println(line)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the settings as JSON")
	return cmd
}
