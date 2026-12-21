package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/providers"
	"github.com/hermes/bizagent/cli/internal/theme"
)

type modelModalStep int

const (
	modelStepDiscovering modelModalStep = iota
	modelStepSelectReasoning
	modelStepSelectFast
	modelStepManual
)

// ModelModalCompletedMsg is emitted when the user picks Reasoning & Fast models inside `/model`.
type ModelModalCompletedMsg struct {
	FastModel      string
	ReasoningModel string
}

// ModelModalCancelledMsg is emitted when the user closes ModelModal via Esc.
type ModelModalCancelledMsg struct{}

type modelDiscoveryDoneMsg struct {
	models []string
	err    error
}

// ModelModal implements the interactive `/model` picker for the active BYOK provider.
type ModelModal struct {
	theme          theme.Theme
	meta           providers.ProviderMeta
	apiKey         string
	discoverFn     ConnectDiscoverFn
	step           modelModalStep
	spinner        spinner.Model
	models         []string
	filtered       []string
	cursor         int
	filterInput    textinput.Model
	reasoningInput textinput.Model
	fastInput      textinput.Model
	manualFocus    int
	chosenReason   string
	chosenFast     string
	note           string
	errMsg         string
}

// NewModelModal creates an interactive `/model` selector starting with live model discovery.
func NewModelModal(
	th theme.Theme,
	meta providers.ProviderMeta,
	apiKey string,
	currentFast, currentReasoning string,
	discoverFn ConnectDiscoverFn,
) ModelModal {
	if discoverFn == nil {
		discoverFn = providers.DiscoverModels
	}

	fi := textinput.New()
	fi.Prompt = th.Icons.Prompt + " "
	fi.Placeholder = "Type to filter models (or type a custom model ID)..."
	fi.CharLimit = 256
	fi.Width = 58

	ri := textinput.New()
	ri.Prompt = th.Icons.Prompt + " "
	ri.SetValue(currentReasoning)
	ri.CharLimit = 256
	ri.Width = 58

	fmi := textinput.New()
	fmi.Prompt = th.Icons.Prompt + " "
	fmi.SetValue(currentFast)
	fmi.CharLimit = 256
	fmi.Width = 58

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return ModelModal{
		theme:          th,
		meta:           meta,
		apiKey:         apiKey,
		discoverFn:     discoverFn,
		step:           modelStepDiscovering,
		spinner:        sp,
		filterInput:    fi,
		reasoningInput: ri,
		fastInput:      fmi,
		chosenReason:   currentReasoning,
		chosenFast:     currentFast,
	}
}

// StartCmd kicks off async live `/models` discovery + spinner ticks.
func (m ModelModal) StartCmd() tea.Cmd {
	meta := m.meta
	key := m.apiKey
	fn := m.discoverFn
	return tea.Batch(
		m.spinner.Tick,
		func() tea.Msg {
			models, err := fn(context.Background(), meta, key)
			return modelDiscoveryDoneMsg{models: models, err: err}
		},
	)
}

func (m *ModelModal) applyFilter() {
	q := strings.ToLower(strings.TrimSpace(m.filterInput.Value()))
	if q == "" {
		m.filtered = m.models
	} else {
		out := make([]string, 0)
		for _, id := range m.models {
			if strings.Contains(strings.ToLower(id), q) {
				out = append(out, id)
			}
		}
		m.filtered = out
	}
	if m.cursor >= len(m.filtered) {
		m.cursor = maxInt(0, len(m.filtered)-1)
	}
}

func (m *ModelModal) enterPicker(step modelModalStep, preferred string) {
	m.step = step
	m.filterInput.SetValue("")
	m.filterInput.Focus()
	m.filtered = m.models
	m.cursor = 0
	for i, id := range m.filtered {
		if strings.EqualFold(id, preferred) {
			m.cursor = i
			break
		}
	}
}

func (m ModelModal) Update(msg tea.Msg) (ModelModal, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if m.step == modelStepDiscovering {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
		return m, nil

	case modelDiscoveryDoneMsg:
		if m.step != modelStepDiscovering {
			return m, nil
		}
		if msg.err == nil && len(msg.models) > 0 {
			m.models = msg.models
			m.note = fmt.Sprintf("Discovered %d live models for %s.", len(msg.models), m.meta.Name)
			m.enterPicker(modelStepSelectReasoning, m.chosenReason)
			return m, nil
		}
		if len(m.meta.Models) > 0 {
			m.models = append([]string{}, m.meta.Models...)
			m.note = fmt.Sprintf("Live /models unavailable; showing %d cached models.dev models.", len(m.models))
			m.enterPicker(modelStepSelectReasoning, m.chosenReason)
			return m, nil
		}
		m.step = modelStepManual
		m.note = fmt.Sprintf("Live /models unavailable for %s; enter model IDs manually.", m.meta.Name)
		m.manualFocus = 0
		m.reasoningInput.Focus()
		m.fastInput.Blur()
		return m, nil

	case tea.KeyMsg:
		if msg.Type == tea.KeyEsc {
			return m, func() tea.Msg { return ModelModalCancelledMsg{} }
		}
		switch m.step {
		case modelStepSelectReasoning, modelStepSelectFast:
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
				var picked string
				if len(m.filtered) > 0 {
					picked = m.filtered[m.cursor]
				} else {
					picked = strings.TrimSpace(m.filterInput.Value())
				}
				if picked == "" {
					return m, nil
				}
				if m.step == modelStepSelectReasoning {
					m.chosenReason = picked
					m.enterPicker(modelStepSelectFast, m.chosenFast)
					return m, nil
				}
				m.chosenFast = picked
				fast, reasoning := m.chosenFast, m.chosenReason
				return m, func() tea.Msg {
					return ModelModalCompletedMsg{FastModel: fast, ReasoningModel: reasoning}
				}
			}
			var cmd tea.Cmd
			m.filterInput, cmd = m.filterInput.Update(msg)
			m.applyFilter()
			return m, cmd

		case modelStepManual:
			switch msg.Type {
			case tea.KeyTab, tea.KeyUp, tea.KeyDown:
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
				return m, func() tea.Msg {
					return ModelModalCompletedMsg{FastModel: fMod, ReasoningModel: rMod}
				}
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

func (m ModelModal) View(width int) string {
	boxW := maxInt(48, width-6)
	header := m.theme.AssistantHeader.Render(
		fmt.Sprintf("%s SELECT MODEL (/model — %s)", m.theme.Icons.Assistant, m.meta.Name),
	)
	lines := []string{header}

	switch m.step {
	case modelStepDiscovering:
		lines = append(lines, fmt.Sprintf("%s Discovering models for %s...", m.spinner.View(), m.meta.Name))
	case modelStepSelectReasoning, modelStepSelectFast:
		label := "Reasoning / Default Model"
		if m.step == modelStepSelectFast {
			label = "Fast / Cheap Model"
		}
		lines = append(lines, fmt.Sprintf("Select %s — %s", label, m.note))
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
			prefix := "  "
			if i == m.cursor {
				prefix = m.theme.Icons.Prompt + " "
			}
			lines = append(lines, prefix+m.filtered[i])
		}
		if len(m.filtered) == 0 {
			lines = append(lines, "  (press Enter to use typed custom model ID)")
		}
	case modelStepManual:
		lines = append(lines, m.note)
		lines = append(lines, "Reasoning model: "+m.reasoningInput.View())
		lines = append(lines, "Fast model:      "+m.fastInput.View())
	}

	if m.errMsg != "" {
		lines = append(lines, m.theme.ErrorText.Render(fmt.Sprintf("%s %s", m.theme.Icons.Error, m.errMsg)))
	}
	lines = append(lines, "[Enter] Confirm   [Esc] Cancel")
	return m.theme.InputBox.Width(boxW).Render(strings.Join(lines, "\n"))
}
