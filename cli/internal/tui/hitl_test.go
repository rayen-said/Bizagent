package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/theme"
)

func sampleTier1Payload() client.ApprovalRequiredPayload {
	srv := "gmail"
	return client.ApprovalRequiredPayload{
		ApprovalID: "apr_t1_1",
		ToolCallID: "tc_1",
		ToolName:   "gmail_send_email",
		MCPServer:  &srv,
		Tier:       1,
		Title:      "Gmail: Send Email",
		RiskReason: "External email mutation (Tier 1)",
		Arguments: map[string]any{
			"to":      "old@acme.example",
			"subject": "Draft",
			"body":    "Hello",
		},
		Preview: client.ApprovalPreview{
			Format:         "diff",
			Content:        "--- server: gmail\n+++ tool: gmail_send_email\n+ to: old@acme.example\n+ subject: Draft\n+ body: Hello",
			EditableFields: []string{"to", "subject"},
		},
		ExpiresAt: "2026-12-20T05:00:00Z",
	}
}

func TestTier1ModalApproveDenyAndInlineEdit(t *testing.T) {
	// 1) Approve via 'y'
	m := NewTier1Modal("run_1", sampleTier1Payload(), theme.New(false))
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if cmd == nil {
		t.Fatal("expected decision cmd on 'y'")
	}
	msg := cmd().(ApprovalDecisionMsg)
	if msg.ApprovalID != "apr_t1_1" || msg.Request.Decision != "approve" {
		t.Fatalf("unexpected approve msg: %+v", msg)
	}

	// 2) Deny via 'n'
	m = NewTier1Modal("run_1", sampleTier1Payload(), theme.New(false))
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if cmd == nil {
		t.Fatal("expected decision cmd on 'n'")
	}
	msg = cmd().(ApprovalDecisionMsg)
	if msg.Request.Decision != "deny" {
		t.Fatalf("expected deny, got %+v", msg)
	}

	// 3) Inline edit via 'e' -> tab to subject -> append text -> Enter submits edited_arguments
	m = NewTier1Modal("run_1", sampleTier1Payload(), theme.New(false))
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if !m.IsEditing() {
		t.Fatal("expected IsEditing() == true after 'e'")
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // focus "subject"
	for _, r := range " Final" {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected edit submit cmd on Enter at last field")
	}
	msg = cmd().(ApprovalDecisionMsg)
	if msg.Request.Decision != "edit" {
		t.Fatalf("expected decision=edit, got %+v", msg)
	}
	if got := msg.Request.EditedArguments["subject"]; got != "Draft Final" {
		t.Fatalf("expected edited subject 'Draft Final', got %v", got)
	}
}

func TestTier1ModalNoIconsIsStrictlyASCII(t *testing.T) {
	m := NewTier1Modal("run_1", sampleTier1Payload(), theme.New(true))
	view := m.View(90)
	if !strings.Contains(view, "[y] Approve") {
		t.Fatalf("expected [y] Approve prompt, got:\n%s", view)
	}
	for _, r := range view {
		if r > 127 {
			t.Fatalf("non-ASCII rune %U found in Tier 1 --no-icons modal:\n%s", r, view)
		}
	}
}
