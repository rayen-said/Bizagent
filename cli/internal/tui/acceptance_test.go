package tui_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/onboard"
	"github.com/hermes/bizagent/cli/internal/tui"
)

func getFreeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestPhase1AcceptanceInitKeyringDaemonBankCSVAndTUICostBar verifies B1.7 end-to-end:
// 1) bizagent init stores BYOK key in the real OS keyring (Windows Credential Manager)
// 2) Live Python FastAPI/Uvicorn PydanticAI daemon starts and loads credentials from keyring
// 3) Go Bubble Tea TUI summarizes a local bank CSV via real polars csv_extract tool
// 4) Rendered TUI shows streamed Glamour Markdown totals + live token cost in status bar
func TestPhase1AcceptanceInitKeyringDaemonBankCSVAndTUICostBar(t *testing.T) {
	homeDir := t.TempDir()
	workDir := t.TempDir()

	// Isolate OS keyring service so real user credentials are untouched.
	t.Setenv("BIZAGENT_KEYRING_SERVICE", fmt.Sprintf("bizagent-p1-accept-%d", os.Getpid()))
	secrets := config.NewOSKeyringStore()
	t.Cleanup(func() {
		_ = secrets.DeleteAPIKey("openai")
	})

	// Step A: bizagent init stores BYOK key in real OS keyring (never config.json).
	var initOut bytes.Buffer
	initRes, err := onboard.RunNonInteractive(context.Background(), onboard.Options{
		HomeDir:       homeDir,
		Provider:      "openai",
		APIKey:        "sk-phase1-accept-secret-key",
		DailyCapUSD:   5.0,
		MonthlyCapUSD: 50.0,
		SkipTest:      true,
		Secrets:       secrets,
		Out:           &initOut,
	})
	if err != nil {
		t.Fatalf("bizagent init failed: %v", err)
	}
	if !initRes.KeyStoredInKeyring {
		t.Fatal("expected BYOK key stored in OS keyring")
	}
	storedKey, err := secrets.GetAPIKey("openai")
	if err != nil || storedKey != "sk-phase1-accept-secret-key" {
		t.Fatalf("OS keyring round-trip failed: got (%q, %v)", storedKey, err)
	}
	cfgRaw, err := os.ReadFile(config.ConfigPath(homeDir))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if strings.Contains(string(cfgRaw), "sk-phase1-accept-secret-key") {
		t.Fatalf("secret leaked to config.json:\n%s", string(cfgRaw))
	}

	// Step B: Create local bank statement CSV and launch real Python FastAPI/Uvicorn daemon.
	csvPath := filepath.Join(workDir, "bank_december.csv")
	csvData := "date,vendor,category,amount\n" +
		"2026-12-01,AWS,Cloud,-120.50\n" +
		"2026-12-03,Stripe,Revenue,2400.00\n" +
		"2026-12-08,Gusto,Payroll,-950.00\n"
	if err := os.WriteFile(csvPath, []byte(csvData), 0o600); err != nil {
		t.Fatalf("write bank CSV: %v", err)
	}

	port := getFreeLocalPort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	launched, err := daemon.EnsureRunning(ctx, daemon.EnsureOptions{
		HomeDir:      homeDir,
		AutoStart:    true,
		Port:         port,
		StartTimeout: 20 * time.Second,
		ExtraEnv: []string{
			"BIZAGENT_MOCK_LLM=1",
			"PYDANTIC_AI_NO_BANNER=1",
			"PYDANTIC_AI_NO_VERSION_CHECK=1",
		},
	})
	if err != nil {
		t.Fatalf("launch Python daemon failed: %v", err)
	}
	t.Cleanup(func() {
		// Gracefully shut down Python daemon so SQLite state.db closes cleanly before TempDir cleanup on Windows.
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

	// Sync BYOK key from Windows OS keyring into the running Python daemon.
	cfg, err := config.Load(homeDir)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if err := daemon.SyncCredentials(ctx, launched.Client, cfg, secrets); err != nil {
		t.Fatalf("SyncCredentials: %v", err)
	}

	ses, err := launched.Client.CreateSession(ctx, "Phase 1 Acceptance")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Step C: Drive real Bubble Tea TUI against live Python daemon summarizing bank_december.csv.
	m := tui.NewModel(tui.ModelOptions{
		Client:         launched.Client,
		SessionID:      ses.SessionID,
		Provider:       cfg.Provider,
		FastModel:      cfg.TierFastModel,
		ReasoningModel: cfg.TierReasoningModel,
		DailyCapUSD:    cfg.DailyCapUSD,
		MonthlyCapUSD:  cfg.MonthlyCapUSD,
		DarkBackground: true,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(tui.Model)

	prompt := "Summarize " + csvPath
	for _, r := range prompt {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(tui.Model)
	}
	var cmd tea.Cmd
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(tui.Model)
	if !m.IsStreaming() || cmd == nil {
		t.Fatalf("expected TUI to start streaming run after Enter (streaming=%v, cmd=%v)", m.IsStreaming(), cmd != nil)
	}

	deadline := time.Now().Add(15 * time.Second)
	for m.IsStreaming() && cmd != nil {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for TUI stream completion; current view:\n%s", m.View())
		}
		msg := cmd()
		next, cmd = m.Update(msg)
		m = next.(tui.Model)
	}

	ansiRe := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	plainView := ansiRe.ReplaceAllString(m.View(), "")
	if !strings.Contains(plainView, "1329.50") || !strings.Contains(plainView, "3 rows") {
		t.Fatalf("expected polars bank CSV summary ($1329.50, 3 rows) in TUI Glamour view, got:\n%s", plainView)
	}
	tokens, runCost, _, dailySpend := m.LastUsage()
	if tokens <= 0 || runCost <= 0 || dailySpend <= 0 {
		t.Fatalf("expected live non-zero token/cost telemetry, got tokens=%d runCost=%f dailySpend=%f", tokens, runCost, dailySpend)
	}
	if !strings.Contains(plainView, fmt.Sprintf("tok:%d", tokens)) || !strings.Contains(plainView, "run:$") || !strings.Contains(plainView, "/$5.00") {
		t.Fatalf("expected live token & cost status bar in TUI view, got:\n%s", plainView)
	}

	// Verify SQLite state.db persisted messages and spend in the Python daemon.
	detail, err := launched.Client.GetSession(ctx, ses.SessionID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if len(detail.Messages) < 2 {
		t.Fatalf("expected >= 2 persisted messages in state.db, got %d", len(detail.Messages))
	}
	if detail.TotalCostUSD <= 0 {
		t.Fatalf("expected persisted session total_cost_usd > 0, got %f", detail.TotalCostUSD)
	}
}
