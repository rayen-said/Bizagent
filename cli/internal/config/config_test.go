package config

import (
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

	loaded, err := Load(home)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Provider != "openai" {
		t.Fatalf("expected provider openai, got %q", loaded.Provider)
	}
	if loaded.TierFastModel != "gpt-4o-mini" || loaded.TierReasoningModel != "gpt-4o" {
		t.Fatalf("unexpected default models: %+v", loaded)
	}
	if loaded.DailyCapUSD != DefaultDailyCapUSD || loaded.MonthlyCapUSD != DefaultMonthlyCapUSD {
		t.Fatalf("unexpected default caps: %+v", loaded)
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
