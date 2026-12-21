package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/theme"
)

// SettingsSavedMsg is emitted by SettingsModal when the user saves updated settings.
type SettingsSavedMsg struct {
	DailyCapUSD   float64
	MonthlyCapUSD float64
	DefaultTier   string
	NoIcons       bool
	AutoUpdate    bool
}

// SettingsCancelledMsg is emitted when the user closes SettingsModal via Esc.
type SettingsCancelledMsg struct{}

var tierChoices = []string{"auto", "tier_fast", "tier_reasoning"}

// SettingsModal implements the interactive `/settings` editor modal inside Bubble Tea.
type SettingsModal struct {
	theme        theme.Theme
	focusIdx     int // 0=dailyCap, 1=monthlyCap, 2=tier, 3=noIcons, 4=autoUpdate
	dailyInput   textinput.Model
	monthlyInput textinput.Model
	tierIdx      int
	noIcons      bool
	autoUpdate   bool
	errMsg       string
}

// NewSettingsModal initializes the interactive `/settings` modal with current values.
func NewSettingsModal(
	th theme.Theme,
	dailyCap, monthlyCap float64,
	defaultTier string,
	noIcons, autoUpdate bool,
) SettingsModal {
	di := textinput.New()
	di.Prompt = th.Icons.Prompt + " $"
	di.SetValue(fmt.Sprintf("%.2f", dailyCap))
	di.CharLimit = 16
	di.Width = 20
	di.Focus()

	mi := textinput.New()
	mi.Prompt = th.Icons.Prompt + " $"
	mi.SetValue(fmt.Sprintf("%.2f", monthlyCap))
	mi.CharLimit = 16
	mi.Width = 20

	tierIdx := 0
	for i, tc := range tierChoices {
		if tc == defaultTier {
			tierIdx = i
			break
		}
	}

	return SettingsModal{
		theme:        th,
		focusIdx:     0,
		dailyInput:   di,
		monthlyInput: mi,
		tierIdx:      tierIdx,
		noIcons:      noIcons,
		autoUpdate:   autoUpdate,
	}
}

func (m *SettingsModal) syncFocus() {
	m.dailyInput.Blur()
	m.monthlyInput.Blur()
	switch m.focusIdx {
	case 0:
		m.dailyInput.Focus()
	case 1:
		m.monthlyInput.Focus()
	}
}

func (m SettingsModal) submitCmd() (SettingsModal, tea.Cmd) {
	daily, err := strconv.ParseFloat(strings.TrimSpace(m.dailyInput.Value()), 64)
	if err != nil || daily < 0 {
		m.errMsg = "Daily cap must be a valid non-negative USD number."
		return m, nil
	}
	monthly, err := strconv.ParseFloat(strings.TrimSpace(m.monthlyInput.Value()), 64)
	if err != nil || monthly < 0 {
		m.errMsg = "Monthly cap must be a valid non-negative USD number."
		return m, nil
	}
	m.errMsg = ""
	out := SettingsSavedMsg{
		DailyCapUSD:   daily,
		MonthlyCapUSD: monthly,
		DefaultTier:   tierChoices[m.tierIdx],
		NoIcons:       m.noIcons,
		AutoUpdate:    m.autoUpdate,
	}
	return m, func() tea.Msg { return out }
}

func (m SettingsModal) Update(msg tea.Msg) (SettingsModal, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch keyMsg.Type {
	case tea.KeyEsc:
		return m, func() tea.Msg { return SettingsCancelledMsg{} }
	case tea.KeyCtrlS:
		return m.submitCmd()
	case tea.KeyTab, tea.KeyDown:
		m.focusIdx = (m.focusIdx + 1) % 5
		m.syncFocus()
		return m, nil
	case tea.KeyShiftTab, tea.KeyUp:
		m.focusIdx = (m.focusIdx + 4) % 5
		m.syncFocus()
		return m, nil
	case tea.KeyLeft, tea.KeyRight, tea.KeySpace:
		switch m.focusIdx {
		case 2:
			if keyMsg.Type == tea.KeyLeft {
				m.tierIdx = (m.tierIdx + len(tierChoices) - 1) % len(tierChoices)
			} else {
				m.tierIdx = (m.tierIdx + 1) % len(tierChoices)
			}
			return m, nil
		case 3:
			m.noIcons = !m.noIcons
			return m, nil
		case 4:
			m.autoUpdate = !m.autoUpdate
			return m, nil
		}
	case tea.KeyEnter:
		if m.focusIdx < 4 {
			m.focusIdx++
			m.syncFocus()
			return m, nil
		}
		return m.submitCmd()
	}

	var cmd tea.Cmd
	if m.focusIdx == 0 {
		m.dailyInput, cmd = m.dailyInput.Update(msg)
	} else if m.focusIdx == 1 {
		m.monthlyInput, cmd = m.monthlyInput.Update(msg)
	}
	return m, cmd
}

func (m SettingsModal) View(width int) string {
	boxW := maxInt(48, width-6)
	header := m.theme.AssistantHeader.Render(
		fmt.Sprintf("%s BIZAGENT SETTINGS (/settings)", m.theme.Icons.Assistant),
	)

	marker := func(idx int) string {
		if m.focusIdx == idx {
			return m.theme.Icons.Prompt + " "
		}
		return "  "
	}
	boolLabel := func(v bool) string {
		if v {
			return "[on]"
		}
		return "[off]"
	}

	lines := []string{
		header,
		"Use Up/Down/Tab to move, Left/Right/Space to toggle, Ctrl+S or Enter on last field to save:",
		fmt.Sprintf("%sDaily Spend Cap (USD):   %s", marker(0), m.dailyInput.View()),
		fmt.Sprintf("%sMonthly Spend Cap (USD): %s", marker(1), m.monthlyInput.View()),
		fmt.Sprintf("%sDefault Model Tier:      <%s>", marker(2), tierChoices[m.tierIdx]),
		fmt.Sprintf("%sASCII Mode (--no-icons): %s", marker(3), boolLabel(m.noIcons)),
		fmt.Sprintf("%sAuto Update Checks:      %s", marker(4), boolLabel(m.autoUpdate)),
	}
	if m.errMsg != "" {
		lines = append(lines, m.theme.ErrorText.Render(fmt.Sprintf("%s %s", m.theme.Icons.Error, m.errMsg)))
	}
	lines = append(lines, "[Ctrl+S] Save   [Esc] Cancel")
	return m.theme.InputBox.Width(boxW).Render(strings.Join(lines, "\n"))
}
