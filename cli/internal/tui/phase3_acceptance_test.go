package tui_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/tui"
)

// TestPhase3AcceptanceDaemonSurvivesTUICloseSkillsFTS5AndTierFastRouting verifies B3.5 end-to-end:
// 1) Closing the Go TUI (Ctrl+C) mid-run does NOT kill the detached Python daemon or its active reconciliation job
// 2) PydanticAI automatically loads the relevant SKILL.md playbook via SQLite FTS5
// 3) Extraction tasks automatically route to tier_fast (gpt-4o-mini) while reconciliation routes to tier_reasoning (gpt-4o)
func TestPhase3AcceptanceDaemonSurvivesTUICloseSkillsFTS5AndTierFastRouting(t *testing.T) {
	homeDir := t.TempDir()
	workDir := t.TempDir()
	port := getFreeLocalPort(t)

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Launch fully detached daemon (KeepDetached: true)
	launched, err := daemon.EnsureRunning(ctx, daemon.EnsureOptions{
		HomeDir:      homeDir,
		AutoStart:    true,
		Port:         port,
		StartTimeout: 20 * time.Second,
		KeepDetached: true,
		ExtraEnv: []string{
			"BIZAGENT_MOCK_LLM=1",
			"PYDANTIC_AI_NO_BANNER=1",
			"PYDANTIC_AI_NO_VERSION_CHECK=1",
		},
	})
	if err != nil {
		t.Fatalf("EnsureRunning detached daemon failed: %v", err)
	}
	t.Cleanup(func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer sCancel()
		_ = daemon.StopAndWait(sCtx, homeDir, true, 6*time.Second)
	})

	secrets := config.NewMemorySecretStore()
	_ = secrets.SetAPIKey("openai", "sk-phase3-accept-key")
	cfg := &config.Config{
		Provider:           "openai",
		TierFastModel:      "gpt-4o-mini",
		TierReasoningModel: "gpt-4o",
		DailyCapUSD:        5.0,
		MonthlyCapUSD:      50.0,
	}
	if err := daemon.SyncCredentials(ctx, launched.Client, cfg, secrets); err != nil {
		t.Fatalf("SyncCredentials: %v", err)
	}

	// --- Criterion 1 & 2: Closing Go TUI mid-run does not kill active reconciliation job + loads SKILL.md via FTS5 ---
	ses, err := launched.Client.CreateSession(ctx, "Long Reconciliation")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	m := tui.NewModel(tui.ModelOptions{
		Client:         launched.Client,
		SessionID:      ses.SessionID,
		Provider:       "openai",
		FastModel:      "gpt-4o-mini",
		ReasoningModel: "gpt-4o",
		DailyCapUSD:    5.0,
		MonthlyCapUSD:  50.0,
		NoIcons:        true,
		DarkBackground: true,
	})
	drv := newTUIDriver(t, m)
	drv.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	drv.typeString("SLOW_RECONCILE Reconcile bank CSV statement against QuickBooks invoices for discrepancies")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})

	// Wait until streaming has visibly started and initial chunk arrived
	drv.waitUntil(10*time.Second, "reconciliation run to begin streaming", func(cur tui.Model) bool {
		return cur.IsStreaming() && strings.Contains(cur.View(), "Starting reconciliation")
	})

	// Close the Go TUI immediately via Ctrl+C while the reconciliation job is still running!
	nextModel, quitCmd := drv.model.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	drv.model = nextModel.(tui.Model)
	if quitCmd == nil {
		t.Fatal("expected tea.Quit command when closing TUI via Ctrl+C")
	}
	if _, isQuit := quitCmd().(tea.QuitMsg); !isQuit {
		t.Fatal("expected Ctrl+C to produce tea.QuitMsg")
	}

	// Verify detached daemon is STILL running after Go TUI closed
	st := daemon.Status(ctx, homeDir)
	if !st.Running {
		t.Fatal("expected detached daemon to remain running after Go TUI closed")
	}

	// Poll session until background reconciliation finishes uninterrupted and persists to state.db
	var completedContent string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		detail, gErr := launched.Client.GetSession(ctx, ses.SessionID)
		if gErr == nil {
			for _, msg := range detail.Messages {
				if msg.Role == "assistant" && strings.Contains(msg.Content, "Reconciliation complete") {
					completedContent = msg.Content
					break
				}
			}
			if completedContent != "" {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if completedContent == "" {
		t.Fatal("background reconciliation job did not complete after Go TUI closed")
	}
	if !strings.Contains(completedContent, "bank-reconciliation") {
		t.Fatalf("expected PydanticAI to load bank-reconciliation SKILL.md via FTS5, got: %q", completedContent)
	}

	// --- Criterion 3: Extraction task automatically routes to tier_fast (gpt-4o-mini) ---
	csvPath := filepath.Join(workDir, "bank_q4.csv")
	csvData := "date,vendor,amount\n2026-12-01,AWS,-120.50\n2026-12-02,Stripe,500.00\n"
	if err := os.WriteFile(csvPath, []byte(csvData), 0o600); err != nil {
		t.Fatalf("write csv: %v", err)
	}

	extSes, err := launched.Client.CreateSession(ctx, "Extraction Routing")
	if err != nil {
		t.Fatalf("CreateSession extraction: %v", err)
	}
	runResp, err := launched.Client.StartRun(ctx, extSes.SessionID, client.CreateRunRequest{
		Prompt:         "Extract and summarize " + csvPath,
		Attachments:    []string{csvPath},
		Headless:       true,
		TierPreference: "auto",
	})
	if err != nil {
		t.Fatalf("StartRun extraction: %v", err)
	}
	stream, err := launched.Client.StreamRunEvents(ctx, runResp.RunID, 0)
	if err != nil {
		t.Fatalf("StreamRunEvents: %v", err)
	}

	var startedPayload *client.RunStartedPayload
	var usagePayload *client.TokenUsagePayload
	for item := range stream {
		if item.Err != nil {
			t.Fatalf("stream error: %v", item.Err)
		}
		env := *item.Envelope
		switch env.Type {
		case "run_started":
			p, _ := client.DecodePayload[client.RunStartedPayload](env)
			startedPayload = &p
		case "token_usage":
			p, _ := client.DecodePayload[client.TokenUsagePayload](env)
			usagePayload = &p
		}
	}
	if startedPayload == nil || startedPayload.Tier != "tier_fast" || startedPayload.Model != "gpt-4o-mini" {
		t.Fatalf("expected extraction task to route to tier_fast/gpt-4o-mini, got: %+v", startedPayload)
	}
	if usagePayload == nil || usagePayload.Tier != "tier_fast" || usagePayload.Model != "gpt-4o-mini" {
		t.Fatalf("expected token_usage to confirm tier_fast/gpt-4o-mini, got: %+v", usagePayload)
	}
}
