package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/client"
)

func TestBannerAutoCollapsesBelow80ColsAndToggles(t *testing.T) {
	m := NewModel(ModelOptions{
		Provider:       "openai",
		FastModel:      "gpt-4o-mini",
		DarkBackground: true,
	})

	// Wide terminal >= 80 cols -> full ASCII banner expanded
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)
	if m.IsBannerCollapsed() {
		t.Fatal("expected banner expanded at 100x30")
	}
	if !strings.Contains(m.View(), "|___/") {
		t.Fatalf("expected full ASCII banner art in wide terminal, got:\n%s", m.View())
	}

	// Manual Ctrl+B toggle collapses banner even at 100 cols
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	m = next.(Model)
	if !m.IsBannerCollapsed() {
		t.Fatal("expected banner collapsed after Ctrl+B")
	}

	// Restore toggle, then narrow terminal < 80 cols auto-collapses
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	m = next.(Model)
	next, _ = m.Update(tea.WindowSizeMsg{Width: 72, Height: 24})
	m = next.(Model)
	if !m.IsBannerCollapsed() {
		t.Fatal("expected banner auto-collapsed at width 72 (<80)")
	}
	if strings.Contains(m.View(), "|___/") {
		t.Fatalf("expected compact banner at 72 cols without ASCII art, got:\n%s", m.View())
	}
}

func TestTUIStreamingUpdatesMarkdownAndTokenCostStatusBar(t *testing.T) {
	m := NewModel(ModelOptions{
		Provider:       "openai",
		FastModel:      "gpt-4o-mini",
		DailyCapUSD:    5.0,
		DarkBackground: true,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 96, Height: 28})
	m = next.(Model)

	mustEnvelope := func(seq int, evType string, payload any) client.SSEEnvelope {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		return client.SSEEnvelope{
			SchemaVersion: "1.0",
			Seq:           seq,
			Type:          evType,
			Payload:       raw,
		}
	}

	m.streaming = true
	m.entries = append(m.entries,
		ChatEntry{Role: "user", Content: "Summarize bank.csv"},
		ChatEntry{Role: "assistant", Content: "", Streaming: true},
	)

	dur := 35
	events := []client.SSEEnvelope{
		mustEnvelope(1, "run_started", client.RunStartedPayload{
			Provider: "openai", Model: "gpt-4o-mini", Tier: "tier_fast",
		}),
		mustEnvelope(2, "tool_status", client.ToolStatusPayload{
			ToolCallID: "tc_1", ToolName: "csv_extract", Source: "local", Tier: 0, Status: "running", Summary: "Reading bank.csv",
		}),
		mustEnvelope(3, "tool_status", client.ToolStatusPayload{
			ToolCallID: "tc_1", ToolName: "csv_extract", Source: "local", Tier: 0, Status: "succeeded", Summary: "Reading bank.csv", DurationMS: &dur,
		}),
		mustEnvelope(4, "text_delta", client.TextDeltaPayload{
			Delta: "### Bank Summary\nNet cashflow: **$1,329.50**", Role: "assistant",
		}),
		mustEnvelope(5, "token_usage", client.TokenUsagePayload{
			Provider:              "openai",
			Model:                 "gpt-4o-mini",
			Tier:                  "tier_fast",
			InputTokens:           900,
			OutputTokens:          250,
			TotalTokens:           1150,
			CallCostUSD:           0.0003,
			RunCostUSD:            0.0003,
			SessionCostUSD:        0.0003,
			DailySpendUSD:         0.0003,
			DailyCapUSD:           5.0,
			ContextUtilizationPct: 0.9,
		}),
		mustEnvelope(6, "run_completed", client.RunCompletedPayload{
			Status:    "completed",
			FinalText: "### Bank Summary\nNet cashflow: **$1,329.50**",
		}),
	}

	for _, ev := range events {
		next, _ = m.Update(sseEventMsg{envelope: ev})
		m = next.(Model)
	}

	if m.IsStreaming() {
		t.Fatal("expected streaming == false after run_completed")
	}
	view := m.View()
	if !strings.Contains(view, "$1,329.50") {
		t.Fatalf("expected rendered Markdown total in TUI view, got:\n%s", view)
	}
	if !strings.Contains(view, "tok:1150") || !strings.Contains(view, "run:$0.0003") || !strings.Contains(view, "day:$0.0003/$5.00") {
		t.Fatalf("expected live token and cost metrics in status bar, got:\n%s", view)
	}
}

func TestNoIconsModeEmitsStrictly7BitASCII(t *testing.T) {
	m := NewModel(ModelOptions{
		Provider:       "openai",
		FastModel:      "gpt-4o-mini",
		DailyCapUSD:    5.0,
		NoIcons:        true,
		DarkBackground: true,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 92, Height: 26})
	m = next.(Model)
	m.entries = append(m.entries,
		ChatEntry{Role: "user", Content: "Summarize bank.csv"},
		ChatEntry{Role: "tool", Content: "Tool csv_extract: succeeded (25ms)"},
		ChatEntry{Role: "assistant", Content: "### Summary\n- Total: $100.00"},
	)
	m.spendWarning = "Daily spend at 85%"
	m.refreshViewport()

	view := m.View()
	for _, r := range view {
		if r > 127 {
			t.Fatalf("found non-ASCII rune %U (%q) in --no-icons TUI output:\n%s", r, string(r), view)
		}
	}
}

func TestSpendWarningAndCutoffPinnedBannerAndStatusBadge(t *testing.T) {
	m := NewModel(ModelOptions{
		Provider:       "openai",
		FastModel:      "gpt-4o-mini",
		DailyCapUSD:    5.0,
		NoIcons:        true,
		DarkBackground: true,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 96, Height: 28})
	m = next.(Model)

	warnRaw, _ := json.Marshal(client.SpendWarningPayload{
		Severity:             "warning",
		Period:               "call",
		EstimatedCallCostUSD: 0.18,
		CurrentSpendUSD:      1.0,
		CapUSD:               5.0,
		Message:              "Expensive call warning: estimated ~$0.1800",
	})
	next, _ = m.Update(sseEventMsg{envelope: client.SSEEnvelope{Type: "spend_warning", Payload: warnRaw}})
	m = next.(Model)

	warnView := m.View()
	if !strings.Contains(warnView, "SPEND WARNING [CALL]") || !strings.Contains(warnView, "[WARN]") {
		t.Fatalf("expected pinned spend warning banner and [WARN] badge, got:\n%s", warnView)
	}
	for _, r := range warnView {
		if r > 127 {
			t.Fatalf("non-ASCII rune %U in --no-icons spend warning view", r)
		}
	}

	cutoffRaw, _ := json.Marshal(client.SpendWarningPayload{
		Severity:        "cutoff_blocked",
		Period:          "daily",
		CurrentSpendUSD: 5.0,
		CapUSD:          5.0,
		Message:         "Daily BYOK spend cap ($5.00) reached.",
	})
	next, _ = m.Update(sseEventMsg{envelope: client.SSEEnvelope{Type: "spend_warning", Payload: cutoffRaw}})
	m = next.(Model)

	cutoffView := m.View()
	if !strings.Contains(cutoffView, "SPEND CUTOFF [DAILY]") || !strings.Contains(cutoffView, "[CAP]") {
		t.Fatalf("expected pinned spend cutoff banner and [CAP] badge, got:\n%s", cutoffView)
	}
}
