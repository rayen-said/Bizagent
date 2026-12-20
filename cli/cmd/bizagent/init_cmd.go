package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newInitCmd(rootOpts *RootOptions) *cobra.Command {
	var (
		provider       string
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
			_ = rootOpts
			_ = provider
			_ = apiKey
			_ = baseURL
			_ = fastModel
			_ = reasoningModel
			_ = dailyCap
			_ = monthlyCap
			_ = skipTest
			return fmt.Errorf("onboarding wizard will be wired in A1.4")
		},
	}

	cmd.Flags().StringVar(&provider, "provider", "", "BYOK provider (openai, anthropic, gemini, ollama)")
	cmd.Flags().StringVar(&apiKey, "api-key", "", "BYOK API key (stored in OS keyring, never in config.json)")
	cmd.Flags().StringVar(&baseURL, "base-url", "", "Optional provider base URL (e.g. Ollama http://127.0.0.1:11434/v1)")
	cmd.Flags().StringVar(&fastModel, "fast-model", "", "Override tier_fast model name")
	cmd.Flags().StringVar(&reasoningModel, "reasoning-model", "", "Override tier_reasoning model name")
	cmd.Flags().Float64Var(&dailyCap, "daily-cap", 5.0, "Daily BYOK spend cap in USD")
	cmd.Flags().Float64Var(&monthlyCap, "monthly-cap", 50.0, "Monthly BYOK spend cap in USD")
	cmd.Flags().BoolVar(&skipTest, "skip-test", false, "Skip live daemon provider connectivity test")

	return cmd
}
