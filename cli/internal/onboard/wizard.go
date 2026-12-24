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

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/providers"
)

const manualModelSentinel = "__bizagent_manual_model__"

// DiscoverFunc allows injecting a custom live /models discovery function in tests.
type DiscoverFunc func(ctx context.Context, provider providers.ProviderMeta, apiKey string) ([]string, error)

// Options configures interactive or flag-driven universal BYOK onboarding.
type Options struct {
	HomeDir         string
	Provider        string
	Adapter         string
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
	Registry        *providers.Registry
	DiscoverFn      DiscoverFunc
	Out             io.Writer
}

// Result summarizes what bizagent init persisted and verified.
type Result struct {
	Config             config.Config
	KeyStoredInKeyring bool
	DaemonSynced       bool
	ConnectionTested   bool
	ConnectionOK       bool
	LatencyMS          int
	ConnectionError    string
	DiscoveredModels   []string
}

// FormState binds the interactive Huh? onboarding wizard fields.
type FormState struct {
	Provider       string
	CustomID       string
	CustomName     string
	Adapter        string
	APIKey         string
	BaseURL        string
	FastModel      string
	ReasoningModel string
	DailyCap       string
	MonthlyCap     string
	RunTest        bool
}

// BuildProviderSelectForm builds Step 1 of the Huh? onboarding wizard using the universal provider registry.
func BuildProviderSelectForm(state *FormState, list ...providers.ProviderMeta) *huh.Form {
	if len(list) == 0 {
		list = providers.NewRegistry("").ListProviders(context.Background())
	}
	opts := make([]huh.Option[string], 0, len(list))
	for _, p := range list {
		label := fmt.Sprintf("%s (%s)", p.Name, p.ID)
		if p.ID == "custom" {
			label = "Custom (OpenAI-Compatible)"
		}
		opts = append(opts, huh.NewOption(label, p.ID))
	}
	return huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("Select your BYOK AI provider").
				Description("Search any models.dev provider or choose Custom (OpenAI-Compatible). API keys are stored in the OS keyring.").
				Options(opts...).
				Filtering(true).
				Height(12).
				Value(&state.Provider),
		),
	)
}

// BuildBaseURLForm prompts for base_url (and optional custom provider ID) when custom, ollama, or empty base_url is selected.
func BuildBaseURLForm(state *FormState, isCustom bool) *huh.Form {
	fields := []huh.Field{}
	if isCustom {
		fields = append(fields,
			huh.NewInput().
				Title("Custom provider ID (slug, e.g. lmstudio, vllm, custom)").
				Placeholder("custom").
				Value(&state.CustomID),
			huh.NewInput().
				Title("Display name").
				Placeholder("Custom (OpenAI-Compatible)").
				Value(&state.CustomName),
		)
	}
	placeholder := "https://api.openai.com/v1"
	if state.Provider == "ollama" {
		placeholder = config.DefaultOllamaBaseURL
	}
	fields = append(fields,
		huh.NewInput().
			Title("OpenAI-compatible Base URL").
			Description("For local servers (Ollama, LM Studio, vLLM), use http://127.0.0.1:<port>/v1.").
			Placeholder(placeholder).
			Validate(func(v string) error {
				trimmed := strings.TrimSpace(v)
				if trimmed == "" {
					return errors.New("base_url is required")
				}
				if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
					return errors.New("base_url must start with http:// or https://")
				}
				return nil
			}).
			Value(&state.BaseURL),
	)
	return huh.NewForm(huh.NewGroup(fields...))
}

// BuildAPIKeyForm builds the password-masked API key step (allowing empty key for localhost/127.0.0.1/ollama or saved key).
func BuildAPIKeyForm(state *FormState, allowEmpty bool, existingSaved bool, authErr string) *huh.Form {
	title := fmt.Sprintf("%s API Key", strings.ToUpper(state.Provider))
	desc := "Stored securely in your OS keyring (provider:" + state.Provider + ") — never in config.json."
	if allowEmpty {
		desc = "Optional for local endpoints (localhost / 127.0.0.1 / Ollama). Leave blank if not required."
	} else if existingSaved {
		desc = "Leave blank to keep your existing saved OS keyring key, or enter a new key."
	}
	if strings.TrimSpace(authErr) != "" {
		desc = "ERROR: " + authErr + " — please re-enter your API key."
	}
	return huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title(title).
				Description(desc).
				EchoMode(huh.EchoModePassword).
				Validate(func(v string) error {
					if !allowEmpty && !existingSaved && strings.TrimSpace(v) == "" {
						return errors.New("API key is required for cloud providers")
					}
					return nil
				}).
				Value(&state.APIKey),
		),
	)
}

// BuildModelSelectForm builds searchable model selection forms for reasoning and fast tiers.
func BuildModelSelectForm(state *FormState, models []string, sourceNote string) *huh.Form {
	if len(models) == 0 {
		return huh.NewForm(
			huh.NewGroup(
				huh.NewInput().
					Title("Reasoning / Default model ID").
					Description(sourceNote).
					Validate(func(v string) error {
						if strings.TrimSpace(v) == "" {
							return errors.New("model ID is required")
						}
						return nil
					}).
					Value(&state.ReasoningModel),
				huh.NewInput().
					Title("Fast / Cheap model ID").
					Description("Used automatically for CSV/PDF extraction and summaries.").
					Validate(func(v string) error {
						if strings.TrimSpace(v) == "" {
							return errors.New("model ID is required")
						}
						return nil
					}).
					Value(&state.FastModel),
			),
		)
	}

	opts := make([]huh.Option[string], 0, len(models)+1)
	for _, id := range models {
		opts = append(opts, huh.NewOption(id, id))
	}
	opts = append(opts, huh.NewOption("Enter custom model ID manually...", manualModelSentinel))

	return huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("Reasoning / Default Model").
				Description(sourceNote).
				Options(opts...).
				Filtering(true).
				Height(12).
				Value(&state.ReasoningModel),
			huh.NewSelect[string]().
				Title("Fast / Cheap Model").
				Description("Used automatically for extraction, parsing, and routine summaries.").
				Options(opts...).
				Filtering(true).
				Height(12).
				Value(&state.FastModel),
		),
	)
}

// BuildCredentialsForm constructs a compact credentials/caps Huh? form (retained for unit test compatibility and spend cap confirmation).
func BuildCredentialsForm(state *FormState) *huh.Form {
	fields := []huh.Field{}

	if config.IsLocalEndpoint(state.Provider, state.BaseURL) {
		fields = append(fields,
			huh.NewInput().
				Title("Local Provider Base URL").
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

func buildCapsForm(state *FormState) *huh.Form {
	return huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Daily BYOK spend cap (USD)").
				Validate(validatePositiveFloat).
				Value(&state.DailyCap),
			huh.NewInput().
				Title("Monthly BYOK spend cap (USD)").
				Validate(validatePositiveFloat).
				Value(&state.MonthlyCap),
			huh.NewConfirm().
				Title("Verify provider connectivity against local daemon?").
				Value(&state.RunTest),
		),
	)
}

func validatePositiveFloat(raw string) error {
	val, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || val < 0 {
		return errors.New("enter a valid non-negative USD amount")
	}
	return nil
}

// discoverSpinnerModel runs live model discovery behind a Bubble Tea spinner.
type discoverResultMsg struct {
	models []string
	err    error
}

type discoverSpinnerModel struct {
	spinner spinner.Model
	label   string
	run     func() ([]string, error)
	models  []string
	err     error
	done    bool
}

func (m discoverSpinnerModel) Init() tea.Cmd {
	return tea.Batch(
		m.spinner.Tick,
		func() tea.Msg {
			models, err := m.run()
			return discoverResultMsg{models: models, err: err}
		},
	)
}

func (m discoverSpinnerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case discoverResultMsg:
		m.models = msg.models
		m.err = msg.err
		m.done = true
		return m, tea.Quit
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m discoverSpinnerModel) View() string {
	if m.done {
		return ""
	}
	return fmt.Sprintf(" %s %s\n", m.spinner.View(), m.label)
}

func runDiscoveryWithSpinner(ctx context.Context, fn DiscoverFunc, meta providers.ProviderMeta, apiKey string) ([]string, error) {
	if fn == nil {
		fn = providers.DiscoverModels
	}
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	m := discoverSpinnerModel{
		spinner: sp,
		label:   fmt.Sprintf("Validating API key & discovering live models for %s...", meta.Name),
		run: func() ([]string, error) {
			return fn(ctx, meta, apiKey)
		},
	}
	finalModel, err := tea.NewProgram(m).Run()
	if err != nil {
		// Fall back to direct call if TTY spinner could not initialize.
		return fn(ctx, meta, apiKey)
	}
	res := finalModel.(discoverSpinnerModel)
	return res.models, res.err
}

// RunInteractive launches the universal Huh? onboarding wizard with models.dev registry & live /models discovery.
func RunInteractive(ctx context.Context, opts Options) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	secrets := opts.Secrets
	if secrets == nil {
		secrets = config.NewOSKeyringStore()
	}
	reg := opts.Registry
	if reg == nil {
		reg = providers.NewRegistry(opts.HomeDir)
	}
	discoverFn := opts.DiscoverFn
	if discoverFn == nil {
		discoverFn = providers.DiscoverModels
	}

	providerList := reg.ListProviders(ctx)

	state := &FormState{
		Provider:   "openai",
		DailyCap:   fmt.Sprintf("%.2f", config.DefaultDailyCapUSD),
		MonthlyCap: fmt.Sprintf("%.2f", config.DefaultMonthlyCapUSD),
		RunTest:    !opts.SkipTest,
	}
	if opts.Provider != "" {
		state.Provider = strings.ToLower(strings.TrimSpace(opts.Provider))
	}

	// Step 1: Searchable provider selection
	if err := BuildProviderSelectForm(state, providerList...).Run(); err != nil {
		return nil, err
	}

	meta, ok := reg.GetProvider(ctx, state.Provider)
	if !ok {
		meta = providers.ProviderMeta{
			ID:      state.Provider,
			Name:    config.DefaultDisplayName(state.Provider),
			BaseURL: config.DefaultBaseURLForProvider(state.Provider),
			Adapter: config.InferAdapter(state.Provider, opts.Adapter),
		}
	}
	state.BaseURL = meta.BaseURL
	state.Adapter = meta.Adapter

	// Step 2: Prompt Base URL only for custom, ollama, or providers with empty base_url
	isCustom := state.Provider == "custom" || meta.RequiresCustom
	if isCustom || state.Provider == "ollama" || strings.TrimSpace(state.BaseURL) == "" {
		if isCustom {
			state.CustomID = "custom"
			state.CustomName = "Custom (OpenAI-Compatible)"
		}
		if err := BuildBaseURLForm(state, isCustom).Run(); err != nil {
			return nil, err
		}
		if isCustom {
			slug := strings.ToLower(strings.TrimSpace(state.CustomID))
			if slug == "" {
				slug = "custom"
			}
			state.Provider = slug
			meta.ID = slug
			if strings.TrimSpace(state.CustomName) != "" {
				meta.Name = strings.TrimSpace(state.CustomName)
			}
		}
		meta.BaseURL = strings.TrimSpace(state.BaseURL)
	}

	// Step 3 & 4: Masked API Key + Live Model Discovery with 401/403 retry loop
	allowEmpty := config.IsLocalEndpoint(state.Provider, state.BaseURL)
	existingKey, existingErr := secrets.GetAPIKey(state.Provider)
	hasExisting := existingErr == nil && strings.TrimSpace(existingKey) != ""

	var (
		discovered []string
		sourceNote string
		authErrMsg string
		activeKey  string
	)
	for attempt := 0; attempt < 3; attempt++ {
		state.APIKey = ""
		if err := BuildAPIKeyForm(state, allowEmpty, hasExisting, authErrMsg).Run(); err != nil {
			return nil, err
		}
		activeKey = strings.TrimSpace(state.APIKey)
		if activeKey == "" && hasExisting {
			activeKey = existingKey
		}

		models, dErr := runDiscoveryWithSpinner(ctx, discoverFn, meta, activeKey)
		if dErr == nil && len(models) > 0 {
			discovered = models
			sourceNote = fmt.Sprintf("Discovered %d live models from %s.", len(models), meta.Name)
			break
		}
		if providers.IsAuthError(dErr) {
			authErrMsg = dErr.Error()
			hasExisting = false
			continue
		}
		// 404 / unsupported / network error -> fall back to models.dev cache or manual input
		if len(meta.Models) > 0 {
			discovered = meta.Models
			sourceNote = fmt.Sprintf("Live /models unavailable; showing %d cached models.dev models.", len(meta.Models))
		} else {
			sourceNote = "Live /models unavailable; enter the model ID manually."
		}
		break
	}

	defaults := config.DefaultsForProvider(state.Provider)
	state.FastModel = defaults.Fast
	state.ReasoningModel = defaults.Reasoning
	if len(discovered) > 0 {
		state.ReasoningModel = pickPreferredModel(discovered, defaults.Reasoning)
		state.FastModel = pickPreferredModel(discovered, defaults.Fast)
	}

	if err := BuildModelSelectForm(state, discovered, sourceNote).Run(); err != nil {
		return nil, err
	}
	if state.ReasoningModel == manualModelSentinel || state.FastModel == manualModelSentinel {
		if state.ReasoningModel == manualModelSentinel {
			state.ReasoningModel = ""
		}
		if state.FastModel == manualModelSentinel {
			state.FastModel = ""
		}
		if err := BuildModelSelectForm(state, nil, "Enter custom model IDs:").Run(); err != nil {
			return nil, err
		}
	}

	if err := buildCapsForm(state).Run(); err != nil {
		return nil, err
	}

	daily, _ := strconv.ParseFloat(strings.TrimSpace(state.DailyCap), 64)
	monthly, _ := strconv.ParseFloat(strings.TrimSpace(state.MonthlyCap), 64)

	opts.Provider = state.Provider
	opts.Adapter = meta.Adapter
	opts.APIKey = activeKey
	opts.BaseURL = strings.TrimSpace(state.BaseURL)
	opts.FastModel = strings.TrimSpace(state.FastModel)
	opts.ReasoningModel = strings.TrimSpace(state.ReasoningModel)
	opts.DailyCapUSD = daily
	opts.MonthlyCapUSD = monthly
	opts.SkipTest = !state.RunTest
	opts.Out = out
	opts.Secrets = secrets
	opts.Registry = reg

	res, err := RunNonInteractive(ctx, opts)
	if res != nil {
		res.DiscoveredModels = discovered
	}
	return res, err
}

func pickPreferredModel(models []string, preferred string) string {
	for _, m := range models {
		if strings.EqualFold(m, preferred) {
			return m
		}
	}
	return models[0]
}

// RunNonInteractive validates options, saves BYOK secret to OS keyring (provider:<id>),
// updates multi-provider config.json, pushes credentials to a running daemon, and optionally tests connectivity.
func RunNonInteractive(ctx context.Context, opts Options) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	secrets := opts.Secrets
	if secrets == nil {
		secrets = config.NewOSKeyringStore()
	}

	providerID := strings.ToLower(strings.TrimSpace(opts.Provider))
	if providerID == "" {
		return nil, errors.New("provider is required")
	}

	// Enrich metadata from registry cache/fallback if available (without blocking offline tests).
	reg := opts.Registry
	var meta providers.ProviderMeta
	if reg != nil {
		if found, ok := reg.GetProvider(ctx, providerID); ok {
			meta = found
		}
	}

	baseURL := strings.TrimSpace(opts.BaseURL)
	if baseURL == "" {
		baseURL = meta.BaseURL
	}
	if baseURL == "" {
		baseURL = config.DefaultBaseURLForProvider(providerID)
	}
	adapter := config.InferAdapter(providerID, firstNonEmpty(opts.Adapter, meta.Adapter))
	displayName := firstNonEmpty(meta.Name, config.DefaultDisplayName(providerID))

	key := strings.TrimSpace(opts.APIKey)
	if !config.IsLocalEndpoint(providerID, baseURL) && key == "" {
		return nil, fmt.Errorf("API key is required for provider %q", providerID)
	}

	// Load existing config so previously configured providers are preserved in config.json.
	var cfg config.Config
	if existing, err := config.Load(opts.HomeDir); err == nil && existing != nil {
		cfg = *existing
	}
	if opts.DailyCapUSD > 0 {
		cfg.DailyCapUSD = opts.DailyCapUSD
	}
	if opts.MonthlyCapUSD > 0 {
		cfg.MonthlyCapUSD = opts.MonthlyCapUSD
	}
	cfg.UpsertProvider(providerID, config.ProviderConfig{
		Name:               displayName,
		BaseURL:            baseURL,
		Adapter:            adapter,
		TierFastModel:      strings.TrimSpace(opts.FastModel),
		TierReasoningModel: strings.TrimSpace(opts.ReasoningModel),
	}, true)
	if err := cfg.Normalize(); err != nil {
		return nil, err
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

	fmt.Fprintf(out, "Saved configuration to %s (active provider: %s)\n", config.ConfigPath(opts.HomeDir), cfg.Provider)
	if res.KeyStoredInKeyring {
		fmt.Fprintf(out, "Stored %s BYOK key in OS keyring (%s).\n", cfg.Provider, config.KeyringAccount(cfg.Provider))
	}

	// Push updated credentials to an already-running daemon immediately (without forcing a start unless testing).
	c := opts.DaemonClient
	if c == nil && opts.HomeDir != "" {
		if st := daemon.Status(ctx, opts.HomeDir); st.Running && st.Descriptor != nil {
			if liveClient, cErr := client.NewFromDescriptor(st.Descriptor); cErr == nil {
				c = liveClient
			}
		}
	}
	if c != nil {
		if sErr := daemon.SyncCredentials(ctx, c, &cfg, secrets); sErr == nil {
			res.DaemonSynced = true
		}
	}

	if !opts.SkipTest {
		res.ConnectionTested = true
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
			if sErr := daemon.SyncCredentials(ctx, c, &cfg, secrets); sErr == nil {
				res.DaemonSynced = true
			}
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
		testCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()

		testResp, err := c.TestProvider(testCtx, client.ProviderTestRequest{
			ProviderID: cfg.Provider,
			Provider:   cfg.Provider,
			Adapter:    cfg.Adapter,
			APIKey:     keyPtr,
			BaseURL:    baseURLPtr,
			Model:      &modelName,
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
			res.ConnectionError = strings.TrimSpace(*testResp.Error)
		}
		if testResp.OK {
			fmt.Fprintf(out, "Connection test succeeded (%s / %s, %dms).\n", testResp.Provider, testResp.Model, testResp.LatencyMS)
		} else {
			if res.ConnectionError == "" {
				res.ConnectionError = fmt.Sprintf(
					"probe timed out or returned an empty error for model %q (the model may be rate-limited, quota-restricted, or preview-gated)",
					testResp.Model,
				)
			}
			fmt.Fprintf(out, "Connection test failed (%s): %s\n", testResp.Provider, res.ConnectionError)
			fmt.Fprintf(out, "Tip: Your configuration and OS keyring key were saved. Switch models anytime with `bizagent model set --fast <model_id>` or `/model` inside `bizagent tui`.\n")
		}
	}

	return res, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
