package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newRunCmd(rootOpts *RootOptions) *cobra.Command {
	var (
		headless    bool
		tier        string
		sessionID   string
		attachments []string
	)

	cmd := &cobra.Command{
		Use:   "run [prompt]",
		Short: "Execute a prompt against the local PydanticAI daemon",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = rootOpts
			_ = headless
			_ = tier
			_ = sessionID
			_ = attachments
			return fmt.Errorf("daemon run client will be wired in A1.7")
		},
	}

	cmd.Flags().BoolVar(&headless, "headless", false, "Run non-interactively for scripts/cron")
	cmd.Flags().StringVar(&tier, "tier", "auto", "Model tier preference (auto, tier_fast, tier_reasoning)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Reuse an existing session ID")
	cmd.Flags().StringArrayVarP(&attachments, "file", "f", nil, "Attach local file path (repeatable)")
	return cmd
}
