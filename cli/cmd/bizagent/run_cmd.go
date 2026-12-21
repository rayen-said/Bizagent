package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/tui"
)

type runJSONResult struct {
	SessionID string  `json:"session_id"`
	RunID     string  `json:"run_id"`
	Status    string  `json:"status"`
	Provider  string  `json:"provider"`
	Model     string  `json:"model"`
	Tier      string  `json:"tier"`
	Output    string  `json:"output"`
	Tokens    int     `json:"tokens"`
	CostUSD   float64 `json:"cost_usd"`
}

func newRunCmd(rootOpts *RootOptions) *cobra.Command {
	var (
		headless    bool
		jsonOutput  bool
		tier        string
		sessionID   string
		attachments []string
		timeout     time.Duration
	)

	cmd := &cobra.Command{
		Use:   "run [prompt]",
		Short: "Execute a prompt against the local PydanticAI daemon (supports --headless for cron scripts)",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			prompt := strings.TrimSpace(strings.Join(args, " "))
			if prompt == "" {
				rawStdin, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("read prompt from stdin: %w", err)
				}
				prompt = strings.TrimSpace(string(rawStdin))
			}
			if prompt == "" {
				return fmt.Errorf("prompt is required (pass as argument or pipe via stdin)")
			}

			ctx := cmd.Context()
			var cancel context.CancelFunc
			if timeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}

			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, err := config.Load(homeDir)
			if err != nil {
				return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
			}

			launched, err := daemon.EnsureRunning(ctx, daemon.EnsureOptions{
				HomeDir:      homeDir,
				AutoStart:    true,
				StartTimeout: 12 * time.Second,
				KeepDetached: true,
			})
			if err != nil {
				return err
			}
			c := launched.Client

			if err := daemon.SyncCredentials(ctx, c, cfg, config.NewOSKeyringStore()); err != nil {
				return err
			}

			sid := strings.TrimSpace(sessionID)
			if sid == "" {
				title := "CLI Run"
				if headless {
					title = "Headless Cron Run"
				}
				ses, err := c.CreateSession(ctx, title)
				if err != nil {
					return err
				}
				sid = ses.SessionID
			}

			allAttachments := append([]string{}, attachments...)
			allAttachments = append(allAttachments, tui.ExtractLocalAttachments(prompt)...)

			effectiveTier := tier
			if !cmd.Flags().Changed("tier") && cfg.DefaultTier != "" {
				effectiveTier = cfg.DefaultTier
			}
			runResp, err := c.StartRun(ctx, sid, client.CreateRunRequest{
				Prompt:         prompt,
				Attachments:    allAttachments,
				Headless:       headless,
				TierPreference: effectiveTier,
			})
			if err != nil {
				return err
			}

			stream, err := c.StreamRunEvents(ctx, runResp.RunID, 0)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			errOut := cmd.ErrOrStderr()
			var outputBuf strings.Builder
			res := runJSONResult{
				SessionID: sid,
				RunID:     runResp.RunID,
				Status:    "completed",
				Provider:  cfg.Provider,
			}

			for item := range stream {
				if item.Err != nil {
					return item.Err
				}
				env := *item.Envelope
				switch env.Type {
				case "run_started":
					if p, decErr := client.DecodePayload[client.RunStartedPayload](env); decErr == nil {
						res.Provider = p.Provider
						res.Model = p.Model
						res.Tier = p.Tier
					}
				case "text_delta":
					if p, decErr := client.DecodePayload[client.TextDeltaPayload](env); decErr == nil {
						outputBuf.WriteString(p.Delta)
						if !jsonOutput {
							fmt.Fprint(out, p.Delta)
						}
					}
				case "token_usage":
					if p, decErr := client.DecodePayload[client.TokenUsagePayload](env); decErr == nil {
						res.Provider = p.Provider
						res.Model = p.Model
						res.Tier = p.Tier
						res.Tokens = p.TotalTokens
						res.CostUSD = p.RunCostUSD
						if !jsonOutput {
							fmt.Fprintf(errOut, "\n[usage] %s/%s [%s] tokens=%d cost=$%.4f day=$%.4f/$%.2f\n",
								p.Provider, p.Model, p.Tier, p.TotalTokens, p.RunCostUSD, p.DailySpendUSD, p.DailyCapUSD)
						}
					}
				case "spend_warning":
					if p, decErr := client.DecodePayload[client.SpendWarningPayload](env); decErr == nil && !jsonOutput {
						fmt.Fprintf(errOut, "[spend-%s] (%s) %s\n", p.Severity, p.Period, p.Message)
					}
				case "run_failed":
					if p, decErr := client.DecodePayload[client.RunFailedPayload](env); decErr == nil {
						return fmt.Errorf("run failed (%s): %s", p.Code, p.Message)
					}
					return fmt.Errorf("run failed")
				case "run_cancelled":
					return fmt.Errorf("run cancelled")
				case "run_completed":
					if p, decErr := client.DecodePayload[client.RunCompletedPayload](env); decErr == nil && outputBuf.Len() == 0 && p.FinalText != "" {
						outputBuf.WriteString(p.FinalText)
						if !jsonOutput {
							fmt.Fprint(out, p.FinalText)
						}
					}
					if !jsonOutput {
						fmt.Fprintln(out)
					}
				}
			}

			if jsonOutput {
				res.Output = outputBuf.String()
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&headless, "headless", false, "Run non-interactively for scripts/cron (auto-denies Tier 1/2 mutations)")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Emit machine-readable JSON output for scripts/cron")
	cmd.Flags().StringVar(&tier, "tier", "auto", "Model tier preference (auto, tier_fast, tier_reasoning)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Reuse an existing session ID")
	cmd.Flags().StringArrayVarP(&attachments, "file", "f", nil, "Attach local file path (repeatable)")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Optional maximum run duration (e.g. 2m)")
	return cmd
}
