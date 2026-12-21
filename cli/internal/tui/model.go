package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/providers"
	"github.com/hermes/bizagent/cli/internal/theme"
	"github.com/hermes/bizagent/cli/internal/updater"
	"github.com/hermes/bizagent/cli/internal/version"
)

// DaemonAPI is the minimal daemon client surface required by the Bubble Tea TUI.
type DaemonAPI interface {
	Health(ctx context.Context) (*client.HealthResponse, error)
	CreateSession(ctx context.Context, title string) (*client.SessionSummary, error)
	ListSessions(ctx context.Context) ([]client.SessionSummary, error)
	GetSession(ctx context.Context, sessionID string) (*client.SessionDetail, error)
	StartRun(ctx context.Context, sessionID string, req client.CreateRunRequest) (*client.CreateRunResponse, error)
	StreamRunEvents(ctx context.Context, runID string, afterSeq int) (<-chan client.StreamItem, error)
	CancelRun(ctx context.Context, runID string) (*client.CancelRunResponse, error)
	SubmitApproval(ctx context.Context, approvalID string, req client.ApprovalDecisionRequest) (*client.ApprovalDecisionResponse, error)
	ConfigureCredentials(ctx context.Context, req client.CredentialsConfigRequest) (*client.CredentialsConfigResponse, error)
}

// ModelOptions configures a Bubble Tea TUI session.
type ModelOptions struct {
	Client              DaemonAPI
	HomeDir             string
	Secrets             config.SecretStore
	Registry            *providers.Registry
	DiscoverFn          ConnectDiscoverFn
	Updater             *updater.Updater
	SessionID           string
	Provider            string
	FastModel           string
	ReasoningModel      string
	DefaultTier         string
	DailyCapUSD         float64
	MonthlyCapUSD       float64
	InitialDailySpend   float64
	InitialMonthlySpend float64
	InitialMessages     []client.MessageRecord
	AttachRunID         string
	NoIcons             bool
	DarkBackground      bool
	AutoUpdate          bool
	EnableUpdateCheck   bool
}

// ChatEntry represents a single rendered turn or status block in the chat viewport.
type ChatEntry struct {
	Role      string // "user", "assistant", "tool", "system"
	Content   string
	Streaming bool
}

type runStartedMsg struct {
	runID  string
	stream <-chan client.StreamItem
}

type sseEventMsg struct {
	envelope client.SSEEnvelope
}

type sseStreamClosedMsg struct {
	err error
}

type runErrMsg struct {
	err error
}

type approvalSubmitResultMsg struct {
	approvalID string
	resp       *client.ApprovalDecisionResponse
	err        error
}

type connectSyncResultMsg struct {
	providerID     string
	fastModel      string
	reasoningModel string
	err            error
}

// Model implements tea.Model for the interactive bizagent TUI.
type Model struct {
	api                 DaemonAPI
	homeDir             string
	secrets             config.SecretStore
	registry            *providers.Registry
	discoverFn          ConnectDiscoverFn
	updater             *updater.Updater
	sessionID           string
	provider            string
	fastModel           string
	reasoningModel      string
	activeModel         string
	activeTier          string
	tierPreference      string
	dailyCapUSD         float64
	monthlyCapUSD       float64
	dailySpendUSD       float64
	monthlySpendUSD     float64
	runCostUSD          float64
	sessionCostUSD      float64
	totalTokens         int
	contextPct          float64
	noIcons             bool
	darkBackground      bool
	autoUpdate          bool
	enableUpdateCheck   bool
	glamourStyle        string
	theme               theme.Theme

	width               int
	height              int
	bannerUserCollapsed bool
	viewport            viewport.Model
	input               textinput.Model

	entries       []ChatEntry
	streaming     bool
	activeRunID   string
	activeStream  <-chan client.StreamItem
	streamCancel  context.CancelFunc
	activeTool    string
	spendWarning  string
	spendAlert    *client.SpendWarningPayload
	lastErr       string
	tier1Modal    *Tier1Modal
	tier2Modal    *Tier2Modal
	connectModal  *ConnectModal
	modelModal    *ModelModal
	settingsModal *SettingsModal
}

// NewModel creates a ready-to-run Bubble Tea TUI model.
func NewModel(opts ModelOptions) Model {
	th := theme.New(opts.NoIcons)
	ti := textinput.New()
	ti.Prompt = th.Icons.Prompt + " "
	ti.Placeholder = "Ask bizagent (e.g. Summarize ./bank_december.csv)..."
	ti.Focus()
	ti.CharLimit = 4096
	ti.Width = 72

	vp := viewport.New(78, 12)
	vp.SetContent("Welcome to bizagent. Enter a prompt below to get started.")

	styleName := theme.GlamourStyle(opts.NoIcons, opts.DarkBackground)

	modelName := opts.FastModel
	if modelName == "" {
		modelName = opts.ReasoningModel
	}
	dailyCap := opts.DailyCapUSD
	if dailyCap <= 0 {
		dailyCap = 5.0
	}
	monthlyCap := opts.MonthlyCapUSD
	if monthlyCap <= 0 {
		monthlyCap = 50.0
	}

	var initEntries []ChatEntry
	for _, rec := range opts.InitialMessages {
		initEntries = append(initEntries, ChatEntry{
			Role:    rec.Role,
			Content: rec.Content,
		})
	}
	streaming := false
	activeRunID := strings.TrimSpace(opts.AttachRunID)
	if activeRunID != "" {
		streaming = true
		initEntries = append(initEntries, ChatEntry{Role: "assistant", Content: "", Streaming: true})
	}

	tierPref, tErr := config.NormalizeTier(opts.DefaultTier)
	if tErr != nil || tierPref == "" {
		tierPref = "auto"
	}
	activeTier := "tier_fast"
	if tierPref == "tier_reasoning" {
		activeTier = "tier_reasoning"
		if opts.ReasoningModel != "" {
			modelName = opts.ReasoningModel
		}
	}

	m := Model{
		api:               opts.Client,
		homeDir:           opts.HomeDir,
		secrets:           opts.Secrets,
		registry:          opts.Registry,
		discoverFn:        opts.DiscoverFn,
		updater:           opts.Updater,
		sessionID:         opts.SessionID,
		provider:          opts.Provider,
		fastModel:         opts.FastModel,
		reasoningModel:    opts.ReasoningModel,
		activeModel:       modelName,
		activeTier:        activeTier,
		tierPreference:    tierPref,
		dailyCapUSD:       dailyCap,
		monthlyCapUSD:     monthlyCap,
		dailySpendUSD:     opts.InitialDailySpend,
		monthlySpendUSD:   opts.InitialMonthlySpend,
		noIcons:           opts.NoIcons,
		darkBackground:    opts.DarkBackground,
		autoUpdate:        opts.AutoUpdate,
		enableUpdateCheck: opts.EnableUpdateCheck,
		glamourStyle:      styleName,
		theme:             th,
		width:             80,
		height:            24,
		viewport:          vp,
		input:             ti,
		entries:           initEntries,
		streaming:         streaming,
		activeRunID:       activeRunID,
	}
	m.relayout()
	m.refreshViewport()
	return m
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{textinput.Blink}
	if m.activeRunID != "" && m.api != nil {
		ctx, cancel := context.WithCancel(context.Background())
		_ = cancel // cancelled on quit/finish via runStartedMsg stream lifecycle
		cmds = append(cmds, attachRunCmd(ctx, m.api, m.activeRunID))
	}
	if m.enableUpdateCheck {
		cmds = append(cmds, m.checkUpdateStartupCmd())
	}
	return tea.Batch(cmds...)
}

// IsStreaming reports whether an agent run is currently streaming.
func (m Model) IsStreaming() bool {
	return m.streaming
}

// IsBannerCollapsed reports whether the ASCII banner is currently collapsed.
func (m Model) IsBannerCollapsed() bool {
	return ShouldCollapseBanner(m.width, m.height, m.bannerUserCollapsed)
}

// LastUsage returns the most recent token/cost telemetry rendered in the status bar.
func (m Model) LastUsage() (tokens int, runCost, sessionCost, dailySpend float64) {
	return m.totalTokens, m.runCostUSD, m.sessionCostUSD, m.dailySpendUSD
}

// HasActiveModal reports whether any interactive modal (Tier 1, Tier 2, /connect, /model, /settings) is open.
func (m Model) HasActiveModal() bool {
	return m.tier1Modal != nil || m.tier2Modal != nil || m.connectModal != nil || m.modelModal != nil || m.settingsModal != nil
}

// HasConnectModal reports whether the interactive /connect switcher modal is open.
func (m Model) HasConnectModal() bool {
	return m.connectModal != nil
}

// HasModelModal reports whether the interactive /model picker modal is open.
func (m Model) HasModelModal() bool {
	return m.modelModal != nil
}

// HasSettingsModal reports whether the interactive /settings modal is open.
func (m Model) HasSettingsModal() bool {
	return m.settingsModal != nil
}

// ActiveProvider returns the currently active provider ID and model shown in the TUI.
func (m Model) ActiveProvider() (string, string) {
	return m.provider, m.activeModel
}

// ActiveModalTier returns 1, 2, or 0 if no HITL modal is open.
func (m Model) ActiveModalTier() int {
	if m.tier1Modal != nil {
		return 1
	}
	if m.tier2Modal != nil {
		return 2
	}
	return 0
}

// ActiveModalError returns any inline verification error shown inside an active HITL modal.
func (m Model) ActiveModalError() string {
	if m.tier2Modal != nil {
		return m.tier2Modal.ErrorMsg()
	}
	if m.tier1Modal != nil {
		return m.tier1Modal.errMsg
	}
	return ""
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.relayout()
		m.refreshViewport()
		return m, nil

	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlC {
			if m.streamCancel != nil {
				m.streamCancel()
			}
			return m, tea.Quit
		}

		// Route all non-Ctrl+C keys to an active modal first.
		if m.tier1Modal != nil {
			updated, cmd := m.tier1Modal.Update(msg)
			m.tier1Modal = &updated
			return m, cmd
		}
		if m.tier2Modal != nil {
			updated, cmd := m.tier2Modal.Update(msg)
			m.tier2Modal = &updated
			return m, cmd
		}
		if m.connectModal != nil {
			updated, cmd := m.connectModal.Update(msg)
			m.connectModal = &updated
			return m, cmd
		}
		if m.modelModal != nil {
			updated, cmd := m.modelModal.Update(msg)
			m.modelModal = &updated
			return m, cmd
		}
		if m.settingsModal != nil {
			updated, cmd := m.settingsModal.Update(msg)
			m.settingsModal = &updated
			return m, cmd
		}

		switch msg.Type {

		case tea.KeyTab:
			if matches := FilterSlashCommands(m.input.Value()); len(matches) > 0 {
				m.input.SetValue(matches[0].Name + " ")
				m.input.CursorEnd()
				return m, nil
			}
			return m, nil

		case tea.KeyCtrlB:
			m.bannerUserCollapsed = !m.bannerUserCollapsed
			m.relayout()
			m.refreshViewport()
			return m, nil

		case tea.KeyEsc:
			if m.streaming && m.api != nil && m.activeRunID != "" {
				runID := m.activeRunID
				api := m.api
				return m, func() tea.Msg {
					_, err := api.CancelRun(context.Background(), runID)
					if err != nil {
						return runErrMsg{err: err}
					}
					return nil
				}
			}
			return m, nil

		case tea.KeyPgUp, tea.KeyPgDown, tea.KeyUp, tea.KeyDown:
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(msg)
			return m, cmd

		case tea.KeyEnter:
			prompt := strings.TrimSpace(m.input.Value())
			if prompt == "" || m.streaming {
				return m, nil
			}
			m.input.SetValue("")
			m.lastErr = ""

			// Handle internal TUI slash commands (/help, /model, /tier, /connect, /usage, /settings, /status, /new, /sessions, /clear, /update, /quit)
			if strings.HasPrefix(prompt, "/") {
				return m.handleSlashCommand(prompt)
			}

			m.spendWarning = ""
			m.spendAlert = nil
			m.entries = append(m.entries, ChatEntry{Role: "user", Content: prompt})
			m.entries = append(m.entries, ChatEntry{Role: "assistant", Content: "", Streaming: true})
			m.streaming = true
			m.refreshViewport()

			if m.api == nil {
				m.streaming = false
				m.lastErr = "daemon client not connected"
				m.refreshViewport()
				return m, nil
			}

			ctx, cancel := context.WithCancel(context.Background())
			m.streamCancel = cancel
			attachments := ExtractLocalAttachments(prompt)
			return m, startRunCmd(ctx, m.api, m.sessionID, prompt, attachments, m.tierPreference)
		}

		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd

	case runStartedMsg:
		m.activeRunID = msg.runID
		m.activeStream = msg.stream
		return m, waitForNextSSE(msg.stream)

	case sseEventMsg:
		m.handleSSEEvent(msg.envelope)
		if msg.envelope.IsTerminal() {
			m.finishStreaming()
			return m, nil
		}
		if m.activeStream != nil {
			return m, waitForNextSSE(m.activeStream)
		}
		return m, nil

	case sseStreamClosedMsg:
		if msg.err != nil {
			m.lastErr = msg.err.Error()
		}
		m.finishStreaming()
		return m, nil

	case ApprovalDecisionMsg:
		if m.api == nil {
			m.lastErr = "daemon client not connected"
			m.tier1Modal = nil
			m.tier2Modal = nil
			m.refreshViewport()
			return m, nil
		}
		if m.tier1Modal != nil {
			m.tier1Modal.SetSubmitting(true)
		}
		if m.tier2Modal != nil {
			m.tier2Modal.SetSubmitting(true)
		}
		return m, submitApprovalCmd(m.api, msg.ApprovalID, msg.Request)

	case approvalSubmitResultMsg:
		if msg.err != nil {
			var apiErr *client.APIError
			if errors.As(msg.err, &apiErr) && apiErr.StatusCode == 403 && m.tier2Modal != nil {
				m.tier2Modal.SetError(apiErr.Message)
				return m, nil
			}
			if m.tier1Modal != nil {
				m.tier1Modal.SetError(msg.err.Error())
				return m, nil
			}
			if m.tier2Modal != nil {
				m.tier2Modal.SetError(msg.err.Error())
				return m, nil
			}
			m.lastErr = msg.err.Error()
			m.refreshViewport()
			return m, nil
		}
		m.tier1Modal = nil
		m.tier2Modal = nil
		m.refreshViewport()
		return m, nil

	case ConnectCancelledMsg:
		m.connectModal = nil
		m.refreshViewport()
		return m, nil

	case ConnectCompletedMsg:
		m.connectModal = nil
		return m, m.applyConnectSelectionCmd(msg)

	case ModelModalCancelledMsg:
		m.modelModal = nil
		m.refreshViewport()
		return m, nil

	case ModelModalCompletedMsg:
		m.modelModal = nil
		return m, m.applyModelUpdateCmd(msg.FastModel, msg.ReasoningModel)

	case SettingsCancelledMsg:
		m.settingsModal = nil
		m.refreshViewport()
		return m, nil

	case SettingsSavedMsg:
		m.settingsModal = nil
		return m, m.applySettingsCmd(msg)

	case settingsAppliedMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("Failed to save settings: %v", msg.err)
		} else {
			m.dailyCapUSD = msg.saved.DailyCapUSD
			m.monthlyCapUSD = msg.saved.MonthlyCapUSD
			m.tierPreference = msg.saved.DefaultTier
			m.autoUpdate = msg.saved.AutoUpdate
			if m.noIcons != msg.saved.NoIcons {
				m.applyThemePreference(msg.saved.NoIcons)
			}
			m.entries = append(m.entries, ChatEntry{
				Role: "system",
				Content: fmt.Sprintf(
					"Settings saved (daily cap $%.2f, monthly cap $%.2f, tier %s, auto-update %v).",
					m.dailyCapUSD, m.monthlyCapUSD, m.tierPreference, m.autoUpdate,
				),
			})
		}
		m.refreshViewport()
		return m, nil

	case connectSyncResultMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("Provider switch failed: %v", msg.err)
		} else {
			m.provider = msg.providerID
			m.fastModel = msg.fastModel
			m.reasoningModel = msg.reasoningModel
			if m.tierPreference == "tier_reasoning" {
				m.activeModel = msg.reasoningModel
				m.activeTier = "tier_reasoning"
			} else {
				m.activeModel = msg.fastModel
				m.activeTier = "tier_fast"
			}
			m.entries = append(m.entries, ChatEntry{
				Role:    "system",
				Content: fmt.Sprintf("Connected provider %s (fast: %s, reasoning: %s).", msg.providerID, msg.fastModel, msg.reasoningModel),
			})
		}
		m.refreshViewport()
		return m, nil

	case usageReportMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("Usage query failed: %v", msg.err)
		} else {
			if msg.health != nil {
				m.dailySpendUSD = msg.health.Spend.DailySpendUSD
				m.dailyCapUSD = msg.health.Spend.DailyCapUSD
				m.monthlySpendUSD = msg.health.Spend.MonthlySpendUSD
				m.monthlyCapUSD = msg.health.Spend.MonthlyCapUSD
			}
			m.entries = append(m.entries, ChatEntry{
				Role:    "assistant",
				Content: m.renderUsageMarkdown(msg.health, msg.session),
			})
		}
		m.refreshViewport()
		return m, nil

	case statusReportMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("Status query failed: %v", msg.err)
		} else if msg.health != nil {
			h := msg.health
			m.entries = append(m.entries, ChatEntry{
				Role: "system",
				Content: fmt.Sprintf(
					"CLI v%s | Daemon: %s (PID %d, uptime %ds, active runs %d, db_ok=%v) | Provider: %s (%s / %s)",
					version.Version, h.Status, h.PID, h.UptimeSec, h.ActiveRuns, h.DBOK,
					h.Provider, h.Models.TierFast, h.Models.TierReasoning,
				),
			})
		}
		m.refreshViewport()
		return m, nil

	case newSessionResultMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("Create session failed: %v", msg.err)
		} else if msg.session != nil {
			m.sessionID = msg.session.SessionID
			m.sessionCostUSD = 0
			m.entries = []ChatEntry{{
				Role:    "system",
				Content: fmt.Sprintf("Started new session %s (%s).", msg.session.SessionID, msg.session.Title),
			}}
		}
		m.refreshViewport()
		return m, nil

	case sessionsListResultMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("List sessions failed: %v", msg.err)
		} else {
			var b strings.Builder
			b.WriteString("### Recent Sessions\n\n| Session ID | Title | Cost |\n| :--- | :--- | ---: |\n")
			for _, s := range msg.sessions {
				marker := ""
				if s.SessionID == m.sessionID {
					marker = " (active)"
				}
				b.WriteString(fmt.Sprintf("| `%s`%s | %s | $%.4f |\n", s.SessionID, marker, s.Title, s.TotalCostUSD))
			}
			b.WriteString("\nUse `/session <session_id>` to switch.")
			m.entries = append(m.entries, ChatEntry{Role: "assistant", Content: b.String()})
		}
		m.refreshViewport()
		return m, nil

	case switchSessionResultMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("Switch session failed: %v", msg.err)
		} else if msg.detail != nil {
			m.sessionID = msg.detail.SessionID
			m.sessionCostUSD = msg.detail.TotalCostUSD
			m.entries = nil
			for _, rec := range msg.detail.Messages {
				m.entries = append(m.entries, ChatEntry{Role: rec.Role, Content: rec.Content})
			}
			m.entries = append(m.entries, ChatEntry{
				Role:    "system",
				Content: fmt.Sprintf("Switched to session %s (%s).", msg.detail.SessionID, msg.detail.Title),
			})
		}
		m.refreshViewport()
		return m, nil

	case updateCheckResultMsg:
		if msg.err != nil {
			if !msg.startup {
				m.lastErr = fmt.Sprintf("Update check failed: %v", msg.err)
				m.refreshViewport()
			}
			return m, nil
		}
		if msg.info != nil && msg.info.UpdateAvailable {
			m.entries = append(m.entries, ChatEntry{
				Role: "system",
				Content: fmt.Sprintf(
					"Update available: v%s -> v%s (run '/update' or 'bizagent --update' to upgrade).",
					msg.info.CurrentVersion, msg.info.LatestVersion,
				),
			})
			m.refreshViewport()
		} else if !msg.startup && msg.info != nil {
			m.entries = append(m.entries, ChatEntry{
				Role:    "system",
				Content: fmt.Sprintf("bizagent is up to date (v%s).", msg.info.CurrentVersion),
			})
			m.refreshViewport()
		}
		return m, nil

	case updateApplyResultMsg:
		if msg.err != nil {
			m.lastErr = fmt.Sprintf("Self-update failed: %v", msg.err)
		} else if msg.result != nil {
			note := msg.result.Message
			if msg.result.Updated {
				note += " Restart bizagent to run the new version."
			}
			m.entries = append(m.entries, ChatEntry{Role: "system", Content: note})
		}
		m.refreshViewport()
		return m, nil

	case runErrMsg:
		m.lastErr = msg.err.Error()
		m.finishStreaming()
		return m, nil
	}

	if m.connectModal != nil {
		updated, cmd := m.connectModal.Update(msg)
		m.connectModal = &updated
		return m, cmd
	}
	if m.modelModal != nil {
		updated, cmd := m.modelModal.Update(msg)
		m.modelModal = &updated
		return m, cmd
	}
	if m.settingsModal != nil {
		updated, cmd := m.settingsModal.Update(msg)
		m.settingsModal = &updated
		return m, cmd
	}

	var vpCmd tea.Cmd
	m.viewport, vpCmd = m.viewport.Update(msg)
	return m, vpCmd
}

func (m *Model) handleSSEEvent(env client.SSEEnvelope) {
	switch env.Type {
	case "run_started":
		if p, err := client.DecodePayload[client.RunStartedPayload](env); err == nil {
			m.provider = p.Provider
			m.activeModel = p.Model
			m.activeTier = p.Tier
		}

	case "text_delta":
		if p, err := client.DecodePayload[client.TextDeltaPayload](env); err == nil {
			m.appendAssistantDelta(p.Delta)
		}

	case "tool_status":
		if p, err := client.DecodePayload[client.ToolStatusPayload](env); err == nil {
			if p.Status == "running" || p.Status == "pending" || p.Status == "awaiting_approval" {
				m.activeTool = fmt.Sprintf("%s (%s)", p.ToolName, p.Status)
			} else {
				m.activeTool = ""
				note := fmt.Sprintf("Tool %s: %s", p.ToolName, p.Status)
				if p.DurationMS != nil {
					note = fmt.Sprintf("%s (%dms)", note, *p.DurationMS)
				}
				m.insertToolNoteBeforeActiveAssistant(note)
			}
		}

	case "token_usage":
		if p, err := client.DecodePayload[client.TokenUsagePayload](env); err == nil {
			m.provider = p.Provider
			m.activeModel = p.Model
			m.activeTier = p.Tier
			m.totalTokens = p.TotalTokens
			m.runCostUSD = p.RunCostUSD
			m.sessionCostUSD = p.SessionCostUSD
			m.dailySpendUSD = p.DailySpendUSD
			if p.DailyCapUSD > 0 {
				m.dailyCapUSD = p.DailyCapUSD
			}
			m.monthlySpendUSD = p.MonthlySpendUSD
			if p.MonthlyCapUSD > 0 {
				m.monthlyCapUSD = p.MonthlyCapUSD
			}
			m.contextPct = p.ContextUtilizationPct
		}

	case "approval_required":
		if p, err := client.DecodePayload[client.ApprovalRequiredPayload](env); err == nil {
			runID := env.RunID
			if runID == "" {
				runID = m.activeRunID
			}
			if p.Tier == 2 {
				modal := NewTier2Modal(runID, p, m.theme)
				m.tier2Modal = &modal
				m.tier1Modal = nil
			} else {
				modal := NewTier1Modal(runID, p, m.theme)
				m.tier1Modal = &modal
				m.tier2Modal = nil
			}
		}

	case "approval_resolved":
		if p, err := client.DecodePayload[client.ApprovalResolvedPayload](env); err == nil {
			if m.tier1Modal != nil && m.tier1Modal.ApprovalID() == p.ApprovalID {
				m.tier1Modal = nil
			}
			if m.tier2Modal != nil && m.tier2Modal.ApprovalID() == p.ApprovalID {
				m.tier2Modal = nil
			}
			m.insertToolNoteBeforeActiveAssistant(
				fmt.Sprintf("HITL %s (audit: %s)", p.Status, p.AuditLogID),
			)
		}

	case "spend_warning":
		if p, err := client.DecodePayload[client.SpendWarningPayload](env); err == nil {
			m.spendWarning = p.Message
			copied := p
			m.spendAlert = &copied
		}

	case "context_compacted":
		if p, err := client.DecodePayload[client.ContextCompactedPayload](env); err == nil {
			if p.ContextWindowTokens > 0 {
				m.contextPct = (float64(p.AfterTokens) / float64(p.ContextWindowTokens)) * 100.0
			}
			m.entries = append(m.entries, ChatEntry{
				Role: "system",
				Content: fmt.Sprintf(
					"Context auto-compacted: %d -> %d tokens (triggered at %.1f%%)",
					p.BeforeTokens, p.AfterTokens, p.TriggerPct,
				),
			})
		}

	case "run_completed":
		if p, err := client.DecodePayload[client.RunCompletedPayload](env); err == nil {
			if p.FinalText != "" {
				m.setFinalAssistantText(p.FinalText)
			}
			if p.UsageSummary.TotalTokens > 0 && m.totalTokens == 0 {
				m.totalTokens = p.UsageSummary.TotalTokens
				m.runCostUSD = p.UsageSummary.RunCostUSD
			}
		}

	case "run_failed":
		if p, err := client.DecodePayload[client.RunFailedPayload](env); err == nil {
			m.lastErr = fmt.Sprintf("%s: %s", p.Code, p.Message)
		}

	case "run_cancelled":
		m.entries = append(m.entries, ChatEntry{Role: "system", Content: "Run cancelled."})
	}

	m.refreshViewport()
}

func (m *Model) appendAssistantDelta(delta string) {
	if len(m.entries) == 0 || m.entries[len(m.entries)-1].Role != "assistant" {
		m.entries = append(m.entries, ChatEntry{Role: "assistant", Content: delta, Streaming: true})
		return
	}
	m.entries[len(m.entries)-1].Content += delta
}

func (m *Model) setFinalAssistantText(finalText string) {
	if len(m.entries) == 0 || m.entries[len(m.entries)-1].Role != "assistant" {
		m.entries = append(m.entries, ChatEntry{Role: "assistant", Content: finalText, Streaming: false})
		return
	}
	m.entries[len(m.entries)-1].Content = finalText
	m.entries[len(m.entries)-1].Streaming = false
}

func (m *Model) insertToolNoteBeforeActiveAssistant(note string) {
	if len(m.entries) > 0 && m.entries[len(m.entries)-1].Role == "assistant" && m.entries[len(m.entries)-1].Streaming {
		last := m.entries[len(m.entries)-1]
		m.entries[len(m.entries)-1] = ChatEntry{Role: "tool", Content: note}
		m.entries = append(m.entries, last)
		return
	}
	m.entries = append(m.entries, ChatEntry{Role: "tool", Content: note})
}

func (m *Model) finishStreaming() {
	m.streaming = false
	m.activeTool = ""
	m.activeStream = nil
	m.tier1Modal = nil
	m.tier2Modal = nil
	if m.streamCancel != nil {
		m.streamCancel()
		m.streamCancel = nil
	}
	if len(m.entries) > 0 && m.entries[len(m.entries)-1].Role == "assistant" {
		m.entries[len(m.entries)-1].Streaming = false
	}
	m.refreshViewport()
}

func (m *Model) relayout() {
	w := m.width
	if w < 30 {
		w = 30
	}
	h := m.height
	if h < 12 {
		h = 12
	}
	bannerLines := 1
	if !ShouldCollapseBanner(w, h, m.bannerUserCollapsed) {
		bannerLines = 7
	}
	// Reserve banner + borders + input box (3) + status bar (1) + spacing
	vpHeight := h - bannerLines - 7
	if vpHeight < 4 {
		vpHeight = 4
	}
	m.viewport.Width = w - 2
	m.viewport.Height = vpHeight
	m.input.Width = w - 6
}

func (m *Model) refreshViewport() {
	if len(m.entries) == 0 {
		m.viewport.SetContent("Welcome to bizagent. Type a prompt (e.g. 'Summarize ./bank.csv') or '/help' for internal commands (/model, /usage, /settings, /connect, /update).")
		return
	}

	var sections []string
	for _, entry := range m.entries {
		switch entry.Role {
		case "user":
			header := m.theme.UserHeader.Render(fmt.Sprintf("%s You:", m.theme.Icons.Prompt))
			sections = append(sections, header+"\n"+entry.Content)
		case "tool":
			badge := m.theme.ToolBadge.Render(fmt.Sprintf("%s %s", m.theme.Icons.Success, entry.Content))
			sections = append(sections, badge)
		case "system":
			sections = append(sections, fmt.Sprintf("%s %s", m.theme.Icons.Bullet, entry.Content))
		case "assistant":
			body := entry.Content
			if body == "" && entry.Streaming {
				body = "_Thinking..._"
			}
			rendered := RenderMarkdown(body, m.viewport.Width, m.glamourStyle)
			header := m.theme.AssistantHeader.Render(fmt.Sprintf("%s bizagent:", m.theme.Icons.Assistant))
			sections = append(sections, header+"\n"+rendered)
		}
	}

	if m.spendWarning != "" {
		sections = append(sections, m.theme.WarningText.Render(fmt.Sprintf("%s Spend Warning: %s", m.theme.Icons.Warning, m.spendWarning)))
	}
	if m.lastErr != "" {
		sections = append(sections, m.theme.ErrorText.Render(fmt.Sprintf("%s %s", m.theme.Icons.Error, m.lastErr)))
	}

	m.viewport.SetContent(strings.Join(sections, "\n\n"))
	m.viewport.GotoBottom()
}

func (m Model) View() string {
	banner := RenderBanner(m.width, m.height, m.bannerUserCollapsed, m.provider, m.activeModel)
	boxWidth := maxInt(26, m.width-2)
	chatBox := m.theme.ChatBox.Width(boxWidth).Render(m.viewport.View())
	bottomPanel := m.theme.InputBox.Width(boxWidth).Render(m.input.View())
	if m.tier2Modal != nil {
		bottomPanel = m.tier2Modal.View(m.width)
	} else if m.tier1Modal != nil {
		bottomPanel = m.tier1Modal.View(m.width)
	} else if m.connectModal != nil {
		bottomPanel = m.connectModal.View(m.width)
	} else if m.modelModal != nil {
		bottomPanel = m.modelModal.View(m.width)
	} else if m.settingsModal != nil {
		bottomPanel = m.settingsModal.View(m.width)
	}
	status := m.theme.StatusBar.Width(maxInt(26, m.width)).Render(m.renderStatusBar())

	parts := []string{
		m.theme.Banner.Render(banner),
		chatBox,
	}
	if m.spendAlert != nil {
		parts = append(parts, m.renderSpendAlertBanner(boxWidth))
	}
	if !m.HasActiveModal() {
		if hint := m.renderSlashSuggestions(boxWidth); hint != "" {
			parts = append(parts, hint)
		}
	}
	parts = append(parts, bottomPanel, status)
	return strings.Join(parts, "\n")
}

func (m Model) renderSpendAlertBanner(width int) string {
	if m.spendAlert == nil {
		return ""
	}
	if m.spendAlert.Severity == "cutoff_blocked" {
		line := fmt.Sprintf("%s SPEND CUTOFF [%s]: %s", m.theme.Icons.Error, strings.ToUpper(m.spendAlert.Period), m.spendAlert.Message)
		return m.theme.ErrorText.Width(width).Render(line)
	}
	line := fmt.Sprintf("%s SPEND WARNING [%s]: %s", m.theme.Icons.Warning, strings.ToUpper(m.spendAlert.Period), m.spendAlert.Message)
	return m.theme.WarningText.Width(width).Render(line)
}

func (m Model) renderStatusBar() string {
	stateText := m.theme.Icons.Bullet + " Idle"
	if m.streaming {
		if m.activeTool != "" {
			stateText = m.theme.Icons.Running + " Tool: " + m.activeTool
		} else {
			stateText = m.theme.Icons.Running + " Streaming..."
		}
	}
	modelLabel := "unconfigured"
	if m.provider != "" {
		modelLabel = fmt.Sprintf("%s/%s [%s]", m.provider, m.activeModel, m.activeTier)
	}
	capBadge := ""
	if (m.spendAlert != nil && m.spendAlert.Severity == "cutoff_blocked") ||
		(m.dailyCapUSD > 0 && m.dailySpendUSD >= m.dailyCapUSD) ||
		(m.monthlyCapUSD > 0 && m.monthlySpendUSD >= m.monthlyCapUSD) {
		capBadge = " [CAP]"
	} else if m.spendAlert != nil {
		capBadge = " [WARN]"
	}
	return fmt.Sprintf(
		"%s | %s | tok:%d (%.1f%%) | run:$%.4f | day:$%.4f/$%.2f%s",
		stateText,
		modelLabel,
		m.totalTokens,
		m.contextPct,
		m.runCostUSD,
		m.dailySpendUSD,
		m.dailyCapUSD,
		capBadge,
	)
}

func attachRunCmd(ctx context.Context, api DaemonAPI, runID string) tea.Cmd {
	return func() tea.Msg {
		stream, err := api.StreamRunEvents(ctx, runID, 0)
		if err != nil {
			return runErrMsg{err: err}
		}
		return runStartedMsg{runID: runID, stream: stream}
	}
}

func startRunCmd(
	ctx context.Context,
	api DaemonAPI,
	sessionID, prompt string,
	attachments []string,
	tierPreference string,
) tea.Cmd {
	if strings.TrimSpace(tierPreference) == "" {
		tierPreference = "auto"
	}
	return func() tea.Msg {
		runResp, err := api.StartRun(ctx, sessionID, client.CreateRunRequest{
			Prompt:         prompt,
			Attachments:    attachments,
			Headless:       false,
			TierPreference: tierPreference,
		})
		if err != nil {
			return runErrMsg{err: err}
		}
		stream, err := api.StreamRunEvents(ctx, runResp.RunID, 0)
		if err != nil {
			return runErrMsg{err: err}
		}
		return runStartedMsg{runID: runResp.RunID, stream: stream}
	}
}

func waitForNextSSE(stream <-chan client.StreamItem) tea.Cmd {
	return func() tea.Msg {
		item, ok := <-stream
		if !ok {
			return sseStreamClosedMsg{}
		}
		if item.Err != nil {
			return sseStreamClosedMsg{err: item.Err}
		}
		return sseEventMsg{envelope: *item.Envelope}
	}
}

func submitApprovalCmd(api DaemonAPI, approvalID string, req client.ApprovalDecisionRequest) tea.Cmd {
	return func() tea.Msg {
		resp, err := api.SubmitApproval(context.Background(), approvalID, req)
		return approvalSubmitResultMsg{approvalID: approvalID, resp: resp, err: err}
	}
}

func (m Model) resolveSecrets() config.SecretStore {
	if m.secrets != nil {
		return m.secrets
	}
	return config.NewOSKeyringStore()
}

func (m Model) resolveRegistry() *providers.Registry {
	if m.registry != nil {
		return m.registry
	}
	return providers.NewRegistry(m.homeDir)
}

func (m Model) handleConnectCommand(targetProvider string) (tea.Model, tea.Cmd) {
	secrets := m.resolveSecrets()
	var savedCfg *config.Config
	if m.homeDir != "" {
		if loaded, err := config.Load(m.homeDir); err == nil {
			savedCfg = loaded
		}
	}

	// Quick-switch if user typed `/connect <already_configured_provider_id>`
	if target := strings.ToLower(strings.TrimSpace(targetProvider)); target != "" && savedCfg != nil {
		if pc, ok := savedCfg.Providers[target]; ok {
			local := config.IsLocalEndpoint(target, pc.BaseURL)
			_, kErr := secrets.GetAPIKey(target)
			if local || kErr == nil {
				return m, m.applyConnectSelectionCmd(ConnectCompletedMsg{
					ProviderID:     target,
					ProviderName:   pc.Name,
					Adapter:        pc.Adapter,
					BaseURL:        pc.BaseURL,
					KeepSavedKey:   true,
					FastModel:      pc.TierFastModel,
					ReasoningModel: pc.TierReasoningModel,
				})
			}
		}
	}

	all := m.resolveRegistry().ListProviders(context.Background())
	modal := NewConnectModal(m.theme, all, savedCfg, secrets, m.discoverFn, targetProvider)
	m.connectModal = &modal
	return m, nil
}

func (m Model) applyConnectSelectionCmd(sel ConnectCompletedMsg) tea.Cmd {
	homeDir := m.homeDir
	secrets := m.resolveSecrets()
	api := m.api
	dailyCap := m.dailyCapUSD
	monthlyCap := m.monthlyCapUSD

	return func() tea.Msg {
		providerID := strings.ToLower(strings.TrimSpace(sel.ProviderID))
		adapter := config.InferAdapter(providerID, sel.Adapter)
		baseURL := strings.TrimSpace(sel.BaseURL)
		if baseURL == "" {
			baseURL = config.DefaultBaseURLForProvider(providerID)
		}

		apiKey := strings.TrimSpace(sel.APIKey)
		if sel.KeepSavedKey || (apiKey == "" && !config.IsLocalEndpoint(providerID, baseURL)) {
			if stored, err := secrets.GetAPIKey(providerID); err == nil {
				apiKey = stored
			}
		}
		if !config.IsLocalEndpoint(providerID, baseURL) && apiKey == "" {
			return connectSyncResultMsg{err: fmt.Errorf("no API key found for provider %q", providerID)}
		}
		if apiKey != "" && !sel.KeepSavedKey {
			if err := secrets.SetAPIKey(providerID, apiKey); err != nil {
				return connectSyncResultMsg{err: fmt.Errorf("save keyring key: %w", err)}
			}
		}

		var cfg config.Config
		if homeDir != "" {
			if existing, err := config.Load(homeDir); err == nil && existing != nil {
				cfg = *existing
			}
		}
		if cfg.DailyCapUSD <= 0 {
			cfg.DailyCapUSD = dailyCap
		}
		if cfg.MonthlyCapUSD <= 0 {
			cfg.MonthlyCapUSD = monthlyCap
		}
		cfg.UpsertProvider(providerID, config.ProviderConfig{
			Name:               sel.ProviderName,
			BaseURL:            baseURL,
			Adapter:            adapter,
			TierFastModel:      sel.FastModel,
			TierReasoningModel: sel.ReasoningModel,
		}, true)
		if err := cfg.Normalize(); err != nil {
			return connectSyncResultMsg{err: err}
		}
		if homeDir != "" {
			if err := config.Save(homeDir, cfg); err != nil {
				return connectSyncResultMsg{err: fmt.Errorf("save config.json: %w", err)}
			}
		}

		if api != nil {
			var keyPtr *string
			if apiKey != "" {
				keyPtr = &apiKey
			}
			var basePtr *string
			if cfg.BaseURL != "" {
				u := cfg.BaseURL
				basePtr = &u
			}
			fast := cfg.TierFastModel
			reasoning := cfg.TierReasoningModel
			_, err := api.ConfigureCredentials(context.Background(), client.CredentialsConfigRequest{
				ProviderID:         cfg.Provider,
				Provider:           cfg.Provider,
				Adapter:            cfg.Adapter,
				APIKey:             keyPtr,
				BaseURL:            basePtr,
				TierFastModel:      &fast,
				TierReasoningModel: &reasoning,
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

// ExtractLocalAttachments scans prompt tokens for existing local CSV/PDF/SQLite file paths.
func ExtractLocalAttachments(prompt string) []string {
	var found []string
	seen := make(map[string]bool)
	for _, raw := range strings.Fields(prompt) {
		tok := strings.Trim(raw, `"'.,;!?()[]{}`)
		if tok == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(tok))
		switch ext {
		case ".csv", ".pdf", ".db", ".sqlite", ".sqlite3":
			if info, err := os.Stat(tok); err == nil && !info.IsDir() {
				if !seen[tok] {
					seen[tok] = true
					found = append(found, tok)
				}
			}
		}
	}
	return found
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
