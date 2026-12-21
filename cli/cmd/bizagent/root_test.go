package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hermes/bizagent/cli/internal/config"
)

func TestRootSubcommandsRegistered(t *testing.T) {
	root := NewRootCmd()
	want := map[string]bool{
		"init":     false,
		"tui":      false,
		"run":      false,
		"daemon":   false,
		"update":   false,
		"model":    false,
		"usage":    false,
		"settings": false,
	}
	for _, sub := range root.Commands() {
		if _, ok := want[sub.Name()]; ok {
			want[sub.Name()] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("expected subcommand %q to be registered on root command", name)
		}
	}

	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("root --help failed: %v", err)
	}
	out := buf.String()
	for _, expected := range []string{"init", "tui", "run", "daemon", "update", "model", "usage", "settings", "--no-icons", "--home", "--update", "--check-update"} {
		if !strings.Contains(out, expected) {
			t.Errorf("expected help output to mention %q, got:\n%s", expected, out)
		}
	}
}

func TestUpdateCheckFlagAndSettingsModelUsageCLICommands(t *testing.T) {
	home := t.TempDir()
	if err := config.Save(home, config.Config{
		Provider:           "groq",
		TierFastModel:      "llama-3.1-8b-instant",
		TierReasoningModel: "llama-3.3-70b-versatile",
		DailyCapUSD:        5.0,
		MonthlyCapUSD:      50.0,
	}); err != nil {
		t.Fatalf("config.Save: %v", err)
	}

	// 1) `bizagent --check-update` queries GitHub Releases API
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v0.9.0","html_url":"https://github.com/rayen-said/Bizagent/releases/tag/v0.9.0","assets":[]}`))
	}))
	defer ghSrv.Close()
	t.Setenv("BIZAGENT_UPDATE_API_URL", ghSrv.URL)

	var out bytes.Buffer
	root := NewRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"--home", home, "--check-update"})
	if err := root.Execute(); err != nil {
		t.Fatalf("--check-update failed: %v", err)
	}
	if !strings.Contains(out.String(), "Update available:") || !strings.Contains(out.String(), "v0.9.0") {
		t.Fatalf("unexpected --check-update output:\n%s", out.String())
	}

	// 2) `bizagent settings set daily-cap 15` and `bizagent settings show`
	out.Reset()
	rootSet := NewRootCmd()
	rootSet.SetOut(&out)
	rootSet.SetArgs([]string{"--home", home, "settings", "set", "daily-cap", "15"})
	if err := rootSet.Execute(); err != nil {
		t.Fatalf("settings set failed: %v", err)
	}
	out.Reset()
	rootShow := NewRootCmd()
	rootShow.SetOut(&out)
	rootShow.SetArgs([]string{"--home", home, "settings", "show"})
	if err := rootShow.Execute(); err != nil {
		t.Fatalf("settings show failed: %v", err)
	}
	if !strings.Contains(out.String(), "$15.00") {
		t.Fatalf("expected $15.00 in settings show output:\n%s", out.String())
	}

	// 3) `bizagent model set --fast gemma2-9b-it` & `bizagent usage`
	out.Reset()
	rootMod := NewRootCmd()
	rootMod.SetOut(&out)
	rootMod.SetArgs([]string{"--home", home, "model", "set", "--fast", "gemma2-9b-it"})
	if err := rootMod.Execute(); err != nil {
		t.Fatalf("model set failed: %v", err)
	}
	if !strings.Contains(out.String(), "fast=gemma2-9b-it") {
		t.Fatalf("unexpected model set output:\n%s", out.String())
	}

	out.Reset()
	rootUsage := NewRootCmd()
	rootUsage.SetOut(&out)
	rootUsage.SetArgs([]string{"--home", home, "usage"})
	if err := rootUsage.Execute(); err != nil {
		t.Fatalf("usage failed: %v", err)
	}
	if !strings.Contains(out.String(), "groq") || !strings.Contains(out.String(), "$15.00") {
		t.Fatalf("unexpected usage output:\n%s", out.String())
	}
}
