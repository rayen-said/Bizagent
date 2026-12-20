package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
)

func newDaemonCmd(rootOpts *RootOptions) *cobra.Command {
	daemonCmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the local persistent Python PydanticAI daemon",
	}

	var statusJSON bool
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Check local daemon health and active runs",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			st := daemon.Status(cmd.Context(), homeDir)
			if statusJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(st)
			}
			if !st.Running {
				if st.StaleDescriptor && st.Descriptor != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "Daemon is not running (stale daemon.json for PID %d).\n", st.Descriptor.PID)
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), "Daemon is not running.")
				}
				return nil
			}
			h := st.Health
			fmt.Fprintf(cmd.OutOrStdout(), "Status: %s | PID: %d | Uptime: %ds | Active Runs: %d | Endpoint: %s\n",
				h.Status, h.PID, h.UptimeSec, h.ActiveRuns, st.Descriptor.Endpoint)
			fmt.Fprintf(cmd.OutOrStdout(), "Provider: %s (%s / %s) | Spend: daily $%.4f/$%.2f | monthly $%.4f/$%.2f\n",
				h.Provider, h.Models.TierFast, h.Models.TierReasoning,
				h.Spend.DailySpendUSD, h.Spend.DailyCapUSD, h.Spend.MonthlySpendUSD, h.Spend.MonthlyCapUSD)
			return nil
		},
	}
	statusCmd.Flags().BoolVar(&statusJSON, "json", false, "Output status as JSON")

	var (
		startPort int
		startJSON bool
	)
	startCmd := &cobra.Command{
		Use:   "start",
		Short: "Start the detached local PydanticAI daemon if not already running",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			launched, err := daemon.EnsureRunning(cmd.Context(), daemon.EnsureOptions{
				HomeDir:      homeDir,
				AutoStart:    true,
				Port:         startPort,
				StartTimeout: 15 * time.Second,
				KeepDetached: true,
			})
			if err != nil {
				return err
			}
			if startJSON {
				out := map[string]any{
					"started":  launched.Started,
					"endpoint": launched.Client.Descriptor().Endpoint,
					"pid":      launched.Client.Descriptor().PID,
				}
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(out)
			}
			if launched.Started {
				fmt.Fprintf(cmd.OutOrStdout(), "Started detached bizagent daemon (%s, PID %d).\n",
					launched.Client.Descriptor().Endpoint, launched.Client.Descriptor().PID)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "bizagent daemon already running (%s, PID %d).\n",
					launched.Client.Descriptor().Endpoint, launched.Client.Descriptor().PID)
			}
			return nil
		},
	}
	startCmd.Flags().IntVar(&startPort, "port", 0, "Optional loopback TCP port override")
	startCmd.Flags().BoolVar(&startJSON, "json", false, "Output startup result as JSON")

	var (
		forceStop   bool
		stopTimeout time.Duration
	)
	stopCmd := &cobra.Command{
		Use:   "stop",
		Short: "Gracefully stop the local PydanticAI daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			if err := daemon.StopAndWait(cmd.Context(), homeDir, forceStop, stopTimeout); err != nil {
				var apiErr *client.APIError
				if errors.As(err, &apiErr) && apiErr.Code == "DAEMON_BUSY" {
					return fmt.Errorf("daemon has active background runs; re-run with `bizagent daemon stop --force` to interrupt them")
				}
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "bizagent daemon stopped.")
			return nil
		},
	}
	stopCmd.Flags().BoolVar(&forceStop, "force", false, "Force shutdown even if runs are active")
	stopCmd.Flags().DurationVar(&stopTimeout, "timeout", 5*time.Second, "Maximum wait time for daemon shutdown")

	daemonCmd.AddCommand(statusCmd, startCmd, stopCmd)
	return daemonCmd
}
