package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/providers"
	"github.com/hermes/bizagent/cli/internal/theme"
)

type connectStep int

const (
	connectStepSelectProvider connectStep = iota
	connectStepExistingAction
	connectStepBaseURL
	connectStepAPIKey
	connectStepDiscovering
	connectStepSelectReasoning
	connectStepSelectFast
	connectStepManualModels
)

// ConnectDiscoverFn allows overriding live /models discovery in tests.
type ConnectDiscoverFn func(ctx context.Context, provider providers.ProviderMeta, apiKey string) ([]string, error)

// ConnectCompletedMsg is emitted by ConnectModal when the user finishes configuring or switching a provider.
type ConnectCompletedMsg struct {
	ProviderID     string
	ProviderName   string
	Adapter        string
	BaseURL        string
	APIKey         string // empty when keeping existing keyring key or local endpoint
	KeepSavedKey   bool
	FastModel      string
	ReasoningModel string
}

// ConnectCancelledMsg is emitted when the user closes ConnectModal via Esc.
type ConnectCancelledMsg struct{}

type connectDiscoveryDoneMsg struct {
	models []string
	err    error
}

type providerOption struct {
	Meta       providers.ProviderMeta
	Configured bool
}

// ConnectModal implements the in-TUI `/connect` universal provider & model switcher.
type ConnectModal struct {
	theme       theme.Theme
	step        connectStep
	options     []providerOption
	filtered    []providerOption
	cursor      int
	filterInput textinput.Model

	selected       providerOption
	existingCursor int // 0 = quick-switch, 1 = reconfigure

	customIDInput textinput.Model
	baseURLInput  textinput.Model
	apiKeyInput   textinput.Model
	focusField    int

	discoverFn   ConnectDiscoverFn
	spinner      spinner.Model
	models       []string
	modelFilter  textinput.Model
	filteredMods []string
	modelCursor  int
	modelNote    string

	reasoningInput textinput.Model
	fastInput      textinput.Model
	manualFocus    int

	chosenReasoning string
	chosenFast      string
	chosenKey       string
	keepSavedKey    bool
	hasSavedKey     bool
	secrets         config.SecretStore
	savedCfg        *config.Config
	errMsg          string
}

// NewConnectModal constructs an interactive `/connect` modal populated with configured + models.dev providers.
func NewConnectModal(
	th theme.Theme,
	allProviders []providers.ProviderMeta,
	savedCfg *config.Config,
	secrets config.SecretStore,
	discoverFn ConnectDiscoverFn,
	preselectID string,
) ConnectModal {
	if discoverFn == nil {
		discoverFn = providers.DiscoverModels
	}

	configuredSet := make(map[string]config.ProviderConfig)
	if savedCfg != nil {
		for k, v := range savedCfg.Providers {
			configuredSet[strings.ToLower(k)] = v
		}
	}

	// Build provider options: configured providers first, then remaining registry providers.
	opts := make([]providerOption, 0, len(allProviders)+len(configuredSet))
	seen := make(map[string]bool)

	if savedCfg != nil {
		for _, id := range savedCfg.ConfiguredProviderIDs() {
			pc := savedCfg.Providers[id]
			meta := providers.ProviderMeta{
				ID:      id,
				Name:    pc.Name,
				BaseURL: pc.BaseURL,
				Adapter: pc.Adapter,
			}
			for _, rp := range allProviders {
				if strings.EqualFold(rp.ID, id) {
					meta.Models = rp.Models
					if meta.Name == "" {
						meta.Name = rp.Name
					}
					break
				}
			}
			opts = append(opts, providerOption{Meta: meta, Configured: true})
			seen[id] = true
		}
	}
	for _, p := range allProviders {
		id := strings.ToLower(p.ID)
		if seen[id] {
			continue
		}
		opts = append(opts, providerOption{Meta: p, Configured: false})
		seen[id] = true
	}

	fi := textinput.New()
	fi.Prompt = th.Icons.Prompt + " "
	fi.Placeholder = "Type to filter providers (e.g. groq, openrouter, deepseek, custom)..."
	fi.CharLimit = 128
	fi.Width = 58
	fi.Focus()

	cid := textinput.New()
	cid.Prompt = th.Icons.Prompt + " "
	cid.Placeholder = "custom"
	cid.CharLimit = 64
	cid.Width = 48

	bi := textinput.New()
	bi.Prompt = th.Icons.Prompt + " "
	bi.Placeholder = "https://api.openai.com/v1"
	bi.CharLimit = 512
	bi.Width = 58

	ki := textinput.New()
	ki.Prompt = th.Icons.Prompt + " "
	ki.EchoMode = textinput.EchoPassword
	ki.Placeholder = "Enter API key (leave blank for localhost/Ollama)..."
	ki.CharLimit = 512
	ki.Width = 58

	mf := textinput.New()
	mf.Prompt = th.Icons.Prompt + " "
	mf.Placeholder = "Type to filter models..."
	mf.CharLimit = 128
	mf.Width = 58

	ri := textinput.New()
	ri.Prompt = th.Icons.Prompt + " "
	ri.Placeholder = "e.g. llama-3.3-70b-versatile"
	ri.CharLimit = 256
	ri.Width = 58

	fmi := textinput.New()
	fmi.Prompt = th.Icons.Prompt + " "
	fmi.Placeholder = "e.g. llama-3.1-8b-instant"
	fmi.CharLimit = 256
	fmi.Width = 58

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	m := ConnectModal{
		theme:          th,
		step:           connectStepSelectProvider,
		options:        opts,
		filtered:       opts,
		filterInput:    fi,
		customIDInput:  cid,
		baseURLInput:   bi,
		apiKeyInput:    ki,
		discoverFn:     discoverFn,
		spinner:        sp,
		modelFilter:    mf,
		reasoningInput: ri,
		fastInput:      fmi,
		secrets:        secrets,
		savedCfg:       savedCfg,
	}

	if target := strings.ToLower(strings.TrimSpace(preselectID)); target != "" {
		for _, opt := range opts {
			if strings.ToLower(opt.Meta.ID) == target {
				m.selectProvider(opt)
				break
			}
		}
	}
	return m
}

// StepName returns a human-readable state name (useful for tests).
func (m ConnectModal) StepName() string {
	switch m.step {
	case connectStepSelectProvider:
		return "select_provider"
	case connectStepExistingAction:
		return "existing_action"
	case connectStepBaseURL:
		return "base_url"
	case connectStepAPIKey:
		return "api_key"
	case connectStepDiscovering:
		return "discovering"
	case connectStepSelectReasoning:
		return "select_reasoning"
	case connectStepSelectFast:
		return "select_fast"
	case connectStepManualModels:
		return "manual_models"
	default:
		return "unknown"
	}
}

// ErrorMsg returns any inline error displayed inside the connect modal.
func (m ConnectModal) ErrorMsg() string {
	return m.errMsg
}

func (m *ConnectModal) applyProviderFilter() {
	q := strings.ToLower(strings.TrimSpace(m.filterInput.Value()))
	if q == "" {
		m.filtered = m.options
	} else {
		out := make([]providerOption, 0)
		for _, opt := range m.options {
			if strings.Contains(strings.ToLower(opt.Meta.ID), q) ||
				strings.Contains(strings.ToLower(opt.Meta.Name), q) {
				out = append(out, opt)
			}
		}
		m.filtered = out
	}
	if m.cursor >= len(m.filtered) {
		m.cursor = maxInt(0, len(m.filtered)-1)
	}
}

func (m *ConnectModal) applyModelFilter() {
	q := strings.ToLower(strings.TrimSpace(m.modelFilter.Value()))
	if q == "" {
		m.filteredMods = m.models
	} else {
		out := make([]string, 0)
		for _, id := range m.models {
			if strings.Contains(strings.ToLower(id), q) {
				out = append(out, id)
			}
		}
		m.filteredMods = out
	}
	if m.modelCursor >= len(m.filteredMods) {
		m.modelCursor = maxInt(0, len(m.filteredMods)-1)
	}
}

func (m *ConnectModal) selectProvider(opt providerOption) {
	m.selected = opt
	m.errMsg = ""
	if opt.Configured {
		m.step = connectStepExistingAction
		m.existingCursor = 0
		return
	}
	m.beginConfigureSelected()
}

func (m *ConnectModal) beginConfigureSelected() {
	m.errMsg = ""
	meta := m.selected.Meta
	m.hasSavedKey = false
	if m.secrets != nil {
		if k, err := m.secrets.GetAPIKey(meta.ID); err == nil && strings.TrimSpace(k) != "" {
			m.hasSavedKey = true
		}
	}
	if meta.ID == "custom" || meta.RequiresCustom || meta.ID == "ollama" || strings.TrimSpace(meta.BaseURL) == "" {
		m.step = connectStepBaseURL
		m.customIDInput.SetValue(meta.ID)
		m.baseURLInput.SetValue(meta.BaseURL)
		if meta.ID == "custom" || meta.RequiresCustom {
			m.focusField = 0
			m.customIDInput.Focus()
			m.baseURLInput.Blur()
		} else {
			m.focusField = 1
			m.customIDInput.Blur()
			m.baseURLInput.Focus()
		}
		return
	}
	m.enterAPIKeyStep()
}

func (m *ConnectModal) enterAPIKeyStep() {
	m.step = connectStepAPIKey
	m.apiKeyInput.SetValue("")
	m.apiKeyInput.Focus()
}

func (m ConnectModal) startDiscoveryCmd() tea.Cmd {
	meta := m.selected.Meta
	key := m.chosenKey
	fn := m.discoverFn
	return tea.Batch(
		m.spinner.Tick,
		func() tea.Msg {
			models, err := fn(context.Background(), meta, key)
			return connectDiscoveryDoneMsg{models: models, err: err}
		},
	)
}

func (m ConnectModal) Update(msg tea.Msg) (ConnectModal, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if m.step == connectStepDiscovering {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
		return m, nil

	case connectDiscoveryDoneMsg:
		if m.step != connectStepDiscovering {
			return m, nil
		}
		if msg.err != nil {
			if providers.IsAuthError(msg.err) {
				m.errMsg = msg.err.Error()
				m.hasSavedKey = false
				m.enterAPIKeyStep()
				return m, nil
			}
			// 404 / unsupported / offline -> fall back to cached models.dev list or manual input
			if len(m.selected.Meta.Models) > 0 {
				m.models = append([]string{}, m.selected.Meta.Models...)
				m.modelNote = fmt.Sprintf("Live /models unavailable; showing %d cached models.dev models.", len(m.models))
				m.enterModelPicker(connectStepSelectReasoning)
				return m, nil
			}
			m.modelNote = "Live /models unavailable; enter Reasoning and Fast model IDs manually."
			m.enterManualModels()
			return m, nil
		}
		m.models = msg.models
		m.modelNote = fmt.Sprintf("Discovered %d live models for %s.", len(msg.models), m.selected.Meta.Name)
		m.enterModelPicker(connectStepSelectReasoning)
		return m, nil

	case tea.KeyMsg:
		if msg.Type == tea.KeyEsc {
			return m, func() tea.Msg { return ConnectCancelledMsg{} }
		}

		switch m.step {
		case connectStepSelectProvider:
			switch msg.Type {
			case tea.KeyUp:
				if m.cursor > 0 {
					m.cursor--
				}
				return m, nil
			case tea.KeyDown:
				if m.cursor < len(m.filtered)-1 {
					m.cursor++
				}
				return m, nil
			case tea.KeyEnter:
				if len(m.filtered) == 0 {
					return m, nil
				}
				m.selectProvider(m.filtered[m.cursor])
				return m, nil
			}
			var cmd tea.Cmd
			m.filterInput, cmd = m.filterInput.Update(msg)
			m.applyProviderFilter()
			return m, cmd

		case connectStepExistingAction:
			switch msg.Type {
			case tea.KeyUp, tea.KeyShiftTab:
				m.existingCursor = 0
				return m, nil
			case tea.KeyDown, tea.KeyTab:
				m.existingCursor = 1
				return m, nil
			case tea.KeyEnter:
				if m.existingCursor == 0 {
					pc := m.savedCfg.Providers[m.selected.Meta.ID]
					return m, func() tea.Msg {
						return ConnectCompletedMsg{
							ProviderID:     m.selected.Meta.ID,
							ProviderName:   pc.Name,
							Adapter:        pc.Adapter,
							BaseURL:        pc.BaseURL,
							KeepSavedKey:   true,
							FastModel:      pc.TierFastModel,
							ReasoningModel: pc.TierReasoningModel,
						}
					}
				}
				m.beginConfigureSelected()
				return m, nil
			}
			return m, nil

		case connectStepBaseURL:
			isCustom := m.selected.Meta.ID == "custom" || m.selected.Meta.RequiresCustom
			switch msg.Type {
			case tea.KeyTab, tea.KeyDown, tea.KeyUp:
				if isCustom {
					if m.focusField == 0 {
						m.focusField = 1
						m.customIDInput.Blur()
						m.baseURLInput.Focus()
					} else {
						m.focusField = 0
						m.baseURLInput.Blur()
						m.customIDInput.Focus()
					}
				}
				return m, nil
			case tea.KeyEnter:
				if isCustom && m.focusField == 0 {
					m.focusField = 1
					m.customIDInput.Blur()
					m.baseURLInput.Focus()
					return m, nil
				}
				rawURL := strings.TrimSpace(m.baseURLInput.Value())
				if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
					m.errMsg = "Base URL must start with http:// or https://"
					return m, nil
				}
				m.errMsg = ""
				if isCustom {
					slug := strings.ToLower(strings.TrimSpace(m.customIDInput.Value()))
					if slug != "" {
						m.selected.Meta.ID = slug
						m.selected.Meta.Name = config.DefaultDisplayName(slug)
					}
				}
				m.selected.Meta.BaseURL = rawURL
				m.enterAPIKeyStep()
				return m, nil
			}
			var cmd tea.Cmd
			if isCustom && m.focusField == 0 {
				m.customIDInput, cmd = m.customIDInput.Update(msg)
			} else {
				m.baseURLInput, cmd = m.baseURLInput.Update(msg)
			}
			return m, cmd

		case connectStepAPIKey:
			if msg.Type == tea.KeyEnter {
				entered := strings.TrimSpace(m.apiKeyInput.Value())
				local := config.IsLocalEndpoint(m.selected.Meta.ID, m.selected.Meta.BaseURL)
				if entered == "" && !local && !m.hasSavedKey {
					m.errMsg = "API key is required for cloud providers (Esc to cancel)."
					return m, nil
				}
				m.errMsg = ""
				if entered == "" && m.hasSavedKey && m.secrets != nil {
					if saved, err := m.secrets.GetAPIKey(m.selected.Meta.ID); err == nil {
						m.chosenKey = saved
						m.keepSavedKey = true
					}
				} else {
					m.chosenKey = entered
					m.keepSavedKey = false
				}
				m.step = connectStepDiscovering
				return m, m.startDiscoveryCmd()
			}
			var cmd tea.Cmd
			m.apiKeyInput, cmd = m.apiKeyInput.Update(msg)
			return m, cmd

		case connectStepSelectReasoning, connectStepSelectFast:
			switch msg.Type {
			case tea.KeyUp:
				if m.modelCursor > 0 {
					m.modelCursor--
				}
				return m, nil
			case tea.KeyDown:
				if m.modelCursor < len(m.filteredMods)-1 {
					m.modelCursor++
				}
				return m, nil
			case tea.KeyEnter:
				if len(m.filteredMods) == 0 {
					typed := strings.TrimSpace(m.modelFilter.Value())
					if typed == "" {
						return m, nil
					}
					if m.step == connectStepSelectReasoning {
						m.chosenReasoning = typed
						m.enterModelPicker(connectStepSelectFast)
						return m, nil
					}
					m.chosenFast = typed
					return m, m.emitCompleted()
				}
				picked := m.filteredMods[m.modelCursor]
				if m.step == connectStepSelectReasoning {
					m.chosenReasoning = picked
					m.enterModelPicker(connectStepSelectFast)
					return m, nil
				}
				m.chosenFast = picked
				return m, m.emitCompleted()
			}
			var cmd tea.Cmd
			m.modelFilter, cmd = m.modelFilter.Update(msg)
			m.applyModelFilter()
			return m, cmd

		case connectStepManualModels:
			switch msg.Type {
			case tea.KeyTab, tea.KeyDown, tea.KeyUp:
				if m.manualFocus == 0 {
					m.manualFocus = 1
					m.reasoningInput.Blur()
					m.fastInput.Focus()
				} else {
					m.manualFocus = 0
					m.fastInput.Blur()
					m.reasoningInput.Focus()
				}
				return m, nil
			case tea.KeyEnter:
				if m.manualFocus == 0 {
					m.manualFocus = 1
					m.reasoningInput.Blur()
					m.fastInput.Focus()
					return m, nil
				}
				rMod := strings.TrimSpace(m.reasoningInput.Value())
				fMod := strings.TrimSpace(m.fastInput.Value())
				if rMod == "" && fMod == "" {
					m.errMsg = "Enter at least one model ID."
					return m, nil
				}
				if rMod == "" {
					rMod = fMod
				}
				if fMod == "" {
					fMod = rMod
				}
				m.chosenReasoning = rMod
				m.chosenFast = fMod
				return m, m.emitCompleted()
			}
			var cmd tea.Cmd
			if m.manualFocus == 0 {
				m.reasoningInput, cmd = m.reasoningInput.Update(msg)
			} else {
				m.fastInput, cmd = m.fastInput.Update(msg)
			}
			return m, cmd
		}
	}

	return m, nil
}

func (m *ConnectModal) enterModelPicker(next connectStep) {
	m.step = next
	m.modelFilter.SetValue("")
	m.modelFilter.Focus()
	m.filteredMods = m.models
	m.modelCursor = 0
}

func (m *ConnectModal) enterManualModels() {
	m.step = connectStepManualModels
	defaults := config.DefaultsForProvider(m.selected.Meta.ID)
	m.reasoningInput.SetValue(defaults.Reasoning)
	m.fastInput.SetValue(defaults.Fast)
	m.manualFocus = 0
	m.reasoningInput.Focus()
	m.fastInput.Blur()
}

func (m ConnectModal) emitCompleted() tea.Cmd {
	msg := ConnectCompletedMsg{
		ProviderID:     m.selected.Meta.ID,
		ProviderName:   m.selected.Meta.Name,
		Adapter:        config.InferAdapter(m.selected.Meta.ID, m.selected.Meta.Adapter),
		BaseURL:        m.selected.Meta.BaseURL,
		APIKey:         m.chosenKey,
		KeepSavedKey:   m.keepSavedKey,
		FastModel:      m.chosenFast,
		ReasoningModel: m.chosenReasoning,
	}
	return func() tea.Msg { return msg }
}

func (m ConnectModal) View(width int) string {
	boxW := maxInt(48, width-6)
	header := m.theme.AssistantHeader.Render(
		fmt.Sprintf("%s CONNECT BYOK PROVIDER (/connect)", m.theme.Icons.Assistant),
	)

	var lines []string
	lines = append(lines, header)

	switch m.step {
	case connectStepSelectProvider:
		lines = append(lines, "Search and select a provider (Up/Down + Enter, Esc to cancel):")
		lines = append(lines, m.filterInput.View())
		maxShow := 8
		start := 0
		if m.cursor >= maxShow {
			start = m.cursor - maxShow + 1
		}
		end := start + maxShow
		if end > len(m.filtered) {
			end = len(m.filtered)
		}
		for i := start; i < end; i++ {
			opt := m.filtered[i]
			prefix := "  "
			if i == m.cursor {
				prefix = m.theme.Icons.Prompt + " "
			}
			badge := ""
			if opt.Configured {
				badge = " [configured]"
			}
			lines = append(lines, fmt.Sprintf("%s%s (%s)%s", prefix, opt.Meta.Name, opt.Meta.ID, badge))
		}
		if len(m.filtered) == 0 {
			lines = append(lines, "  (no matching providers)")
		}

	case connectStepExistingAction:
		lines = append(lines, fmt.Sprintf("Provider %s (%s) is already configured:", m.selected.Meta.Name, m.selected.Meta.ID))
		choices := []string{
			"Switch active provider immediately (keep saved key & models)",
			"Reconfigure API key / discover live models",
		}
		for i, c := range choices {
			prefix := "  "
			if i == m.existingCursor {
				prefix = m.theme.Icons.Prompt + " "
			}
			lines = append(lines, prefix+c)
		}

	case connectStepBaseURL:
		lines = append(lines, fmt.Sprintf("Configure endpoint for %s (Tab to switch fields, Enter to continue):", m.selected.Meta.Name))
		if m.selected.Meta.ID == "custom" || m.selected.Meta.RequiresCustom {
			lines = append(lines, "Provider ID: "+m.customIDInput.View())
		}
		lines = append(lines, "Base URL:    "+m.baseURLInput.View())

	case connectStepAPIKey:
		note := fmt.Sprintf("Enter API key for %s (stored in OS keyring, never config.json):", m.selected.Meta.Name)
		if config.IsLocalEndpoint(m.selected.Meta.ID, m.selected.Meta.BaseURL) {
			note = fmt.Sprintf("API key for %s (optional for localhost/Ollama; press Enter to continue):", m.selected.Meta.Name)
		} else if m.hasSavedKey {
			note = fmt.Sprintf("API key for %s (leave blank to reuse saved OS keyring key):", m.selected.Meta.Name)
		}
		lines = append(lines, note)
		lines = append(lines, m.apiKeyInput.View())

	case connectStepDiscovering:
		lines = append(lines, fmt.Sprintf("%s Discovering live models for %s...", m.spinner.View(), m.selected.Meta.Name))

	case connectStepSelectReasoning, connectStepSelectFast:
		tierLabel := "Reasoning / Default Model"
		if m.step == connectStepSelectFast {
			tierLabel = "Fast / Cheap Model"
		}
		lines = append(lines, fmt.Sprintf("Select %s — %s", tierLabel, m.modelNote))
		lines = append(lines, m.modelFilter.View())
		maxShow := 8
		start := 0
		if m.modelCursor >= maxShow {
			start = m.modelCursor - maxShow + 1
		}
		end := start + maxShow
		if end > len(m.filteredMods) {
			end = len(m.filteredMods)
		}
		for i := start; i < end; i++ {
			prefix := "  "
			if i == m.modelCursor {
				prefix = m.theme.Icons.Prompt + " "
			}
			lines = append(lines, prefix+m.filteredMods[i])
		}
		if len(m.filteredMods) == 0 {
			lines = append(lines, "  (press Enter to use typed model ID)")
		}

	case connectStepManualModels:
		lines = append(lines, m.modelNote)
		lines = append(lines, "Reasoning model: "+m.reasoningInput.View())
		lines = append(lines, "Fast model:      "+m.fastInput.View())
	}

	if m.errMsg != "" {
		lines = append(lines, m.theme.ErrorText.Render(fmt.Sprintf("%s %s", m.theme.Icons.Error, m.errMsg)))
	}
	lines = append(lines, "[Enter] Continue   [Esc] Cancel")
	return m.theme.InputBox.Width(boxW).Render(strings.Join(lines, "\n"))
}
