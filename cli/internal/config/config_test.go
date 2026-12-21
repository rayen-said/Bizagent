package config

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestSaveAndLoadConfigNoSecretFields(t *testing.T) {
	home := t.TempDir()
	err := Save(home, Config{Provider: "openai"})
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	raw, err := os.ReadFile(ConfigPath(home))
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if strings.Contains(string(raw), "api_key") {
		t.Fatalf("config.json must never contain api_key field, got:\n%s", string(raw))
	}

	// Verify universal active_provider + providers JSON schema on disk
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal raw config.json: %v", err)
	}
	if parsed["active_provider"] != "openai" {
		t.Fatalf("expected active_provider=openai, got %+v", parsed)
	}
	if _, ok := parsed["providers"].(map[string]any); !ok {
		t.Fatalf("expected providers map in config.json, got %+v", parsed)
	}

	loaded, err := Load(home)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.ActiveProvider != "openai" || loaded.Provider != "openai" {
		t.Fatalf("expected provider openai, got %+v", loaded)
	}
	if loaded.Adapter != "openai_compatible" {
		t.Fatalf("expected adapter openai_compatible, got %q", loaded.Adapter)
	}
	if loaded.TierFastModel != "gpt-4o-mini" || loaded.TierReasoningModel != "gpt-4o" {
		t.Fatalf("unexpected default models: %+v", loaded)
	}
	if loaded.DailyCapUSD != DefaultDailyCapUSD || loaded.MonthlyCapUSD != DefaultMonthlyCapUSD {
		t.Fatalf("unexpected default caps: %+v", loaded)
	}
}

func TestMultiProviderUpsertSwitchAndLegacyMigration(t *testing.T) {
	home := t.TempDir()

	// 1) Legacy single-provider config.json migrates transparently on Load
	legacyJSON := `{"provider":"anthropic","tier_fast_model":"claude-3-5-haiku-latest","tier_reasoning_model":"claude-3-7-sonnet-latest","daily_cap_usd":9.0,"monthly_cap_usd":90.0}`
	if err := os.WriteFile(ConfigPath(home), []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	loaded, err := Load(home)
	if err != nil {
		t.Fatalf("Load legacy failed: %v", err)
	}
	if loaded.ActiveProvider != "anthropic" || loaded.Adapter != "anthropic" {
		t.Fatalf("unexpected migrated config: %+v", loaded)
	}

	// 2) Upsert OpenRouter and switch between providers
	loaded.UpsertProvider("openrouter", ProviderConfig{
		Name:               "OpenRouter",
		BaseURL:            "https://openrouter.ai/api/v1",
		Adapter:            "openai_compatible",
		TierFastModel:      "google/gemini-2.5-flash",
		TierReasoningModel: "anthropic/claude-3.7-sonnet",
	}, true)
	if err := Save(home, *loaded); err != nil {
		t.Fatalf("Save multi-provider failed: %v", err)
	}

	reloaded, err := Load(home)
	if err != nil {
		t.Fatalf("Reload multi-provider failed: %v", err)
	}
	if reloaded.ActiveProvider != "openrouter" || reloaded.BaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("expected active openrouter, got %+v", reloaded)
	}
	if len(reloaded.Providers) != 2 {
		t.Fatalf("expected 2 configured providers, got %+v", reloaded.Providers)
	}
	if err := reloaded.SwitchProvider("anthropic"); err != nil {
		t.Fatalf("SwitchProvider failed: %v", err)
	}
	if reloaded.Provider != "anthropic" || reloaded.TierReasoningModel != "claude-3-7-sonnet-latest" {
		t.Fatalf("expected switched anthropic fields, got %+v", reloaded)
	}
}

func TestIsLocalEndpointAndKeyringAccountFormat(t *testing.T) {
	if !IsLocalEndpoint("ollama", "") {
		t.Fatal("expected ollama to be local")
	}
	if !IsLocalEndpoint("custom", "http://127.0.0.1:1234/v1") {
		t.Fatal("expected 127.0.0.1 custom URL to be local")
	}
	if !IsLocalEndpoint("custom", "http://localhost:8000/v1") {
		t.Fatal("expected localhost custom URL to be local")
	}
	if IsLocalEndpoint("groq", "https://api.groq.com/openai/v1") {
		t.Fatal("expected groq cloud URL not to be local")
	}
	if got := KeyringAccount("OpenRouter"); got != "provider:openrouter" {
		t.Fatalf("KeyringAccount = %q, want provider:openrouter", got)
	}
}

func TestHomeDirResolution(t *testing.T) {
	t.Setenv("BIZAGENT_HOME", "/custom/env/home")
	got, err := HomeDir("")
	if err != nil {
		t.Fatalf("HomeDir env failed: %v", err)
	}
	if !strings.HasSuffix(strings.ReplaceAll(got, "\\", "/"), "/custom/env/home") {
		t.Fatalf("unexpected HomeDir from env: %q", got)
	}

	gotOverride, err := HomeDir("/explicit/flag/home")
	if err != nil {
		t.Fatalf("HomeDir override failed: %v", err)
	}
	if !strings.HasSuffix(strings.ReplaceAll(gotOverride, "\\", "/"), "/explicit/flag/home") {
		t.Fatalf("unexpected HomeDir from override: %q", gotOverride)
	}
}

func TestMemorySecretStoreRoundTrip(t *testing.T) {
	store := NewMemorySecretStore()
	if err := store.SetAPIKey("anthropic", "sk-ant-123"); err != nil {
		t.Fatalf("SetAPIKey: %v", err)
	}
	got, err := store.GetAPIKey("anthropic")
	if err != nil || got != "sk-ant-123" {
		t.Fatalf("GetAPIKey = (%q, %v), want sk-ant-123", got, err)
	}
	if err := store.DeleteAPIKey("anthropic"); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}
	if _, err := store.GetAPIKey("anthropic"); err == nil {
		t.Fatal("expected error after DeleteAPIKey")
	}
}

func TestConfigPreferencesDefaultTierAutoUpdateAndNoIcons(t *testing.T) {
	home := t.TempDir()
	cfg := Config{
		Provider:    "openai",
		DefaultTier: "reasoning",
		NoIcons:     true,
	}
	if !cfg.AutoUpdateEnabled() {
		t.Fatal("expected AutoUpdateEnabled default true")
	}
	cfg.SetAutoUpdate(false)
	if err := Save(home, cfg); err != nil {
		t.Fatalf("Save preferences failed: %v", err)
	}

	loaded, err := Load(home)
	if err != nil {
		t.Fatalf("Load preferences failed: %v", err)
	}
	if loaded.DefaultTier != "tier_reasoning" {
		t.Fatalf("expected DefaultTier=tier_reasoning, got %q", loaded.DefaultTier)
	}
	if loaded.AutoUpdateEnabled() {
		t.Fatal("expected AutoUpdateEnabled=false after SetAutoUpdate(false)")
	}
	if !loaded.NoIcons {
		t.Fatal("expected NoIcons=true persisted")
	}
}
