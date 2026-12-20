package tui_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/tui"
)

// tuiDriver mirrors tea.NewProgram's concurrent command execution loop so SSE stream reads
// and HITL modal HTTP submissions run concurrently just like a live terminal session.
type tuiDriver struct {
	t     *testing.T
	model tui.Model
	msgCh chan tea.Msg
}

func newTUIDriver(t *testing.T, m tui.Model) *tuiDriver {
	return &tuiDriver{t: t, model: m, msgCh: make(chan tea.Msg, 64)}
}

func (d *tuiDriver) dispatch(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if msg == nil {
			return
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				d.dispatch(sub)
			}
			return
		}
		d.msgCh <- msg
	}()
}

func (d *tuiDriver) send(msg tea.Msg) {
	next, cmd := d.model.Update(msg)
	d.model = next.(tui.Model)
	d.dispatch(cmd)
}

func (d *tuiDriver) typeString(s string) {
	for _, r := range s {
		d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func (d *tuiDriver) waitUntil(timeout time.Duration, desc string, cond func(tui.Model) bool) {
	d.t.Helper()
	deadline := time.After(timeout)
	for !cond(d.model) {
		select {
		case msg := <-d.msgCh:
			d.send(msg)
		case <-deadline:
			d.t.Fatalf("timed out waiting for %s; current view:\n%s", desc, d.model.View())
		}
	}
}

// TestPhase2AcceptanceHITLModalsAndImmutableAuditLog verifies B2.7 end-to-end across Go TUI + Python daemon + real stdio MCP servers:
// 1) Tier 1 deny (gmail_send_email) -> 0 emails sent in MCP ledger + audit_log denied
// 2) Tier 1 edit (gmail_send_email) -> MCP server sends edited subject + audit_log edited
// 3) Tier 2 wrong phrase -> 403 error in modal, 0 bills paid -> valid phrase -> bill paid + audit_log approved
func TestPhase2AcceptanceHITLModalsAndImmutableAuditLog(t *testing.T) {
	homeDir := t.TempDir()
	ledgerPath := filepath.Join(homeDir, "mcp_ledger.json")

	port := getFreeLocalPort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	launched, err := daemon.EnsureRunning(ctx, daemon.EnsureOptions{
		HomeDir:      homeDir,
		AutoStart:    true,
		Port:         port,
		StartTimeout: 20 * time.Second,
		ExtraEnv: []string{
			"BIZAGENT_MOCK_LLM=1",
			"BIZAGENT_ENABLE_BUILTIN_MCP=1",
			"BIZAGENT_BUILTIN_MCP_SERVERS=gmail,quickbooks",
			"BIZAGENT_MCP_STATE_FILE=" + ledgerPath,
			"PYDANTIC_AI_NO_BANNER=1",
			"PYDANTIC_AI_NO_VERSION_CHECK=1",
		},
	})
	if err != nil {
		t.Fatalf("launch Python daemon with MCP bus failed: %v", err)
	}
	t.Cleanup(func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer sCancel()
		_, _ = launched.Client.Shutdown(sCtx, true)
		if launched.Cmd != nil && launched.Cmd.Process != nil {
			done := make(chan error, 1)
			go func() { done <- launched.Cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = launched.Cmd.Process.Kill()
				<-done
			}
		}
	})

	cfg := &config.Config{
		Provider:           "ollama",
		BaseURL:            config.DefaultOllamaBaseURL,
		TierFastModel:      "llama3.2",
		TierReasoningModel: "qwen2.5",
		DailyCapUSD:        5.0,
		MonthlyCapUSD:      50.0,
	}
	if err := daemon.SyncCredentials(ctx, launched.Client, cfg, config.NewMemorySecretStore()); err != nil {
		t.Fatalf("SyncCredentials: %v", err)
	}

	ses, err := launched.Client.CreateSession(ctx, "Phase 2 HITL Acceptance")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	m := tui.NewModel(tui.ModelOptions{
		Client:         launched.Client,
		SessionID:      ses.SessionID,
		Provider:       "ollama",
		FastModel:      "llama3.2",
		DailyCapUSD:    5.0,
		MonthlyCapUSD:  50.0,
		NoIcons:        true,
		DarkBackground: true,
	})
	drv := newTUIDriver(t, m)
	drv.send(tea.WindowSizeMsg{Width: 100, Height: 32})

	readLedger := func() map[string][]map[string]any {
		raw, err := os.ReadFile(ledgerPath)
		if err != nil {
			return map[string][]map[string]any{}
		}
		var out map[string][]map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}

	// --- Case 1: Tier 1 gmail_send_email DENIED via 'n' ---
	drv.typeString("MOCK_SEND_EMAIL")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(15*time.Second, "Tier 1 modal to open", func(m tui.Model) bool {
		return m.ActiveModalTier() == 1
	})
	if len(readLedger()["sent_emails"]) != 0 {
		t.Fatal("email MUST NOT be sent while Tier 1 modal is awaiting approval")
	}
	drv.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	drv.waitUntil(15*time.Second, "denied run to finish", func(m tui.Model) bool {
		return !m.IsStreaming()
	})
	if len(readLedger()["sent_emails"]) != 0 {
		t.Fatalf("denied Tier 1 tool MUST NOT execute; ledger=%v", readLedger())
	}

	// --- Case 2: Tier 1 gmail_send_email EDITED via 'e' ---
	drv.typeString("MOCK_SEND_EMAIL")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(15*time.Second, "Tier 1 modal for edit", func(m tui.Model) bool {
		return m.ActiveModalTier() == 1
	})
	drv.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	drv.send(tea.KeyMsg{Type: tea.KeyTab}) // move focus from 'to' to 'subject'
	drv.typeString(" - Verified")
	drv.send(tea.KeyMsg{Type: tea.KeyCtrlS}) // submit edited arguments
	drv.waitUntil(15*time.Second, "edited run to finish", func(m tui.Model) bool {
		return !m.IsStreaming()
	})
	emails := readLedger()["sent_emails"]
	if len(emails) != 1 {
		t.Fatalf("expected exactly 1 sent email after edit approval, got %d", len(emails))
	}
	if subj, _ := emails[0]["subject"].(string); !strings.Contains(subj, "Verified") {
		t.Fatalf("expected MCP server to receive edited subject containing 'Verified', got %q", subj)
	}

	// --- Case 3: Tier 2 quickbooks_pay_bill WRONG phrase rejected (403) -> VALID phrase approved ---
	drv.typeString("MOCK_PAY_BILL")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(15*time.Second, "Tier 2 modal to open", func(m tui.Model) bool {
		return m.ActiveModalTier() == 2
	})
	if len(readLedger()["paid_bills"]) != 0 {
		t.Fatal("bill MUST NOT be paid while Tier 2 modal is awaiting signoff")
	}

	// Wrong phrase -> server returns 403, modal stays open with inline error, bill stays unpaid
	drv.typeString("WRONG PHRASE")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "Tier 2 inline 403 error", func(m tui.Model) bool {
		return m.ActiveModalTier() == 2 && m.ActiveModalError() != ""
	})
	if len(readLedger()["paid_bills"]) != 0 {
		t.Fatal("bill MUST NOT be paid after wrong Tier 2 phrase")
	}

	// Correct phrase -> server approves, executes quickbooks_pay_bill, records immutable audit entry
	drv.typeString("CONFIRM PAY BILL")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(15*time.Second, "Tier 2 approved run to finish", func(m tui.Model) bool {
		return !m.IsStreaming()
	})
	bills := readLedger()["paid_bills"]
	if len(bills) != 1 || bills[0]["bill_id"] != "BILL-505" {
		t.Fatalf("expected BILL-505 paid after valid Tier 2 signoff, got %v", bills)
	}

	// Verify immutable audit_log in state.db recorded denied, edited, and approved HITL decisions
	agentDir, err := daemon.FindAgentDir("")
	if err != nil {
		t.Fatalf("FindAgentDir: %v", err)
	}
	pyExe := filepath.Join(agentDir, ".venv", "Scripts", "python.exe")
	if _, statErr := os.Stat(pyExe); statErr != nil {
		pyExe = filepath.Join(agentDir, ".venv", "bin", "python")
	}
	dbPath := filepath.Join(homeDir, "state.db")
	checkScript := `
import json, sqlite3, sys
con = sqlite3.connect(sys.argv[1])
rows = con.execute("SELECT event_type, tool_name, tier, decision FROM audit_log WHERE event_type = 'hitl_decision'").fetchall()
print(json.dumps(rows))
try:
    con.execute("DELETE FROM audit_log")
    sys.exit(2)
except sqlite3.DatabaseError:
    pass
`
	out, err := exec.Command(pyExe, "-c", checkScript, dbPath).CombinedOutput()
	if err != nil {
		t.Fatalf("audit_log SQLite check failed: %v\n%s", err, string(out))
	}
	outStr := string(out)
	for _, want := range []string{`"denied"`, `"edited"`, `"approved"`, `"gmail_send_email"`, `"quickbooks_pay_bill"`} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("expected audit_log to contain %s, got: %s", want, outStr)
		}
	}
}
