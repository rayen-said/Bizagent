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

func sampleTier2Payload(mode string) client.ApprovalRequiredPayload {
	srv := "quickbooks"
	var phrase *string
	if mode == "phrase" {
		p := "CONFIRM PAY BILL"
		phrase = &p
	}
	return client.ApprovalRequiredPayload{
		ApprovalID: "apr_t2_1",
		ToolCallID: "tc_2",
		ToolName:   "quickbooks_pay_bill",
		MCPServer:  &srv,
		Tier:       2,
		Title:      "Quickbooks: Pay Bill",
		RiskReason: "High-risk irreversible action 'pay_bill' (Tier 2)",
		Arguments: map[string]any{
			"bill_id": "BILL-99",
			"vendor":  "CloudCo",
			"amount":  450.0,
		},
		Preview: client.ApprovalPreview{
			Format:  "diff",
			Content: "--- server: quickbooks\n+++ tool: quickbooks_pay_bill\n+ bill_id: BILL-99\n+ amount: 450",
		},
		Tier2Challenge: &client.Tier2Challenge{
			Mode:           mode,
			ExpectedPhrase: phrase,
		},
		ExpiresAt: "2026-12-20T05:00:00Z",
	}
}

func TestTier2ModalPhrasePINRetryAndDeny(t *testing.T) {
	// 1) Phrase submission
	m := NewTier2Modal("run_2", sampleTier2Payload("phrase"), theme.New(false))
	for _, r := range "CONFIRM PAY BILL" {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected submit cmd on Enter")
	}
	msg := cmd().(ApprovalDecisionMsg)
	if msg.Request.Decision != "approve" || msg.Request.Signoff == nil || msg.Request.Signoff.Mode != "phrase" || msg.Request.Signoff.Value != "CONFIRM PAY BILL" {
		t.Fatalf("unexpected Tier 2 phrase msg: %+v", msg)
	}

	// 2) Server rejection SetError keeps modal open, shows error, and clears input for retry
	m.SetError("Tier 2 confirmation phrase did not match.")
	if !strings.Contains(m.View(90), "did not match") {
		t.Fatalf("expected inline error in Tier 2 modal view, got:\n%s", m.View(90))
	}

	// 3) Esc denies immediately
	_, denyCmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if denyCmd == nil {
		t.Fatal("expected deny cmd on Esc")
	}
	denyMsg := denyCmd().(ApprovalDecisionMsg)
	if denyMsg.Request.Decision != "deny" {
		t.Fatalf("expected deny on Esc, got %+v", denyMsg)
	}

	// 4) PIN mode uses masked input and strictly 7-bit ASCII under --no-icons
	pinModal := NewTier2Modal("run_2", sampleTier2Payload("pin"), theme.New(true))
	if pinModal.Mode() != "pin" {
		t.Fatalf("expected pin mode, got %q", pinModal.Mode())
	}
	for _, r := range "8421" {
		pinModal, _ = pinModal.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	asciiView := pinModal.View(90)
	if strings.Contains(asciiView, "8421") {
		t.Fatalf("PIN must be masked in Tier 2 modal view:\n%s", asciiView)
	}
	for _, r := range asciiView {
		if r > 127 {
			t.Fatalf("non-ASCII rune %U found in Tier 2 --no-icons modal:\n%s", r, asciiView)
		}
	}
	_, pinCmd := pinModal.Update(tea.KeyMsg{Type: tea.KeyEnter})
	pinMsg := pinCmd().(ApprovalDecisionMsg)
	if pinMsg.Request.Signoff == nil || pinMsg.Request.Signoff.Mode != "pin" || pinMsg.Request.Signoff.Value != "8421" {
		t.Fatalf("unexpected PIN signoff msg: %+v", pinMsg)
	}
}
