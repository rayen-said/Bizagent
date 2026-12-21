package main

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/onboard"
)

func newInitCmd(rootOpts *RootOptions) *cobra.Command {
	var (
		provider       string
		adapter        string
		apiKey         string
		baseURL        string
		fastModel      string
		reasoningModel string
		dailyCap       float64
		monthlyCap     float64
		skipTest       bool
	)

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Run first-time BYOK onboarding wizard and store API key in OS keyring",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			opts := onboard.Options{
				HomeDir:         homeDir,
				Provider:        provider,
				Adapter:         adapter,
				APIKey:          apiKey,
				BaseURL:         baseURL,
				FastModel:       fastModel,
				ReasoningModel:  reasoningModel,
				DailyCapUSD:     dailyCap,
				MonthlyCapUSD:   monthlyCap,
				SkipTest:        skipTest,
				AutoStartDaemon: true,
				Out:             cmd.OutOrStdout(),
			}
			if strings.TrimSpace(provider) != "" {
				_, err = onboard.RunNonInteractive(cmd.Context(), opts)
				return err
			}
			_, err = onboard.RunInteractive(cmd.Context(), opts)
			return err
		},
	}

	cmd.Flags().StringVar(&provider, "provider", "", "BYOK provider ID (e.g. openai, anthropic, google, openrouter, groq, deepseek, ollama, custom)")
	cmd.Flags().StringVar(&adapter, "adapter", "", "Optional runtime adapter override (openai_compatible, anthropic, google)")
	cmd.Flags().StringVar(&apiKey, "api-key", "", "BYOK API key (stored in OS keyring, never in config.json)")
	cmd.Flags().StringVar(&baseURL, "base-url", "", "Optional provider base URL (e.g. Ollama http://127.0.0.1:11434/v1)")
	cmd.Flags().StringVar(&fastModel, "fast-model", "", "Override tier_fast model name")
	cmd.Flags().StringVar(&reasoningModel, "reasoning-model", "", "Override tier_reasoning model name")
	cmd.Flags().Float64Var(&dailyCap, "daily-cap", config.DefaultDailyCapUSD, "Daily BYOK spend cap in USD")
	cmd.Flags().Float64Var(&monthlyCap, "monthly-cap", config.DefaultMonthlyCapUSD, "Monthly BYOK spend cap in USD")
	cmd.Flags().BoolVar(&skipTest, "skip-test", false, "Skip live daemon provider connectivity test")

	return cmd
}
