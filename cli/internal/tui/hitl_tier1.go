package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/theme"
)

// ApprovalDecisionMsg is emitted by Tier 1 / Tier 2 HITL modals when the user submits a decision.
type ApprovalDecisionMsg struct {
	ApprovalID string
	Request    client.ApprovalDecisionRequest
}

type editableField struct {
	Key       string
	OrigValue any
	Input     textinput.Model
}

// Tier1Modal implements the Bubble Tea Tier 1 diff/preview and inline argument editor ([y/N/edit]).
type Tier1Modal struct {
	runID      string
	payload    client.ApprovalRequiredPayload
	theme      theme.Theme
	editing    bool
	fields     []editableField
	focusIdx   int
	submitting bool
	errMsg     string
}

// NewTier1Modal constructs a Tier 1 HITL modal for an approval_required SSE payload.
func NewTier1Modal(runID string, payload client.ApprovalRequiredPayload, th theme.Theme) Tier1Modal {
	fieldKeys := append([]string{}, payload.Preview.EditableFields...)
	if len(fieldKeys) == 0 {
		for k, v := range payload.Arguments {
			switch v.(type) {
			case string, float64, int, bool, nil:
				fieldKeys = append(fieldKeys, k)
			}
		}
		sort.Strings(fieldKeys)
	}

	fields := make([]editableField, 0, len(fieldKeys))
	for _, key := range fieldKeys {
		orig := payload.Arguments[key]
		ti := textinput.New()
		ti.Prompt = th.Icons.Prompt + " "
		ti.CharLimit = 2048
		ti.Width = 56
		if orig != nil {
			ti.SetValue(fmt.Sprintf("%v", orig))
		}
		fields = append(fields, editableField{
			Key:       key,
			OrigValue: orig,
			Input:     ti,
		})
	}
	if len(fields) > 0 {
		fields[0].Input.Focus()
	}

	return Tier1Modal{
		runID:   runID,
		payload: payload,
		theme:   th,
		fields:  fields,
	}
}

func (m Tier1Modal) ApprovalID() string { return m.payload.ApprovalID }
func (m Tier1Modal) IsEditing() bool    { return m.editing }

func (m *Tier1Modal) SetSubmitting(v bool) { m.submitting = v }
func (m *Tier1Modal) SetError(msg string)  { m.errMsg = msg; m.submitting = false }

func (m Tier1Modal) Update(msg tea.Msg) (Tier1Modal, tea.Cmd) {
	if m.submitting {
		return m, nil
	}
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}

	if !m.editing {
		switch keyMsg.Type {
		case tea.KeyEsc:
			return m, m.emitDecision("deny", nil, "Denied in Tier 1 modal")
		case tea.KeyRunes:
			switch strings.ToLower(string(keyMsg.Runes)) {
			case "y":
				return m, m.emitDecision("approve", nil, "Approved in Tier 1 modal")
			case "n":
				return m, m.emitDecision("deny", nil, "Denied in Tier 1 modal")
			case "e":
				if len(m.fields) > 0 {
					m.editing = true
					m.focusIdx = 0
					m.syncFocus()
				}
				return m, nil
			}
		}
		return m, nil
	}

	// Edit mode
	switch keyMsg.Type {
	case tea.KeyEsc:
		m.editing = false
		return m, nil
	case tea.KeyTab, tea.KeyDown:
		if len(m.fields) > 0 {
			m.focusIdx = (m.focusIdx + 1) % len(m.fields)
			m.syncFocus()
		}
		return m, nil
	case tea.KeyShiftTab, tea.KeyUp:
		if len(m.fields) > 0 {
			m.focusIdx = (m.focusIdx - 1 + len(m.fields)) % len(m.fields)
			m.syncFocus()
		}
		return m, nil
	case tea.KeyCtrlS:
		return m, m.emitDecision("edit", m.collectEditedArgs(), "Edited in Tier 1 modal")
	case tea.KeyEnter:
		if m.focusIdx < len(m.fields)-1 {
			m.focusIdx++
			m.syncFocus()
			return m, nil
		}
		return m, m.emitDecision("edit", m.collectEditedArgs(), "Edited in Tier 1 modal")
	}

	if m.focusIdx >= 0 && m.focusIdx < len(m.fields) {
		var cmd tea.Cmd
		m.fields[m.focusIdx].Input, cmd = m.fields[m.focusIdx].Input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Tier1Modal) syncFocus() {
	for i := range m.fields {
		if i == m.focusIdx {
			m.fields[i].Input.Focus()
		} else {
			m.fields[i].Input.Blur()
		}
	}
}

func (m Tier1Modal) collectEditedArgs() map[string]any {
	edited := make(map[string]any, len(m.fields))
	for _, f := range m.fields {
		val := f.Input.Value()
		switch f.OrigValue.(type) {
		case float64:
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				edited[f.Key] = parsed
			} else {
				edited[f.Key] = val
			}
		case int:
			if parsed, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
				edited[f.Key] = parsed
			} else {
				edited[f.Key] = val
			}
		case bool:
			if parsed, err := strconv.ParseBool(strings.TrimSpace(val)); err == nil {
				edited[f.Key] = parsed
			} else {
				edited[f.Key] = val
			}
		default:
			edited[f.Key] = val
		}
	}
	return edited
}

func (m Tier1Modal) emitDecision(decision string, edited map[string]any, reason string) tea.Cmd {
	req := client.ApprovalDecisionRequest{
		RunID:           m.runID,
		Decision:        decision,
		EditedArguments: edited,
		Reason:          reason,
	}
	approvalID := m.payload.ApprovalID
	return func() tea.Msg {
		return ApprovalDecisionMsg{ApprovalID: approvalID, Request: req}
	}
}

func (m Tier1Modal) View(width int) string {
	boxW := maxInt(44, width-6)
	header := m.theme.WarningText.Render(
		fmt.Sprintf("%s TIER 1 APPROVAL REQUIRED: %s", m.theme.Icons.Warning, m.payload.Title),
	)
	meta := fmt.Sprintf("Tool: %s", m.payload.ToolName)
	if m.payload.MCPServer != nil && *m.payload.MCPServer != "" {
		meta = fmt.Sprintf("Server: %s | Tool: %s", *m.payload.MCPServer, m.payload.ToolName)
	}

	var lines []string
	lines = append(lines, header, meta, "Reason: "+m.payload.RiskReason, "")

	if !m.editing {
		lines = append(lines, renderDiffPreview(m.payload.Preview.Content, m.theme), "")
		if m.submitting {
			lines = append(lines, m.theme.Icons.Running+" Submitting approval decision...")
		} else {
			lines = append(lines, "[y] Approve   [n] Deny   [e] Edit arguments   [Esc] Deny")
		}
	} else {
		lines = append(lines, "Edit Tool Arguments (Tab: next field | Enter/Ctrl+S: submit | Esc: back):", "")
		for i, f := range m.fields {
			marker := "  "
			if i == m.focusIdx {
				marker = m.theme.Icons.Prompt + " "
			}
			lines = append(lines, fmt.Sprintf("%s%s:", marker, f.Key))
			lines = append(lines, "  "+f.Input.View())
		}
	}

	if m.errMsg != "" {
		lines = append(lines, "", m.theme.ErrorText.Render(m.theme.Icons.Error+" "+m.errMsg))
	}

	boxStyle := lipgloss.NewStyle().
		Border(m.theme.Border).
		BorderForeground(m.theme.Colors.Warning).
		Padding(1, 2).
		Width(boxW)
	return boxStyle.Render(strings.Join(lines, "\n"))
}

func renderDiffPreview(content string, th theme.Theme) string {
	addStyle := lipgloss.NewStyle().Foreground(th.Colors.ToolOK)
	delStyle := lipgloss.NewStyle().Foreground(th.Colors.Error)
	hdrStyle := lipgloss.NewStyle().Foreground(th.Colors.Muted)

	var out []string
	for _, line := range strings.Split(content, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			out = append(out, hdrStyle.Render(line))
		case strings.HasPrefix(line, "+"):
			out = append(out, addStyle.Render(line))
		case strings.HasPrefix(line, "-"):
			out = append(out, delStyle.Render(line))
		default:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
