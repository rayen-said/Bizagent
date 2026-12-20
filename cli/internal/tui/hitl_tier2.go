package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/theme"
)

// Tier2Modal implements the Bubble Tea Tier 2 explicit signoff modal (typed phrase or masked PIN).
type Tier2Modal struct {
	runID      string
	payload    client.ApprovalRequiredPayload
	theme      theme.Theme
	mode       string // "phrase" or "pin"
	expected   string
	input      textinput.Model
	submitting bool
	errMsg     string
}

// NewTier2Modal constructs a Tier 2 HITL signoff modal for a high-risk approval_required payload.
func NewTier2Modal(runID string, payload client.ApprovalRequiredPayload, th theme.Theme) Tier2Modal {
	mode := "phrase"
	expected := "CONFIRM"
	if payload.Tier2Challenge != nil {
		if payload.Tier2Challenge.Mode != "" {
			mode = payload.Tier2Challenge.Mode
		}
		if payload.Tier2Challenge.ExpectedPhrase != nil && strings.TrimSpace(*payload.Tier2Challenge.ExpectedPhrase) != "" {
			expected = strings.TrimSpace(*payload.Tier2Challenge.ExpectedPhrase)
		}
	}

	ti := textinput.New()
	ti.Prompt = th.Icons.Prompt + " "
	ti.CharLimit = 128
	ti.Width = 48
	if mode == "pin" {
		ti.EchoMode = textinput.EchoPassword
		ti.Placeholder = "Enter security PIN..."
	} else {
		ti.Placeholder = expected
	}
	ti.Focus()

	return Tier2Modal{
		runID:    runID,
		payload:  payload,
		theme:    th,
		mode:     mode,
		expected: expected,
		input:    ti,
	}
}

func (m Tier2Modal) ApprovalID() string { return m.payload.ApprovalID }
func (m Tier2Modal) Mode() string       { return m.mode }
func (m Tier2Modal) ErrorMsg() string   { return m.errMsg }

func (m *Tier2Modal) SetSubmitting(v bool) { m.submitting = v }

// SetError displays a server verification error (e.g. 403 APPROVAL_SIGNOFF_INVALID) and clears input for retry.
func (m *Tier2Modal) SetError(msg string) {
	m.errMsg = msg
	m.submitting = false
	m.input.SetValue("")
	m.input.Focus()
}

func (m Tier2Modal) Update(msg tea.Msg) (Tier2Modal, tea.Cmd) {
	if m.submitting {
		return m, nil
	}
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}

	switch keyMsg.Type {
	case tea.KeyEsc:
		req := client.ApprovalDecisionRequest{
			RunID:    m.runID,
			Decision: "deny",
			Reason:   "Denied in Tier 2 modal",
		}
		approvalID := m.payload.ApprovalID
		return m, func() tea.Msg {
			return ApprovalDecisionMsg{ApprovalID: approvalID, Request: req}
		}

	case tea.KeyEnter:
		val := strings.TrimSpace(m.input.Value())
		if val == "" {
			m.errMsg = "Signoff value cannot be empty (press Esc to deny)."
			return m, nil
		}
		m.errMsg = ""
		req := client.ApprovalDecisionRequest{
			RunID:    m.runID,
			Decision: "approve",
			Signoff: &client.SignoffInput{
				Mode:  m.mode,
				Value: val,
			},
			Reason: "Authorized via Tier 2 signoff modal",
		}
		approvalID := m.payload.ApprovalID
		return m, func() tea.Msg {
			return ApprovalDecisionMsg{ApprovalID: approvalID, Request: req}
		}
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m Tier2Modal) View(width int) string {
	boxW := maxInt(46, width-6)
	header := m.theme.ErrorText.Render(
		fmt.Sprintf("%s TIER 2 EXPLICIT SIGNOFF REQUIRED: %s", m.theme.Icons.Warning, m.payload.Title),
	)
	meta := fmt.Sprintf("Tool: %s", m.payload.ToolName)
	if m.payload.MCPServer != nil && *m.payload.MCPServer != "" {
		meta = fmt.Sprintf("Server: %s | Tool: %s", *m.payload.MCPServer, m.payload.ToolName)
	}

	challengePrompt := fmt.Sprintf("Type exact confirmation phrase (%s) and press Enter:", m.expected)
	if m.mode == "pin" {
		challengePrompt = "Enter your Tier 2 security PIN and press Enter:"
	}

	var lines []string
	lines = append(
		lines,
		header,
		meta,
		"Risk: "+m.payload.RiskReason,
		"",
		renderDiffPreview(m.payload.Preview.Content, m.theme),
		"",
		m.theme.WarningText.Render(challengePrompt),
		m.input.View(),
	)

	if m.submitting {
		lines = append(lines, "", m.theme.Icons.Running+" Verifying Tier 2 signoff...")
	} else {
		lines = append(lines, "", "[Enter] Authorize   [Esc] Deny")
	}

	if m.errMsg != "" {
		lines = append(lines, "", m.theme.ErrorText.Render(m.theme.Icons.Error+" "+m.errMsg))
	}

	boxStyle := lipgloss.NewStyle().
		Border(m.theme.Border).
		BorderForeground(m.theme.Colors.Error).
		Padding(1, 2).
		Width(boxW)
	return boxStyle.Render(strings.Join(lines, "\n"))
}
