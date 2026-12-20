package main

import (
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
		Short: "Manage the local Python PydanticAI daemon",
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Check local daemon health and active runs",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			c, err := client.NewFromHome(homeDir)
			if err != nil {
				fmt.Fprintln(cmd.OutOrStdout(), "Daemon is not running.")
				return nil
			}
			health, err := c.Health(cmd.Context())
			if err != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "Daemon unreachable: %v\n", err)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Status: %s | PID: %d | Uptime: %ds | Active Runs: %d | Endpoint: %s\n",
				health.Status, health.PID, health.UptimeSec, health.ActiveRuns, c.Descriptor().Endpoint)
			fmt.Fprintf(cmd.OutOrStdout(), "Spend: daily $%.4f / $%.2f | monthly $%.4f / $%.2f\n",
				health.Spend.DailySpendUSD, health.Spend.DailyCapUSD, health.Spend.MonthlySpendUSD, health.Spend.MonthlyCapUSD)
			return nil
		},
	}

	startCmd := &cobra.Command{
		Use:   "start",
		Short: "Start the local PydanticAI daemon if not already running",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			launched, err := daemon.EnsureRunning(cmd.Context(), daemon.EnsureOptions{
				HomeDir:      homeDir,
				AutoStart:    true,
				StartTimeout: 12 * time.Second,
			})
			if err != nil {
				return err
			}
			if launched.Started {
				fmt.Fprintf(cmd.OutOrStdout(), "Started bizagent daemon (%s).\n", launched.Client.Descriptor().Endpoint)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "bizagent daemon already running (%s).\n", launched.Client.Descriptor().Endpoint)
			}
			return nil
		},
	}

	var forceStop bool
	stopCmd := &cobra.Command{
		Use:   "stop",
		Short: "Gracefully stop the local PydanticAI daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			c, err := client.NewFromHome(homeDir)
			if err != nil {
				fmt.Fprintln(cmd.OutOrStdout(), "Daemon is not running.")
				return nil
			}
			if _, err := c.Shutdown(cmd.Context(), forceStop); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Shutdown requested.")
			return nil
		},
	}
	stopCmd.Flags().BoolVar(&forceStop, "force", false, "Force shutdown even if runs are active")

	daemonCmd.AddCommand(statusCmd, startCmd, stopCmd)
	return daemonCmd
}
