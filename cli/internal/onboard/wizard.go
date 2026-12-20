package onboard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/huh"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
)

// Options configures interactive or flag-driven BYOK onboarding.
type Options struct {
	HomeDir         string
	Provider        string
	APIKey          string
	BaseURL         string
	FastModel       string
	ReasoningModel  string
	DailyCapUSD     float64
	MonthlyCapUSD   float64
	SkipTest        bool
	AutoStartDaemon bool
	Secrets         config.SecretStore
	DaemonClient    *client.Client
	Out             io.Writer
}

// Result summarizes what bizagent init persisted and verified.
type Result struct {
	Config             config.Config
	KeyStoredInKeyring bool
	ConnectionTested   bool
	ConnectionOK       bool
	LatencyMS          int
	ConnectionError    string
}

// FormState binds the interactive Huh? onboarding wizard fields.
type FormState struct {
	Provider       string
	APIKey         string
	BaseURL        string
	FastModel      string
	ReasoningModel string
	DailyCap       string
	MonthlyCap     string
	RunTest        bool
}

// BuildProviderSelectForm builds Step 1 of the Huh? onboarding wizard (provider selection).
func BuildProviderSelectForm(state *FormState) *huh.Form {
	return huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("Select your BYOK LLM provider").
				Description("Your API key will be stored securely in the OS keyring — never in plain text.").
				Options(
					huh.NewOption("OpenAI (gpt-4o-mini / gpt-4o)", "openai"),
					huh.NewOption("Anthropic (Claude Haiku / Sonnet)", "anthropic"),
					huh.NewOption("Google Gemini (2.5 Flash / 2.5 Pro)", "gemini"),
					huh.NewOption("Ollama (Local models — no API key required)", "ollama"),
				).
				Value(&state.Provider),
		),
	)
}

// BuildCredentialsForm builds Step 2 of the Huh? wizard (BYOK key, models, caps, connection test).
func BuildCredentialsForm(state *FormState) *huh.Form {
	fields := []huh.Field{}

	if state.Provider == "ollama" {
		fields = append(fields,
			huh.NewInput().
				Title("Ollama Base URL").
				Placeholder(config.DefaultOllamaBaseURL).
				Value(&state.BaseURL),
		)
	} else {
		fields = append(fields,
			huh.NewInput().
				Title(fmt.Sprintf("%s API Key", strings.ToUpper(state.Provider))).
				Description("Stored in your OS keyring via zalando/go-keyring.").
				EchoMode(huh.EchoModePassword).
				Validate(func(v string) error {
					if strings.TrimSpace(v) == "" {
						return errors.New("API key is required for cloud providers")
					}
					return nil
				}).
				Value(&state.APIKey),
		)
	}

	fields = append(fields,
		huh.NewInput().
			Title("Fast-tier model (CSV/PDF extraction & summaries)").
			Value(&state.FastModel),
		huh.NewInput().
			Title("Reasoning-tier model (reconciliation & deep analysis)").
			Value(&state.ReasoningModel),
		huh.NewInput().
			Title("Daily BYOK spend cap (USD)").
			Validate(validatePositiveFloat).
			Value(&state.DailyCap),
		huh.NewInput().
			Title("Monthly BYOK spend cap (USD)").
			Validate(validatePositiveFloat).
			Value(&state.MonthlyCap),
		huh.NewConfirm().
			Title("Test provider connection against local daemon now?").
			Value(&state.RunTest),
	)

	return huh.NewForm(huh.NewGroup(fields...))
}

func validatePositiveFloat(raw string) error {
	val, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || val < 0 {
		return errors.New("enter a valid non-negative USD amount")
	}
	return nil
}

// RunInteractive launches the Huh? first-run onboarding wizard.
func RunInteractive(ctx context.Context, opts Options) (*Result, error) {
	state := &FormState{
		Provider:   "openai",
		DailyCap:   fmt.Sprintf("%.2f", config.DefaultDailyCapUSD),
		MonthlyCap: fmt.Sprintf("%.2f", config.DefaultMonthlyCapUSD),
		RunTest:    !opts.SkipTest,
	}
	if opts.Provider != "" && config.IsValidProvider(opts.Provider) {
		state.Provider = strings.ToLower(strings.TrimSpace(opts.Provider))
	}

	if err := BuildProviderSelectForm(state).Run(); err != nil {
		return nil, err
	}

	defaults := config.DefaultsForProvider(state.Provider)
	state.FastModel = defaults.Fast
	state.ReasoningModel = defaults.Reasoning
	if state.Provider == "ollama" {
		state.BaseURL = config.DefaultOllamaBaseURL
	}

	if err := BuildCredentialsForm(state).Run(); err != nil {
		return nil, err
	}

	daily, _ := strconv.ParseFloat(strings.TrimSpace(state.DailyCap), 64)
	monthly, _ := strconv.ParseFloat(strings.TrimSpace(state.MonthlyCap), 64)

	opts.Provider = state.Provider
	opts.APIKey = strings.TrimSpace(state.APIKey)
	opts.BaseURL = strings.TrimSpace(state.BaseURL)
	opts.FastModel = strings.TrimSpace(state.FastModel)
	opts.ReasoningModel = strings.TrimSpace(state.ReasoningModel)
	opts.DailyCapUSD = daily
	opts.MonthlyCapUSD = monthly
	opts.SkipTest = !state.RunTest

	return RunNonInteractive(ctx, opts)
}

// RunNonInteractive validates options, saves BYOK secret to OS keyring, saves config.json, and optionally tests connectivity.
func RunNonInteractive(ctx context.Context, opts Options) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	secrets := opts.Secrets
	if secrets == nil {
		secrets = config.NewOSKeyringStore()
	}

	cfg := config.Config{
		Provider:           opts.Provider,
		BaseURL:            strings.TrimSpace(opts.BaseURL),
		TierFastModel:      strings.TrimSpace(opts.FastModel),
		TierReasoningModel: strings.TrimSpace(opts.ReasoningModel),
		DailyCapUSD:        opts.DailyCapUSD,
		MonthlyCapUSD:      opts.MonthlyCapUSD,
	}
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}

	key := strings.TrimSpace(opts.APIKey)
	if cfg.Provider != "ollama" && key == "" {
		return nil, fmt.Errorf("API key is required for provider %q", cfg.Provider)
	}

	res := &Result{Config: cfg}
	if key != "" {
		if err := secrets.SetAPIKey(cfg.Provider, key); err != nil {
			return nil, fmt.Errorf("store API key in OS keyring: %w", err)
		}
		res.KeyStoredInKeyring = true
	}

	if err := config.Save(opts.HomeDir, cfg); err != nil {
		return nil, err
	}

	fmt.Fprintf(out, "Saved configuration to %s\n", config.ConfigPath(opts.HomeDir))
	if res.KeyStoredInKeyring {
		fmt.Fprintf(out, "Stored %s BYOK key in OS keyring.\n", cfg.Provider)
	}

	if !opts.SkipTest {
		res.ConnectionTested = true
		c := opts.DaemonClient
		if c == nil {
			launched, err := daemon.EnsureRunning(ctx, daemon.EnsureOptions{
				HomeDir:      opts.HomeDir,
				AutoStart:    opts.AutoStartDaemon,
				StartTimeout: 12 * time.Second,
			})
			if err != nil {
				res.ConnectionOK = false
				res.ConnectionError = err.Error()
				fmt.Fprintf(out, "Connection test skipped/failed: %s\n", err.Error())
				return res, nil
			}
			c = launched.Client
		}

		var keyPtr *string
		if key != "" {
			keyPtr = &key
		}
		var baseURLPtr *string
		if cfg.BaseURL != "" {
			u := cfg.BaseURL
			baseURLPtr = &u
		}
		modelName := cfg.TierFastModel
		testCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()

		testResp, err := c.TestProvider(testCtx, client.ProviderTestRequest{
			Provider: cfg.Provider,
			APIKey:   keyPtr,
			BaseURL:  baseURLPtr,
			Model:    &modelName,
		})
		if err != nil {
			res.ConnectionOK = false
			res.ConnectionError = err.Error()
			fmt.Fprintf(out, "Connection test error: %s\n", err.Error())
			return res, nil
		}
		res.ConnectionOK = testResp.OK
		res.LatencyMS = testResp.LatencyMS
		if testResp.Error != nil {
			res.ConnectionError = *testResp.Error
		}
		if testResp.OK {
			fmt.Fprintf(out, "Connection test succeeded (%s / %s, %dms).\n", testResp.Provider, testResp.Model, testResp.LatencyMS)
		} else {
			fmt.Fprintf(out, "Connection test failed (%s): %s\n", testResp.Provider, res.ConnectionError)
		}
	}

	return res, nil
}
