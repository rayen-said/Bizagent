package tui_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/providers"
	"github.com/hermes/bizagent/cli/internal/tui"
)

func TestTUIConnectSlashCommandLiveDiscoveryAuthRetryAndDaemonHotSwitch(t *testing.T) {
	homeDir := t.TempDir()
	port := getFreeLocalPort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Seed an initial OpenRouter provider in config.json + memory keyring so we can test
	// both configuring a brand-new provider (groq) and quick-switching back (/connect openrouter).
	secrets := config.NewMemorySecretStore()
	_ = secrets.SetAPIKey("openrouter", "sk-or-initial-key")
	initialCfg := config.Config{
		ActiveProvider: "openrouter",
		DailyCapUSD:    5.0,
		MonthlyCapUSD:  50.0,
		Providers: map[string]config.ProviderConfig{
			"openrouter": {
				Name:               "OpenRouter",
				BaseURL:            "https://openrouter.ai/api/v1",
				Adapter:            "openai_compatible",
				TierFastModel:      "google/gemini-2.5-flash",
				TierReasoningModel: "anthropic/claude-3.7-sonnet",
			},
		},
	}
	if err := config.Save(homeDir, initialCfg); err != nil {
		t.Fatalf("config.Save: %v", err)
	}

	// Mock models.dev registry server so registry works deterministically offline
	regSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"groq": {
				"id": "groq",
				"name": "Groq",
				"npm": "@ai-sdk/groq",
				"api": null,
				"models": {
					"llama-3.1-8b-instant": {"id": "llama-3.1-8b-instant"},
					"llama-3.3-70b-versatile": {"id": "llama-3.3-70b-versatile"}
				}
			},
			"openrouter": {
				"id": "openrouter",
				"name": "OpenRouter",
				"npm": "@openrouter/ai-sdk-provider",
				"api": "https://openrouter.ai/api/v1",
				"models": {
					"google/gemini-2.5-flash": {"id": "google/gemini-2.5-flash"}
				}
			}
		}`))
	}))
	defer regSrv.Close()
	reg := providers.NewRegistry(homeDir)
	reg.EndpointURL = regSrv.URL
	reg.HTTPClient = regSrv.Client()

	// Launch real Python FastAPI/PydanticAI daemon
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
		t.Fatalf("EnsureRunning failed: %v", err)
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

	if err := daemon.SyncCredentials(ctx, launched.Client, &initialCfg, secrets); err != nil {
		t.Fatalf("initial SyncCredentials: %v", err)
	}
	ses, err := launched.Client.CreateSession(ctx, "Universal BYOK Test")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Mock live /models discovery: reject "bad-key" with 401, accept "gsk_valid_key"
	discoverFn := func(ctx context.Context, meta providers.ProviderMeta, apiKey string) ([]string, error) {
		if apiKey == "bad-key" {
			return nil, &providers.AuthError{ProviderID: meta.ID, StatusCode: http.StatusUnauthorized}
		}
		return []string{"llama-3.1-8b-instant", "llama-3.3-70b-versatile"}, nil
	}

	m := tui.NewModel(tui.ModelOptions{
		Client:         launched.Client,
		HomeDir:        homeDir,
		Secrets:        secrets,
		Registry:       reg,
		DiscoverFn:     discoverFn,
		SessionID:      ses.SessionID,
		Provider:       "openrouter",
		FastModel:      "google/gemini-2.5-flash",
		ReasoningModel: "anthropic/claude-3.7-sonnet",
		DailyCapUSD:    5.0,
		MonthlyCapUSD:  50.0,
		NoIcons:        true,
		DarkBackground: true,
	})
	drv := newTUIDriver(t, m)
	drv.send(tea.WindowSizeMsg{Width: 100, Height: 30})

	// 1) Open /connect modal, filter to "groq", select it
	drv.typeString("/connect")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	if !drv.model.HasConnectModal() {
		t.Fatalf("expected /connect modal to open, view:\n%s", drv.model.View())
	}
	drv.typeString("groq")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})

	// 2) Submit wrong API key -> 401 auth error returns to API key input with error shown
	drv.typeString("bad-key")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "401 auth error inside connect modal", func(cur tui.Model) bool {
		return cur.HasConnectModal() && strings.Contains(cur.View(), "authentication failed (401)")
	})

	// 3) Re-enter valid key -> live discovery succeeds -> pick Reasoning then Fast model
	drv.typeString("gsk_valid_key")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "live model picker for Reasoning model", func(cur tui.Model) bool {
		return cur.HasConnectModal() && strings.Contains(cur.View(), "Select Reasoning / Default Model")
	})
	// Pick 2nd model (llama-3.3-70b-versatile) for Reasoning
	drv.send(tea.KeyMsg{Type: tea.KeyDown})
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "live model picker for Fast model", func(cur tui.Model) bool {
		return cur.HasConnectModal() && strings.Contains(cur.View(), "Select Fast / Cheap Model")
	})
	// Pick 1st model (llama-3.1-8b-instant) for Fast
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})

	// 4) Wait for modal to close and daemon credentials to hot-swap to groq
	drv.waitUntil(8*time.Second, "daemon hot-swap to groq", func(cur tui.Model) bool {
		p, mod := cur.ActiveProvider()
		return !cur.HasConnectModal() && p == "groq" && mod == "llama-3.1-8b-instant"
	})

	// Verify daemon /v1/health immediately reflects groq without restart
	health, err := launched.Client.Health(ctx)
	if err != nil {
		t.Fatalf("Health after /connect: %v", err)
	}
	if health.Provider != "groq" || health.Adapter != "openai_compatible" || health.Models.TierFast != "llama-3.1-8b-instant" || health.Models.TierReasoning != "llama-3.3-70b-versatile" {
		t.Fatalf("unexpected daemon health after /connect: %+v", health)
	}

	// Verify API key saved in keyring and NEVER written to config.json
	gotKey, err := secrets.GetAPIKey("groq")
	if err != nil || gotKey != "gsk_valid_key" {
		t.Fatalf("expected groq key in secret store, got (%q, %v)", gotKey, err)
	}
	rawCfg, err := os.ReadFile(config.ConfigPath(homeDir))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if strings.Contains(string(rawCfg), "gsk_valid_key") {
		t.Fatalf("secret leaked into config.json:\n%s", string(rawCfg))
	}

	// 5) Stream a real prompt under the newly connected groq provider
	drv.typeString("Hello from groq")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(10*time.Second, "streamed response under groq", func(cur tui.Model) bool {
		return !cur.IsStreaming() && strings.Contains(cur.View(), "Mock response completed.")
	})

	// 6) Quick-switch back to already-configured openrouter via `/connect openrouter`
	drv.typeString("/connect openrouter")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(8*time.Second, "quick-switch back to openrouter", func(cur tui.Model) bool {
		p, mod := cur.ActiveProvider()
		return p == "openrouter" && mod == "google/gemini-2.5-flash"
	})
	health2, err := launched.Client.Health(ctx)
	if err != nil {
		t.Fatalf("Health after quick-switch: %v", err)
	}
	if health2.Provider != "openrouter" {
		t.Fatalf("expected daemon switched back to openrouter, got %+v", health2)
	}
}

func TestTUIConnectModal404FallsBackToManualModels(t *testing.T) {
	homeDir := t.TempDir()
	secrets := config.NewMemorySecretStore()

	// Offline registry pointing at closed URL -> uses embedded fallback (custom has 0 cached models)
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedSrv.Close()
	reg := providers.NewRegistry(homeDir)
	reg.EndpointURL = closedSrv.URL

	discover404 := func(ctx context.Context, meta providers.ProviderMeta, apiKey string) ([]string, error) {
		return nil, &providers.UnsupportedDiscoveryError{ProviderID: meta.ID, StatusCode: http.StatusNotFound}
	}

	m := tui.NewModel(tui.ModelOptions{
		HomeDir:        homeDir,
		Secrets:        secrets,
		Registry:       reg,
		DiscoverFn:     discover404,
		Provider:       "openai",
		FastModel:      "gpt-4o-mini",
		NoIcons:        true,
		DarkBackground: true,
	})
	drv := newTUIDriver(t, m)
	drv.send(tea.WindowSizeMsg{Width: 100, Height: 30})

	// Open `/connect custom` directly -> prompts for provider ID + base URL -> localhost key optional -> 404 -> manual input
	drv.typeString("/connect custom")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	if !drv.model.HasConnectModal() || !strings.Contains(drv.model.View(), "Base URL") {
		t.Fatalf("expected base URL prompt for custom, got:\n%s", drv.model.View())
	}
	// Accept default provider ID ("custom"), enter localhost base URL
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.typeString("http://127.0.0.1:1234/v1")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	// Leave API key empty (allowed for 127.0.0.1)
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})

	// 404 triggers manual model input fallback
	drv.waitUntil(5*time.Second, "manual model input fallback after 404", func(cur tui.Model) bool {
		return cur.HasConnectModal() && strings.Contains(cur.View(), "Reasoning model:")
	})
}
