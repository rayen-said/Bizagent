package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newTUICmd(rootOpts *RootOptions) *cobra.Command {
	var sessionID string

	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Launch the interactive Bubble Tea terminal interface",
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = rootOpts
			_ = sessionID
			return fmt.Errorf("TUI daemon wiring will be completed in A1.7")
		},
	}

	cmd.Flags().StringVar(&sessionID, "session", "", "Resume an existing session ID")
	return cmd
}
