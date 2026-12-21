package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/providers"
)

func syncIfDaemonRunning(cmd *cobra.Command, homeDir string, cfg *config.Config) {
	st := daemon.Status(cmd.Context(), homeDir)
	if !st.Running || st.Descriptor == nil {
		return
	}
	c, err := client.NewFromDescriptor(st.Descriptor)
	if err != nil {
		return
	}
	_ = daemon.SyncCredentials(cmd.Context(), c, cfg, config.NewOSKeyringStore())
}

func newUsageCmd(rootOpts *RootOptions) *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Display BYOK token spend, daily/monthly caps, and active provider usage",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, cfgErr := config.Load(homeDir)
			st := daemon.Status(cmd.Context(), homeDir)

			out := map[string]any{
				"daemon_running": st.Running,
			}
			if cfg != nil {
				out["active_provider"] = cfg.ActiveProvider
				out["tier_fast_model"] = cfg.TierFastModel
				out["tier_reasoning_model"] = cfg.TierReasoningModel
				out["daily_cap_usd"] = cfg.DailyCapUSD
				out["monthly_cap_usd"] = cfg.MonthlyCapUSD
			}
			if st.Running && st.Health != nil {
				out["daily_spend_usd"] = st.Health.Spend.DailySpendUSD
				out["monthly_spend_usd"] = st.Health.Spend.MonthlySpendUSD
				out["daily_cap_usd"] = st.Health.Spend.DailyCapUSD
				out["monthly_cap_usd"] = st.Health.Spend.MonthlyCapUSD
				out["active_runs"] = st.Health.ActiveRuns
				if st.Descriptor != nil {
					if c, cErr := client.NewFromDescriptor(st.Descriptor); cErr == nil {
						if sessions, sErr := c.ListSessions(cmd.Context()); sErr == nil {
							out["sessions_count"] = len(sessions)
						}
					}
				}
			}

			if jsonOutput {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(out)
			}

			if cfgErr != nil && !st.Running {
				return fmt.Errorf("not configured yet (run `bizagent init`): %w", cfgErr)
			}
			w := cmd.OutOrStdout()
			if cfg != nil {
				fmt.Fprintf(w, "Provider: %s (%s) | Fast: %s | Reasoning: %s\n",
					cfg.ActiveProvider, cfg.Adapter, cfg.TierFastModel, cfg.TierReasoningModel)
			}
			if st.Running && st.Health != nil {
				sp := st.Health.Spend
				fmt.Fprintf(w, "Daily Spend:   $%.4f / $%.2f\n", sp.DailySpendUSD, sp.DailyCapUSD)
				fmt.Fprintf(w, "Monthly Spend: $%.4f / $%.2f\n", sp.MonthlySpendUSD, sp.MonthlyCapUSD)
				fmt.Fprintf(w, "Active Runs:   %d (PID %d)\n", st.Health.ActiveRuns, st.Health.PID)
			} else if cfg != nil {
				fmt.Fprintf(w, "Daemon is stopped. Configured caps: daily $%.2f | monthly $%.2f\n",
					cfg.DailyCapUSD, cfg.MonthlyCapUSD)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output usage summary as JSON")
	return cmd
}

func newSettingsCmd(rootOpts *RootOptions) *cobra.Command {
	settingsCmd := &cobra.Command{
		Use:   "settings",
		Short: "View or update local bizagent preferences and BYOK spend caps",
	}

	var showJSON bool
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Show current non-secret bizagent configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, err := config.Load(homeDir)
			if err != nil {
				return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
			}
			if showJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(cfg)
			}
			w := cmd.OutOrStdout()
			tier := cfg.DefaultTier
			if tier == "" {
				tier = "auto"
			}
			fmt.Fprintf(w, "Active Provider:      %s (%s)\n", cfg.ActiveProvider, cfg.Adapter)
			if cfg.BaseURL != "" {
				fmt.Fprintf(w, "Base URL:             %s\n", cfg.BaseURL)
			}
			fmt.Fprintf(w, "Fast Model:           %s\n", cfg.TierFastModel)
			fmt.Fprintf(w, "Reasoning Model:      %s\n", cfg.TierReasoningModel)
			fmt.Fprintf(w, "Default Tier:         %s\n", tier)
			fmt.Fprintf(w, "Daily Spend Cap:      $%.2f\n", cfg.DailyCapUSD)
			fmt.Fprintf(w, "Monthly Spend Cap:    $%.2f\n", cfg.MonthlyCapUSD)
			fmt.Fprintf(w, "ASCII Mode:           %v\n", cfg.NoIcons)
			fmt.Fprintf(w, "Auto Update Check:    %v\n", cfg.AutoUpdateEnabled())
			fmt.Fprintf(w, "Configured Providers: %s\n", strings.Join(cfg.ConfiguredProviderIDs(), ", "))
			return nil
		},
	}
	showCmd.Flags().BoolVar(&showJSON, "json", false, "Output settings as JSON")

	setCmd := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Update a setting (daily-cap, monthly-cap, tier, auto-update, no-icons, provider)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, err := config.Load(homeDir)
			if err != nil {
				return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
			}
			key := strings.ToLower(strings.TrimSpace(args[0]))
			val := strings.TrimSpace(args[1])

			switch key {
			case "daily-cap", "daily_cap", "daily_cap_usd":
				n, pErr := strconv.ParseFloat(strings.TrimPrefix(val, "$"), 64)
				if pErr != nil || n < 0 {
					return fmt.Errorf("invalid daily-cap USD value: %q", val)
				}
				cfg.DailyCapUSD = n
			case "monthly-cap", "monthly_cap", "monthly_cap_usd":
				n, pErr := strconv.ParseFloat(strings.TrimPrefix(val, "$"), 64)
				if pErr != nil || n < 0 {
					return fmt.Errorf("invalid monthly-cap USD value: %q", val)
				}
				cfg.MonthlyCapUSD = n
			case "tier", "default-tier", "default_tier":
				norm, tErr := config.NormalizeTier(val)
				if tErr != nil {
					return tErr
				}
				cfg.DefaultTier = norm
			case "auto-update", "auto_update":
				enabled := strings.EqualFold(val, "on") || strings.EqualFold(val, "true") || val == "1"
				cfg.SetAutoUpdate(enabled)
			case "no-icons", "no_icons":
				cfg.NoIcons = strings.EqualFold(val, "on") || strings.EqualFold(val, "true") || val == "1"
			case "provider", "active-provider", "active_provider":
				if sErr := cfg.SwitchProvider(val); sErr != nil {
					return sErr
				}
			default:
				return fmt.Errorf("unknown setting %q (valid: daily-cap, monthly-cap, tier, auto-update, no-icons, provider)", key)
			}

			if err := config.Save(homeDir, *cfg); err != nil {
				return err
			}
			syncIfDaemonRunning(cmd, homeDir, cfg)
			fmt.Fprintf(cmd.OutOrStdout(), "Updated setting %s = %s.\n", key, val)
			return nil
		},
	}

	settingsCmd.RunE = showCmd.RunE
	settingsCmd.AddCommand(showCmd, setCmd)
	return settingsCmd
}

func newModelCmd(rootOpts *RootOptions) *cobra.Command {
	modelCmd := &cobra.Command{
		Use:   "model",
		Short: "Inspect, discover, or switch models for the active BYOK provider",
	}

	var listJSON bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "Discover live available models for the active provider",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, err := config.Load(homeDir)
			if err != nil {
				return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
			}
			reg := providers.NewRegistry(homeDir)
			meta, ok := reg.GetProvider(cmd.Context(), cfg.ActiveProvider)
			if !ok {
				meta = providers.ProviderMeta{
					ID:      cfg.ActiveProvider,
					Name:    config.DefaultDisplayName(cfg.ActiveProvider),
					BaseURL: cfg.BaseURL,
					Adapter: cfg.Adapter,
				}
			} else if cfg.BaseURL != "" {
				meta.BaseURL = cfg.BaseURL
			}

			apiKey, _ := config.NewOSKeyringStore().GetAPIKey(cfg.ActiveProvider)
			source := "live"
			models, dErr := providers.DiscoverModels(cmd.Context(), meta, apiKey)
			if dErr != nil {
				if len(meta.Models) > 0 {
					models = meta.Models
					source = "models.dev cache"
				} else {
					return dErr
				}
			}
			if listJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{
					"provider": cfg.ActiveProvider,
					"source":   source,
					"models":   models,
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Models for %s (%s, %d found):\n", cfg.ActiveProvider, source, len(models))
			for _, id := range models {
				fmt.Fprintln(cmd.OutOrStdout(), "  "+id)
			}
			return nil
		},
	}
	listCmd.Flags().BoolVar(&listJSON, "json", false, "Output models as JSON")

	var (
		fastFlag      string
		reasoningFlag string
	)
	setCmd := &cobra.Command{
		Use:   "set [model_id]",
		Short: "Set active fast and/or reasoning model IDs for the current provider",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, err := config.Load(homeDir)
			if err != nil {
				return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
			}
			fast := strings.TrimSpace(fastFlag)
			reasoning := strings.TrimSpace(reasoningFlag)
			if len(args) == 1 {
				if fast == "" {
					fast = strings.TrimSpace(args[0])
				}
				if reasoning == "" {
					reasoning = strings.TrimSpace(args[0])
				}
			}
			if fast == "" && reasoning == "" {
				return fmt.Errorf("specify a model ID or --fast / --reasoning flags")
			}
			entry := cfg.Providers[cfg.ActiveProvider]
			if fast != "" {
				entry.TierFastModel = fast
			}
			if reasoning != "" {
				entry.TierReasoningModel = reasoning
			}
			cfg.UpsertProvider(cfg.ActiveProvider, entry, true)
			if err := config.Save(homeDir, *cfg); err != nil {
				return err
			}
			syncIfDaemonRunning(cmd, homeDir, cfg)
			fmt.Fprintf(cmd.OutOrStdout(), "Updated %s models: fast=%s | reasoning=%s\n",
				cfg.ActiveProvider, cfg.TierFastModel, cfg.TierReasoningModel)
			return nil
		},
	}
	setCmd.Flags().StringVar(&fastFlag, "fast", "", "Set fast-tier model ID")
	setCmd.Flags().StringVar(&reasoningFlag, "reasoning", "", "Set reasoning-tier model ID")

	modelCmd.RunE = func(cmd *cobra.Command, args []string) error {
		homeDir, err := config.HomeDir(rootOpts.HomeDir)
		if err != nil {
			return err
		}
		cfg, err := config.Load(homeDir)
		if err != nil {
			return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Active Provider: %s | Fast: %s | Reasoning: %s | Default Tier: %s\n",
			cfg.ActiveProvider, cfg.TierFastModel, cfg.TierReasoningModel, firstNonEmptyStr(cfg.DefaultTier, "auto"))
		return nil
	}
	modelCmd.AddCommand(listCmd, setCmd)
	return modelCmd
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
