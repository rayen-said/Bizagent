package main

import (
	"fmt"

	"github.com/spf13/cobra"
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
			_ = rootOpts
			return fmt.Errorf("daemon management will be wired in A1.7")
		},
	}

	startCmd := &cobra.Command{
		Use:   "start",
		Short: "Start the local PydanticAI daemon if not already running",
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = rootOpts
			return fmt.Errorf("daemon management will be wired in A1.7")
		},
	}

	var forceStop bool
	stopCmd := &cobra.Command{
		Use:   "stop",
		Short: "Gracefully stop the local PydanticAI daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = rootOpts
			_ = forceStop
			return fmt.Errorf("daemon management will be wired in A1.7")
		},
	}
	stopCmd.Flags().BoolVar(&forceStop, "force", false, "Force shutdown even if runs are active")

	daemonCmd.AddCommand(statusCmd, startCmd, stopCmd)
	return daemonCmd
}
