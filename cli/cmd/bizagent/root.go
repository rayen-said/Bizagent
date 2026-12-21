package main

import (
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/updater"
	"github.com/hermes/bizagent/cli/internal/version"
)

// RootOptions holds persistent CLI flags shared by all subcommands.
type RootOptions struct {
	HomeDir string
	NoIcons bool
}

// NewRootCmd constructs the root Cobra command with init, tui, run, daemon, update, model, usage, and settings subcommands.
func NewRootCmd() *cobra.Command {
	opts := &RootOptions{
		NoIcons: isTruthyEnv("BIZAGENT_NO_ICONS"),
	}
	var (
		runUpdateFlag   bool
		checkUpdateFlag bool
	)

	rootCmd := &cobra.Command{
		Use:          "bizagent",
		Short:        "Terminal-native Small-Business Operations CLI AI Agent",
		Long:         "bizagent connects a local Go CLI/TUI to a persistent Python PydanticAI BYOK daemon.",
		Version:      version.Version,
		SilenceUsage: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			updater.CleanupOldBinary("")
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if runUpdateFlag || checkUpdateFlag {
				return runSelfUpdateCLI(cmd.Context(), updateCLIOptions{
					HomeDir:   opts.HomeDir,
					CheckOnly: checkUpdateFlag && !runUpdateFlag,
					Out:       cmd.OutOrStdout(),
				})
			}
			return cmd.Help()
		},
	}

	rootCmd.PersistentFlags().StringVar(&opts.HomeDir, "home", "", "Override bizagent home directory (default ~/.bizagent or $BIZAGENT_HOME)")
	rootCmd.PersistentFlags().BoolVar(&opts.NoIcons, "no-icons", opts.NoIcons, "Use pure 7-bit ASCII icons and borders")
	rootCmd.Flags().BoolVar(&runUpdateFlag, "update", false, "Automatically download and install the latest bizagent release")
	rootCmd.Flags().BoolVar(&checkUpdateFlag, "check-update", false, "Check whether a newer bizagent release is available")

	rootCmd.AddCommand(
		newInitCmd(opts),
		newTUICmd(opts),
		newRunCmd(opts),
		newDaemonCmd(opts),
		newUpdateCmd(opts),
		newModelCmd(opts),
		newUsageCmd(opts),
		newSettingsCmd(opts),
	)

	return rootCmd
}

func isTruthyEnv(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}
