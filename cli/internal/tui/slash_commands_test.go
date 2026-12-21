package tui_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/providers"
	"github.com/hermes/bizagent/cli/internal/tui"
	"github.com/hermes/bizagent/cli/internal/updater"
)

func TestTUISlashCommandsHelpAutocompleteModelUsageSettingsStatusNewClearAndUpdate(t *testing.T) {
	homeDir := t.TempDir()
	secrets := config.NewMemorySecretStore()
	_ = secrets.SetAPIKey("groq", "gsk_slash_test_key")

	initCfg := config.Config{
		ActiveProvider: "groq",
		DailyCapUSD:    5.0,
		MonthlyCapUSD:  50.0,
		Providers: map[string]config.ProviderConfig{
			"groq": {
				Name:               "Groq",
				BaseURL:            "https://api.groq.com/openai/v1",
				Adapter:            "openai_compatible",
				TierFastModel:      "llama-3.1-8b-instant",
				TierReasoningModel: "llama-3.3-70b-versatile",
			},
		},
	}
	if err := config.Save(homeDir, initCfg); err != nil {
		t.Fatalf("config.Save: %v", err)
	}

	var lastCredsReq client.CredentialsConfigRequest
	daemonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/health":
			_, _ = w.Write([]byte(`{"status":"ok","schema_version":"1.0","pid":999,"uptime_sec":42,"active_runs":0,"provider_configured":true,"provider":"groq","adapter":"openai_compatible","models":{"tier_fast":"llama-3.1-8b-instant","tier_reasoning":"llama-3.3-70b-versatile"},"spend":{"daily_spend_usd":1.25,"daily_cap_usd":5.0,"monthly_spend_usd":8.5,"monthly_cap_usd":50.0},"db_ok":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/config/credentials":
			_ = json.NewDecoder(r.Body).Decode(&lastCredsReq)
			fast := ""
			if lastCredsReq.TierFastModel != nil {
				fast = *lastCredsReq.TierFastModel
			}
			reasoning := ""
			if lastCredsReq.TierReasoningModel != nil {
				reasoning = *lastCredsReq.TierReasoningModel
			}
			_ = json.NewEncoder(w).Encode(client.CredentialsConfigResponse{
				Configured:         true,
				ProviderID:         lastCredsReq.ProviderID,
				Provider:           lastCredsReq.Provider,
				Adapter:            lastCredsReq.Adapter,
				TierFastModel:      fast,
				TierReasoningModel: reasoning,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions/ses_1":
			_, _ = w.Write([]byte(`{"session_id":"ses_1","title":"Main","created_at":"2026-12-21T00:00:00Z","updated_at":"2026-12-21T00:00:00Z","total_cost_usd":0.42,"messages":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session_id":"ses_new","title":"Q1 Audit","created_at":"2026-12-21T00:00:00Z","updated_at":"2026-12-21T00:00:00Z","total_cost_usd":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions":
			_, _ = w.Write([]byte(`{"sessions":[{"session_id":"ses_new","title":"Q1 Audit","created_at":"2026-12-21T00:00:00Z","updated_at":"2026-12-21T00:00:00Z","total_cost_usd":0}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer daemonSrv.Close()

	c, err := client.NewFromDescriptor(&client.DaemonDescriptor{
		Transport: "tcp",
		Endpoint:  daemonSrv.URL,
		AuthToken: "tok",
	})
	if err != nil {
		t.Fatalf("NewFromDescriptor: %v", err)
	}

	// Mock GitHub Releases API for /update --check & startup update notice
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v0.9.0","html_url":"https://github.com/rayen-said/Bizagent/releases/tag/v0.9.0","assets":[]}`))
	}))
	defer ghSrv.Close()

	upd := &updater.Updater{
		APIBaseURL:     ghSrv.URL,
		Repo:           updater.DefaultRepo,
		CurrentVersion: "0.2.0",
		GOOS:           "windows",
		GOARCH:         "amd64",
		HomeDir:        homeDir,
		HTTPClient:     ghSrv.Client(),
	}

	discoverFn := func(ctx context.Context, meta providers.ProviderMeta, apiKey string) ([]string, error) {
		return []string{"gemma2-9b-it", "llama-3.1-8b-instant", "llama-3.3-70b-versatile"}, nil
	}

	// Closed registry server -> uses embedded fallback cleanly
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedSrv.Close()
	reg := providers.NewRegistry(homeDir)
	reg.EndpointURL = closedSrv.URL

	m := tui.NewModel(tui.ModelOptions{
		Client:            c,
		HomeDir:           homeDir,
		Secrets:           secrets,
		Registry:          reg,
		DiscoverFn:        discoverFn,
		Updater:           upd,
		SessionID:         "ses_1",
		Provider:          "groq",
		FastModel:         "llama-3.1-8b-instant",
		ReasoningModel:    "llama-3.3-70b-versatile",
		DailyCapUSD:       5.0,
		MonthlyCapUSD:     50.0,
		NoIcons:           true,
		DarkBackground:    true,
		AutoUpdate:        true,
		EnableUpdateCheck: true,
	})

	drv := newTUIDriver(t, m)
	drv.send(tea.WindowSizeMsg{Width: 110, Height: 34})
	drv.dispatch(drv.model.Init())

	// 1) Startup background update notice arrives automatically
	drv.waitUntil(5*time.Second, "startup update available notice", func(cur tui.Model) bool {
		return strings.Contains(cur.View(), "Update available: v0.2.0 -> v0.9.0")
	})

	// 2) Live `/` autocomplete bar + Tab completion (`/he` + Tab -> `/help `)
	drv.typeString("/he")
	if !strings.Contains(drv.model.View(), "Commands [Tab to complete]") || !strings.Contains(drv.model.View(), "/help") {
		t.Fatalf("expected live slash suggestion bar, view:\n%s", drv.model.View())
	}
	drv.send(tea.KeyMsg{Type: tea.KeyTab})
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(drv.model.View(), "Internal TUI Commands") || !strings.Contains(drv.model.View(), "/model") || !strings.Contains(drv.model.View(), "/settings") {
		t.Fatalf("expected /help command table, view:\n%s", drv.model.View())
	}

	// 3) `/usage` renders live spend & cap summary
	drv.typeString("/usage")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "/usage report rendered", func(cur tui.Model) bool {
		v := cur.View()
		return strings.Contains(v, "Usage & BYOK Spend Summary") && strings.Contains(v, "$1.2500 / $5.00")
	})

	// 4) `/status` renders live daemon PID & version
	drv.typeString("/status")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "/status output rendered", func(cur tui.Model) bool {
		return strings.Contains(cur.View(), "PID 999")
	})

	// 5) `/model` opens interactive ModelModal, discovers live models, selects Reasoning + Fast, hot-swaps daemon
	drv.typeString("/model")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "/model modal live list", func(cur tui.Model) bool {
		return cur.HasModelModal() && strings.Contains(cur.View(), "gemma2-9b-it")
	})
	// Pick default Reasoning (llama-3.3-70b-versatile), then pick 1st item (gemma2-9b-it) for Fast
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "/model Fast tier picker", func(cur tui.Model) bool {
		return cur.HasModelModal() && strings.Contains(cur.View(), "Select Fast / Cheap Model")
	})
	drv.send(tea.KeyMsg{Type: tea.KeyUp}) // move to gemma2-9b-it
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "model hot-swapped to gemma2-9b-it", func(cur tui.Model) bool {
		_, mod := cur.ActiveProvider()
		return !cur.HasModelModal() && mod == "gemma2-9b-it"
	})
	if lastCredsReq.TierFastModel == nil || *lastCredsReq.TierFastModel != "gemma2-9b-it" {
		t.Fatalf("expected daemon credentials synced with gemma2-9b-it, got: %+v", lastCredsReq)
	}

	// 6) `/settings daily-cap 12.50` updates config.json & pushes new cap to daemon
	drv.typeString("/settings daily-cap 12.50")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "settings saved confirmation", func(cur tui.Model) bool {
		return strings.Contains(cur.View(), "daily cap $12.50")
	})
	savedCfg, err := config.Load(homeDir)
	if err != nil || savedCfg.DailyCapUSD != 12.50 {
		t.Fatalf("expected persisted daily_cap_usd=12.50, got (%+v, %v)", savedCfg, err)
	}
	if lastCredsReq.DailyCapUSD != 12.50 {
		t.Fatalf("expected daemon synced daily_cap_usd=12.50, got %v", lastCredsReq.DailyCapUSD)
	}

	// 7) `/settings` (no args) opens interactive SettingsModal and closes cleanly with Esc
	drv.typeString("/settings")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	if !drv.model.HasSettingsModal() || !strings.Contains(drv.model.View(), "BIZAGENT SETTINGS") {
		t.Fatalf("expected interactive SettingsModal, view:\n%s", drv.model.View())
	}
	drv.send(tea.KeyMsg{Type: tea.KeyEsc})
	drv.waitUntil(2*time.Second, "SettingsModal closed after Esc", func(cur tui.Model) bool {
		return !cur.HasSettingsModal()
	})

	// 8) `/new Q1 Audit` creates a new session and `/clear` clears the viewport
	drv.typeString("/new Q1 Audit")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "new session created", func(cur tui.Model) bool {
		return strings.Contains(cur.View(), "Started new session ses_new")
	})
	drv.typeString("/clear")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	if strings.Contains(drv.model.View(), "Started new session ses_new") {
		t.Fatalf("expected /clear to clear viewport, got:\n%s", drv.model.View())
	}

	// 9) `/update --check` reports newer release
	drv.typeString("/update --check")
	drv.send(tea.KeyMsg{Type: tea.KeyEnter})
	drv.waitUntil(5*time.Second, "/update --check result", func(cur tui.Model) bool {
		return strings.Contains(cur.View(), "Update available: v0.2.0 -> v0.9.0")
	})
}
