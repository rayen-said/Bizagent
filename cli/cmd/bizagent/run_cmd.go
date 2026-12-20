package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/tui"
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
			prompt := strings.Join(args, " ")
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, err := config.Load(homeDir)
			if err != nil {
				return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
			}

			launched, err := daemon.EnsureRunning(cmd.Context(), daemon.EnsureOptions{
				HomeDir:      homeDir,
				AutoStart:    true,
				StartTimeout: 12 * time.Second,
			})
			if err != nil {
				return err
			}
			c := launched.Client

			if err := daemon.SyncCredentials(cmd.Context(), c, cfg, config.NewOSKeyringStore()); err != nil {
				return err
			}

			sid := strings.TrimSpace(sessionID)
			if sid == "" {
				ses, err := c.CreateSession(cmd.Context(), "CLI Run")
				if err != nil {
					return err
				}
				sid = ses.SessionID
			}

			allAttachments := append([]string{}, attachments...)
			allAttachments = append(allAttachments, tui.ExtractLocalAttachments(prompt)...)

			runResp, err := c.StartRun(cmd.Context(), sid, client.CreateRunRequest{
				Prompt:         prompt,
				Attachments:    allAttachments,
				Headless:       headless,
				TierPreference: tier,
			})
			if err != nil {
				return err
			}

			stream, err := c.StreamRunEvents(cmd.Context(), runResp.RunID, 0)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			errOut := cmd.ErrOrStderr()
			for item := range stream {
				if item.Err != nil {
					return item.Err
				}
				env := *item.Envelope
				switch env.Type {
				case "text_delta":
					if p, decErr := client.DecodePayload[client.TextDeltaPayload](env); decErr == nil {
						fmt.Fprint(out, p.Delta)
					}
				case "token_usage":
					if p, decErr := client.DecodePayload[client.TokenUsagePayload](env); decErr == nil {
						fmt.Fprintf(errOut, "\n[usage] %s/%s [%s] tokens=%d cost=$%.4f day=$%.4f/$%.2f\n",
							p.Provider, p.Model, p.Tier, p.TotalTokens, p.RunCostUSD, p.DailySpendUSD, p.DailyCapUSD)
					}
				case "run_failed":
					if p, decErr := client.DecodePayload[client.RunFailedPayload](env); decErr == nil {
						return fmt.Errorf("run failed (%s): %s", p.Code, p.Message)
					}
					return fmt.Errorf("run failed")
				case "run_completed":
					fmt.Fprintln(out)
				}
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&headless, "headless", false, "Run non-interactively for scripts/cron")
	cmd.Flags().StringVar(&tier, "tier", "auto", "Model tier preference (auto, tier_fast, tier_reasoning)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Reuse an existing session ID")
	cmd.Flags().StringArrayVarP(&attachments, "file", "f", nil, "Attach local file path (repeatable)")
	return cmd
}
