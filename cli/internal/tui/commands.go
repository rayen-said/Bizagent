package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/providers"
	"github.com/hermes/bizagent/cli/internal/theme"
	"github.com/hermes/bizagent/cli/internal/updater"
	"github.com/hermes/bizagent/cli/internal/version"
)

// SlashCommandSpec describes an internal TUI slash command for `/help` and live `/` autocomplete.
type SlashCommandSpec struct {
	Name        string
	Usage       string
	Description string
}

// SlashCommands lists all built-in internal TUI commands.
var SlashCommands = []SlashCommandSpec{
	{Name: "/help", Usage: "/help", Description: "Show all internal TUI commands and keybindings"},
	{Name: "/model", Usage: "/model [fast|reasoning] [<model_id>]", Description: "Switch active model (opens live model picker if no args)"},
	{Name: "/tier", Usage: "/tier [auto|fast|reasoning]", Description: "View or change default model tier routing"},
	{Name: "/connect", Usage: "/connect [provider_id]", Description: "Connect or switch BYOK AI providers (models.dev / custom)"},
	{Name: "/usage", Usage: "/usage", Description: "Show token usage, context %, and daily/monthly BYOK spend"},
	{Name: "/settings", Usage: "/settings [show|daily-cap|monthly-cap|tier|icons|auto-update]", Description: "Open settings editor or update spend caps & preferences"},
	{Name: "/status", Usage: "/status", Description: "Show CLI version and live local daemon health"},
	{Name: "/new", Usage: "/new [title]", Description: "Start a new chat session"},
	{Name: "/sessions", Usage: "/sessions", Description: "List recent saved sessions"},
	{Name: "/session", Usage: "/session <session_id>", Description: "Switch to an existing session"},
	{Name: "/clear", Usage: "/clear", Description: "Clear visible conversation history"},
	{Name: "/update", Usage: "/update [--check]", Description: "Check for or install the latest bizagent release"},
	{Name: "/quit", Usage: "/quit", Description: "Exit TUI (detached local daemon keeps running)"},
}

// FilterSlashCommands returns slash commands matching the typed prefix (e.g. "/mo" -> ["/model"]).
func FilterSlashCommands(input string) []SlashCommandSpec {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "/") {
		return nil
	}
	parts := strings.Fields(trimmed)
	prefix := strings.ToLower(parts[0])
	if len(parts) > 1 {
		return nil
	}
	out := make([]SlashCommandSpec, 0, len(SlashCommands))
	for _, spec := range SlashCommands {
		if strings.HasPrefix(spec.Name, prefix) {
			out = append(out, spec)
		}
	}
	return out
}

type usageReportMsg struct {
	health  *client.HealthResponse
	session *client.SessionDetail
	err     error
}

type statusReportMsg struct {
	health *client.HealthResponse
	err    error
}

type newSessionResultMsg struct {
	session *client.SessionSummary
	err     error
}

type sessionsListResultMsg struct {
	sessions []client.SessionSummary
	err      error
}

type switchSessionResultMsg struct {
	detail *client.SessionDetail
	err    error
}

type updateCheckResultMsg struct {
	info    *updater.ReleaseInfo
	startup bool
	err     error
}

type updateApplyResultMsg struct {
	result *updater.UpdateResult
	err    error
}

func (m Model) resolveUpdater() *updater.Updater {
	if m.updater != nil {
		return m.updater
	}
	return updater.New(m.homeDir)
}

func (m Model) checkUpdateStartupCmd() tea.Cmd {
	u := m.resolveUpdater()
	return func() tea.Msg {
		info, err := u.CheckLatestCached(context.Background())
		return updateCheckResultMsg{info: info, startup: true, err: err}
	}
}

func (m Model) handleSlashCommand(raw string) (tea.Model, tea.Cmd) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return m, nil
	}
	cmdName := strings.ToLower(fields[0])
	args := fields[1:]
	argStr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), fields[0]))

	switch cmdName {
	case "/help", "/?":
		m.entries = append(m.entries, ChatEntry{
			Role:    "assistant",
			Content: buildHelpMarkdown(),
		})
		m.refreshViewport()
		return m, nil

	case "/connect":
		return m.handleConnectCommand(argStr)

	case "/model", "/models":
		return m.handleModelCommand(args)

	case "/tier":
		return m.handleTierCommand(args)

	case "/usage", "/cost":
		if m.api == nil {
			m.entries = append(m.entries, ChatEntry{
				Role:    "assistant",
				Content: m.renderUsageMarkdown(nil, nil),
			})
			m.refreshViewport()
			return m, nil
		}
		api := m.api
		sid := m.sessionID
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			h, err := api.Health(ctx)
			var detail *client.SessionDetail
			if sid != "" {
				detail, _ = api.GetSession(ctx, sid)
			}
			return usageReportMsg{health: h, session: detail, err: err}
		}

	case "/settings", "/config":
		return m.handleSettingsCommand(args)

	case "/status":
		if m.api == nil {
			m.entries = append(m.entries, ChatEntry{
				Role:    "system",
				Content: fmt.Sprintf("bizagent v%s | Daemon client not connected.", version.Version),
			})
			m.refreshViewport()
			return m, nil
		}
		api := m.api
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			h, err := api.Health(ctx)
			return statusReportMsg{health: h, err: err}
		}

	case "/new":
		if m.api == nil {
			m.entries = nil
			m.refreshViewport()
			return m, nil
		}
		title := strings.TrimSpace(argStr)
		if title == "" {
			title = "Interactive Session"
		}
		api := m.api
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ses, err := api.CreateSession(ctx, title)
			return newSessionResultMsg{session: ses, err: err}
		}

	case "/sessions":
		if m.api == nil {
			m.entries = append(m.entries, ChatEntry{Role: "system", Content: "Daemon not connected."})
			m.refreshViewport()
			return m, nil
		}
		api := m.api
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			list, err := api.ListSessions(ctx)
			return sessionsListResultMsg{sessions: list, err: err}
		}

	case "/session":
		if len(args) == 0 {
			m.entries = append(m.entries, ChatEntry{
				Role:    "system",
				Content: fmt.Sprintf("Current session: %s (usage: /session <session_id>)", m.sessionID),
			})
			m.refreshViewport()
			return m, nil
		}
		if m.api == nil {
			m.entries = append(m.entries, ChatEntry{Role: "system", Content: "Daemon not connected."})
			m.refreshViewport()
			return m, nil
		}
		api := m.api
		targetID := args[0]
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			detail, err := api.GetSession(ctx, targetID)
			return switchSessionResultMsg{detail: detail, err: err}
		}

	case "/clear":
		m.entries = nil
		m.lastErr = ""
		m.spendWarning = ""
		m.refreshViewport()
		return m, nil

	case "/update":
		checkOnly := false
		tag := ""
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "--check", "-c", "check":
				checkOnly = true
			case "--version", "-v":
				if i+1 < len(args) {
					tag = args[i+1]
					i++
				}
			default:
				if strings.HasPrefix(args[i], "v") {
					tag = args[i]
				}
			}
		}
		u := m.resolveUpdater()
		if checkOnly {
			m.entries = append(m.entries, ChatEntry{Role: "system", Content: "Checking GitHub Releases for bizagent updates..."})
			m.refreshViewport()
			return m, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				info, err := u.CheckLatest(ctx, tag)
				return updateCheckResultMsg{info: info, startup: false, err: err}
			}
		}
		m.entries = append(m.entries, ChatEntry{Role: "system", Content: "Checking and downloading latest bizagent release..."})
		m.refreshViewport()
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			res, err := u.SelfUpdate(ctx, tag)
			return updateApplyResultMsg{result: res, err: err}
		}

	case "/quit", "/exit":
		if m.streamCancel != nil {
			m.streamCancel()
		}
		return m, tea.Quit

	default:
		m.entries = append(m.entries, ChatEntry{
			Role:    "system",
			Content: fmt.Sprintf("Unknown command %q. Type /help to see all internal commands.", cmdName),
		})
		m.refreshViewport()
		return m, nil
	}
}

func (m Model) handleModelCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		provID := strings.TrimSpace(m.provider)
		if provID == "" {
			return m.handleConnectCommand("")
		}
		meta, ok := m.resolveRegistry().GetProvider(context.Background(), provID)
		if !ok {
			meta = providers.ProviderMeta{
				ID:      provID,
				Name:    config.DefaultDisplayName(provID),
				BaseURL: config.DefaultBaseURLForProvider(provID),
				Adapter: config.InferAdapter(provID, ""),
			}
		}
		if m.homeDir != "" {
			if cfg, err := config.Load(m.homeDir); err == nil {
				if pc, exists := cfg.Providers[provID]; exists {
					if pc.BaseURL != "" {
						meta.BaseURL = pc.BaseURL
					}
					if pc.Adapter != "" {
						meta.Adapter = pc.Adapter
					}
					if pc.Name != "" {
						meta.Name = pc.Name
					}
				}
			}
		}
		apiKey, _ := m.resolveSecrets().GetAPIKey(provID)
		modal := NewModelModal(m.theme, meta, apiKey, m.fastModel, m.reasoningModel, m.discoverFn)
		m.modelModal = &modal
		return m, modal.StartCmd()
	}

	fast := m.fastModel
	reasoning := m.reasoningModel
	switch strings.ToLower(args[0]) {
	case "fast", "tier_fast":
		if len(args) < 2 {
			m.entries = append(m.entries, ChatEntry{Role: "system", Content: "Usage: /model fast <model_id>"})
			m.refreshViewport()
			return m, nil
		}
		fast = strings.TrimSpace(args[1])
	case "reasoning", "tier_reasoning":
		if len(args) < 2 {
			m.entries = append(m.entries, ChatEntry{Role: "system", Content: "Usage: /model reasoning <model_id>"})
			m.refreshViewport()
			return m, nil
		}
		reasoning = strings.TrimSpace(args[1])
	default:
		fast = strings.TrimSpace(args[0])
		reasoning = strings.TrimSpace(args[0])
	}
	return m, m.applyModelUpdateCmd(fast, reasoning)
}

func (m Model) applyModelUpdateCmd(fastModel, reasoningModel string) tea.Cmd {
	provID := strings.ToLower(strings.TrimSpace(m.provider))
	homeDir := m.homeDir
	secrets := m.resolveSecrets()
	api := m.api
	dailyCap := m.dailyCapUSD
	monthlyCap := m.monthlyCapUSD

	return func() tea.Msg {
		var cfg config.Config
		if homeDir != "" {
			if loaded, err := config.Load(homeDir); err == nil && loaded != nil {
				cfg = *loaded
			}
		}
		if cfg.ActiveProvider == "" {
			cfg.ActiveProvider = provID
		}
		if provID == "" {
			provID = cfg.ActiveProvider
		}
		existing := cfg.Providers[provID]
		existing.TierFastModel = fastModel
		existing.TierReasoningModel = reasoningModel
		cfg.UpsertProvider(provID, existing, true)
		if cfg.DailyCapUSD <= 0 {
			cfg.DailyCapUSD = dailyCap
		}
		if cfg.MonthlyCapUSD <= 0 {
			cfg.MonthlyCapUSD = monthlyCap
		}
		if err := cfg.Normalize(); err != nil {
			return connectSyncResultMsg{err: err}
		}
		if homeDir != "" {
			if err := config.Save(homeDir, cfg); err != nil {
				return connectSyncResultMsg{err: err}
			}
		}

		if api != nil {
			var keyPtr *string
			if k, err := secrets.GetAPIKey(cfg.Provider); err == nil && strings.TrimSpace(k) != "" {
				keyPtr = &k
			}
			var basePtr *string
			if cfg.BaseURL != "" {
				u := cfg.BaseURL
				basePtr = &u
			}
			f, r := cfg.TierFastModel, cfg.TierReasoningModel
			_, err := api.ConfigureCredentials(context.Background(), client.CredentialsConfigRequest{
				ProviderID:         cfg.Provider,
				Provider:           cfg.Provider,
				Adapter:            cfg.Adapter,
				APIKey:             keyPtr,
				BaseURL:            basePtr,
				TierFastModel:      &f,
				TierReasoningModel: &r,
				DailyCapUSD:        cfg.DailyCapUSD,
				MonthlyCapUSD:      cfg.MonthlyCapUSD,
			})
			if err != nil {
				return connectSyncResultMsg{err: err}
			}
		}
		return connectSyncResultMsg{
			providerID:     cfg.Provider,
			fastModel:      cfg.TierFastModel,
			reasoningModel: cfg.TierReasoningModel,
		}
	}
}

func (m Model) handleTierCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		m.entries = append(m.entries, ChatEntry{
			Role:    "system",
			Content: fmt.Sprintf("Default tier routing: %s (options: /tier auto | /tier fast | /tier reasoning)", m.tierPreference),
		})
		m.refreshViewport()
		return m, nil
	}
	norm, err := config.NormalizeTier(args[0])
	if err != nil {
		m.lastErr = err.Error()
		m.refreshViewport()
		return m, nil
	}
	m.tierPreference = norm
	if norm == "tier_reasoning" && m.reasoningModel != "" {
		m.activeTier = "tier_reasoning"
		m.activeModel = m.reasoningModel
	} else if norm == "tier_fast" && m.fastModel != "" {
		m.activeTier = "tier_fast"
		m.activeModel = m.fastModel
	}
	if m.homeDir != "" {
		if cfg, lErr := config.Load(m.homeDir); lErr == nil && cfg != nil {
			cfg.DefaultTier = norm
			_ = config.Save(m.homeDir, *cfg)
		}
	}
	m.entries = append(m.entries, ChatEntry{
		Role:    "system",
		Content: fmt.Sprintf("Model tier preference set to %s.", norm),
	})
	m.refreshViewport()
	return m, nil
}

func (m Model) handleSettingsCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		modal := NewSettingsModal(m.theme, m.dailyCapUSD, m.monthlyCapUSD, m.tierPreference, m.noIcons, m.autoUpdate)
		m.settingsModal = &modal
		return m, nil
	}

	sub := strings.ToLower(args[0])
	switch sub {
	case "show", "list":
		m.entries = append(m.entries, ChatEntry{
			Role:    "assistant",
			Content: m.renderSettingsMarkdown(),
		})
		m.refreshViewport()
		return m, nil

	case "daily-cap", "daily_cap":
		if len(args) < 2 {
			m.lastErr = "Usage: /settings daily-cap <usd>"
			m.refreshViewport()
			return m, nil
		}
		v, err := strconv.ParseFloat(strings.TrimPrefix(args[1], "$"), 64)
		if err != nil || v < 0 {
			m.lastErr = "Invalid daily cap USD value."
			m.refreshViewport()
			return m, nil
		}
		return m, m.applySettingsCmd(SettingsSavedMsg{
			DailyCapUSD:   v,
			MonthlyCapUSD: m.monthlyCapUSD,
			DefaultTier:   m.tierPreference,
			NoIcons:       m.noIcons,
			AutoUpdate:    m.autoUpdate,
		})

	case "monthly-cap", "monthly_cap":
		if len(args) < 2 {
			m.lastErr = "Usage: /settings monthly-cap <usd>"
			m.refreshViewport()
			return m, nil
		}
		v, err := strconv.ParseFloat(strings.TrimPrefix(args[1], "$"), 64)
		if err != nil || v < 0 {
			m.lastErr = "Invalid monthly cap USD value."
			m.refreshViewport()
			return m, nil
		}
		return m, m.applySettingsCmd(SettingsSavedMsg{
			DailyCapUSD:   m.dailyCapUSD,
			MonthlyCapUSD: v,
			DefaultTier:   m.tierPreference,
			NoIcons:       m.noIcons,
			AutoUpdate:    m.autoUpdate,
		})

	case "tier":
		if len(args) < 2 {
			m.lastErr = "Usage: /settings tier <auto|fast|reasoning>"
			m.refreshViewport()
			return m, nil
		}
		return m.handleTierCommand(args[1:])

	case "icons", "no-icons":
		if len(args) < 2 {
			m.lastErr = "Usage: /settings icons <on|off>"
			m.refreshViewport()
			return m, nil
		}
		v := strings.ToLower(args[1])
		noIcons := m.noIcons
		if sub == "icons" {
			noIcons = (v == "off" || v == "false" || v == "0")
		} else {
			noIcons = (v == "on" || v == "true" || v == "1")
		}
		return m, m.applySettingsCmd(SettingsSavedMsg{
			DailyCapUSD:   m.dailyCapUSD,
			MonthlyCapUSD: m.monthlyCapUSD,
			DefaultTier:   m.tierPreference,
			NoIcons:       noIcons,
			AutoUpdate:    m.autoUpdate,
		})

	case "auto-update", "auto_update":
		if len(args) < 2 {
			m.lastErr = "Usage: /settings auto-update <on|off>"
			m.refreshViewport()
			return m, nil
		}
		v := strings.ToLower(args[1])
		enabled := v == "on" || v == "true" || v == "1"
		return m, m.applySettingsCmd(SettingsSavedMsg{
			DailyCapUSD:   m.dailyCapUSD,
			MonthlyCapUSD: m.monthlyCapUSD,
			DefaultTier:   m.tierPreference,
			NoIcons:       m.noIcons,
			AutoUpdate:    enabled,
		})

	default:
		m.entries = append(m.entries, ChatEntry{
			Role:    "system",
			Content: "Usage: /settings [show | daily-cap <usd> | monthly-cap <usd> | tier <auto|fast|reasoning> | icons <on|off> | auto-update <on|off>]",
		})
		m.refreshViewport()
		return m, nil
	}
}

type settingsAppliedMsg struct {
	saved SettingsSavedMsg
	err   error
}

func (m Model) applySettingsCmd(saved SettingsSavedMsg) tea.Cmd {
	homeDir := m.homeDir
	secrets := m.resolveSecrets()
	api := m.api
	provID := m.provider

	return func() tea.Msg {
		var cfg config.Config
		if homeDir != "" {
			if loaded, err := config.Load(homeDir); err == nil && loaded != nil {
				cfg = *loaded
			}
		}
		if cfg.ActiveProvider == "" {
			cfg.ActiveProvider = provID
		}
		cfg.DailyCapUSD = saved.DailyCapUSD
		cfg.MonthlyCapUSD = saved.MonthlyCapUSD
		cfg.DefaultTier = saved.DefaultTier
		cfg.NoIcons = saved.NoIcons
		cfg.SetAutoUpdate(saved.AutoUpdate)
		if cfg.ActiveProvider != "" {
			if err := cfg.Normalize(); err == nil && homeDir != "" {
				if sErr := config.Save(homeDir, cfg); sErr != nil {
					return settingsAppliedMsg{saved: saved, err: sErr}
				}
			}
		}

		if api != nil && cfg.Provider != "" {
			var keyPtr *string
			if k, err := secrets.GetAPIKey(cfg.Provider); err == nil && strings.TrimSpace(k) != "" {
				keyPtr = &k
			}
			var basePtr *string
			if cfg.BaseURL != "" {
				u := cfg.BaseURL
				basePtr = &u
			}
			f, r := cfg.TierFastModel, cfg.TierReasoningModel
			_, err := api.ConfigureCredentials(context.Background(), client.CredentialsConfigRequest{
				ProviderID:         cfg.Provider,
				Provider:           cfg.Provider,
				Adapter:            cfg.Adapter,
				APIKey:             keyPtr,
				BaseURL:            basePtr,
				TierFastModel:      &f,
				TierReasoningModel: &r,
				DailyCapUSD:        cfg.DailyCapUSD,
				MonthlyCapUSD:      cfg.MonthlyCapUSD,
			})
			if err != nil {
				return settingsAppliedMsg{saved: saved, err: err}
			}
		}
		return settingsAppliedMsg{saved: saved}
	}
}

func (m *Model) applyThemePreference(noIcons bool) {
	m.noIcons = noIcons
	m.theme = theme.New(noIcons)
	m.glamourStyle = theme.GlamourStyle(noIcons, m.darkBackground)
	m.input.Prompt = m.theme.Icons.Prompt + " "
}

func buildHelpMarkdown() string {
	var b strings.Builder
	b.WriteString("### Internal TUI Commands\n\n")
	b.WriteString("| Command | Description |\n| :--- | :--- |\n")
	for _, c := range SlashCommands {
		b.WriteString(fmt.Sprintf("| `%s` | %s |\n", c.Usage, c.Description))
	}
	b.WriteString("\n**Shortcuts:** `Tab` autocomplete `/` command, `Ctrl+B` collapse banner, `PageUp`/`PageDown` scroll, `Esc` cancel run/modal, `Ctrl+C` quit TUI.")
	return b.String()
}

func (m Model) renderUsageMarkdown(health *client.HealthResponse, session *client.SessionDetail) string {
	dailySpend, dailyCap := m.dailySpendUSD, m.dailyCapUSD
	monthlySpend, monthlyCap := m.monthlySpendUSD, m.monthlyCapUSD
	prov, fast, reasoning := m.provider, m.fastModel, m.reasoningModel
	if health != nil {
		dailySpend = health.Spend.DailySpendUSD
		dailyCap = health.Spend.DailyCapUSD
		monthlySpend = health.Spend.MonthlySpendUSD
		monthlyCap = health.Spend.MonthlyCapUSD
		if health.Provider != "" {
			prov = health.Provider
		}
		if health.Models.TierFast != "" {
			fast = health.Models.TierFast
		}
		if health.Models.TierReasoning != "" {
			reasoning = health.Models.TierReasoning
		}
	}
	sessionCost := m.sessionCostUSD
	if session != nil {
		sessionCost = session.TotalCostUSD
	}
	pct := func(spend, capVal float64) float64 {
		if capVal <= 0 {
			return 0
		}
		return (spend / capVal) * 100.0
	}

	var b strings.Builder
	b.WriteString("### Usage & BYOK Spend Summary\n\n")
	b.WriteString("| Metric | Value |\n| :--- | :--- |\n")
	b.WriteString(fmt.Sprintf("| Active Provider | `%s` (fast: `%s`, reasoning: `%s`) |\n", prov, fast, reasoning))
	b.WriteString(fmt.Sprintf("| Routing Tier | `%s` (active: `%s`) |\n", m.tierPreference, m.activeTier))
	b.WriteString(fmt.Sprintf("| Last Run | `%d` tokens ($%.4f) |\n", m.totalTokens, m.runCostUSD))
	b.WriteString(fmt.Sprintf("| Context Window | `%.1f%%` |\n", m.contextPct))
	b.WriteString(fmt.Sprintf("| Current Session Cost | `$%.4f` |\n", sessionCost))
	b.WriteString(fmt.Sprintf("| Daily Spend / Cap | `$%.4f / $%.2f` (%.1f%%) |\n", dailySpend, dailyCap, pct(dailySpend, dailyCap)))
	b.WriteString(fmt.Sprintf("| Monthly Spend / Cap | `$%.4f / $%.2f` (%.1f%%) |\n", monthlySpend, monthlyCap, pct(monthlySpend, monthlyCap)))
	return b.String()
}

func (m Model) renderSettingsMarkdown() string {
	var configured []string
	baseURL := ""
	adapter := ""
	if m.homeDir != "" {
		if cfg, err := config.Load(m.homeDir); err == nil && cfg != nil {
			configured = cfg.ConfiguredProviderIDs()
			baseURL = cfg.BaseURL
			adapter = cfg.Adapter
		}
	}
	iconsMode := "Unicode"
	if m.noIcons {
		iconsMode = "7-bit ASCII (--no-icons)"
	}
	autoUpd := "off"
	if m.autoUpdate {
		autoUpd = "on"
	}

	var b strings.Builder
	b.WriteString("### Current bizagent Settings\n\n")
	b.WriteString("| Setting | Value |\n| :--- | :--- |\n")
	b.WriteString(fmt.Sprintf("| CLI Version | `v%s` |\n", version.Version))
	b.WriteString(fmt.Sprintf("| Active Provider | `%s` (adapter: `%s`) |\n", m.provider, adapter))
	if baseURL != "" {
		b.WriteString(fmt.Sprintf("| Base URL | `%s` |\n", baseURL))
	}
	b.WriteString(fmt.Sprintf("| Fast Model | `%s` |\n", m.fastModel))
	b.WriteString(fmt.Sprintf("| Reasoning Model | `%s` |\n", m.reasoningModel))
	b.WriteString(fmt.Sprintf("| Default Tier | `%s` |\n", m.tierPreference))
	b.WriteString(fmt.Sprintf("| Daily Spend Cap | `$%.2f` |\n", m.dailyCapUSD))
	b.WriteString(fmt.Sprintf("| Monthly Spend Cap | `$%.2f` |\n", m.monthlyCapUSD))
	b.WriteString(fmt.Sprintf("| Icons / Theme | `%s` |\n", iconsMode))
	b.WriteString(fmt.Sprintf("| Auto Update Check | `%s` |\n", autoUpd))
	if len(configured) > 0 {
		b.WriteString(fmt.Sprintf("| Configured Providers | `%s` |\n", strings.Join(configured, ", ")))
	}
	b.WriteString("| API Keys | Stored in native OS keyring (never shown or written to disk) |\n")
	return b.String()
}

func (m Model) renderSlashSuggestions(width int) string {
	matches := FilterSlashCommands(m.input.Value())
	if len(matches) == 0 {
		return ""
	}
	maxItems := 4
	if len(matches) < maxItems {
		maxItems = len(matches)
	}
	parts := make([]string, 0, maxItems)
	for i := 0; i < maxItems; i++ {
		parts = append(parts, fmt.Sprintf("%s (%s)", matches[i].Name, matches[i].Description))
	}
	line := "Commands [Tab to complete]: " + strings.Join(parts, " | ")
	if width > 6 && len(line) > width-2 {
		line = line[:width-5] + "..."
	}
	return m.theme.ToolBadge.Render(line)
}
