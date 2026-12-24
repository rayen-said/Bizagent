package onboard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
)

func TestHuhFormsConstructCleanly(t *testing.T) {
	state := &FormState{
		Provider:       "openai",
		FastModel:      "gpt-4o-mini",
		ReasoningModel: "gpt-4o",
		DailyCap:       "5.00",
		MonthlyCap:     "50.00",
		RunTest:        true,
	}
	if f1 := BuildProviderSelectForm(state); f1 == nil {
		t.Fatal("expected non-nil provider select form")
	}
	if f2 := BuildCredentialsForm(state); f2 == nil {
		t.Fatal("expected non-nil credentials form for openai")
	}

	ollamaState := &FormState{
		Provider:       "ollama",
		BaseURL:        config.DefaultOllamaBaseURL,
		FastModel:      "llama3.2",
		ReasoningModel: "qwen2.5",
		DailyCap:       "0",
		MonthlyCap:     "0",
	}
	if f3 := BuildCredentialsForm(ollamaState); f3 == nil {
		t.Fatal("expected non-nil credentials form for ollama")
	}
}

func TestOnboardStoresKeyInRealOSKeyringAndTestsDaemonConnection(t *testing.T) {
	// Use an isolated keyring service name so real user credentials are never touched.
	t.Setenv("BIZAGENT_KEYRING_SERVICE", fmt.Sprintf("bizagent-unit-test-%d", os.Getpid()))
	secrets := config.NewOSKeyringStore()
	t.Cleanup(func() {
		_ = secrets.DeleteAPIKey("openai")
	})

	var receivedTestReq client.ProviderTestRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/providers/test" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedTestReq); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"provider":"openai","model":"gpt-4o-mini","latency_ms":42}`))
	}))
	defer srv.Close()

	daemonClient, err := client.NewFromDescriptor(&client.DaemonDescriptor{
		Transport: "tcp",
		Endpoint:  srv.URL,
		AuthToken: "tok",
	})
	if err != nil {
		t.Fatalf("NewFromDescriptor: %v", err)
	}

	home := t.TempDir()
	var out bytes.Buffer
	res, err := RunNonInteractive(context.Background(), Options{
		HomeDir:       home,
		Provider:      "openai",
		APIKey:        "sk-real-keyring-test-9876",
		DailyCapUSD:   8.0,
		MonthlyCapUSD: 80.0,
		Secrets:       secrets,
		DaemonClient:  daemonClient,
		Out:           &out,
	})
	if err != nil {
		t.Fatalf("RunNonInteractive failed: %v", err)
	}
	if !res.KeyStoredInKeyring {
		t.Fatal("expected KeyStoredInKeyring == true")
	}
	if !res.ConnectionTested || !res.ConnectionOK || res.LatencyMS != 42 {
		t.Fatalf("unexpected connection test result: %+v", res)
	}

	// Verify real OS keyring round-trip
	gotKey, err := secrets.GetAPIKey("openai")
	if err != nil {
		t.Fatalf("OSKeyringStore.GetAPIKey failed: %v", err)
	}
	if gotKey != "sk-real-keyring-test-9876" {
		t.Fatalf("got key %q, want sk-real-keyring-test-9876", gotKey)
	}

	// Verify secret is NEVER written to config.json
	cfgBytes, err := os.ReadFile(config.ConfigPath(home))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if strings.Contains(string(cfgBytes), "sk-real-keyring-test-9876") {
		t.Fatalf("secret leaked into config.json:\n%s", string(cfgBytes))
	}

	// Verify connection test sent the key to daemon /v1/providers/test
	if receivedTestReq.Provider != "openai" || receivedTestReq.APIKey == nil || *receivedTestReq.APIKey != "sk-real-keyring-test-9876" {
		t.Fatalf("unexpected provider test request: %+v", receivedTestReq)
	}
}

func TestOnboardValidationRejectsEmptyCloudKeyAndAllowsOllama(t *testing.T) {
	home := t.TempDir()
	secrets := config.NewMemorySecretStore()

	_, err := RunNonInteractive(context.Background(), Options{
		HomeDir:  home,
		Provider: "anthropic",
		APIKey:   "",
		SkipTest: true,
		Secrets:  secrets,
		Out:      &bytes.Buffer{},
	})
	if err == nil {
		t.Fatal("expected error when cloud provider API key is empty")
	}

	res, err := RunNonInteractive(context.Background(), Options{
		HomeDir:  home,
		Provider: "ollama",
		SkipTest: true,
		Secrets:  secrets,
		Out:      &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("expected ollama without key to succeed, got: %v", err)
	}
	if res.Config.BaseURL != config.DefaultOllamaBaseURL {
		t.Fatalf("expected default ollama base URL, got %q", res.Config.BaseURL)
	}
}

func TestOnboardSupportsUniversalProvidersAndLocalCustomWithoutKey(t *testing.T) {
	home := t.TempDir()
	secrets := config.NewMemorySecretStore()

	// 1) Configure non-hardcoded Groq provider
	resGroq, err := RunNonInteractive(context.Background(), Options{
		HomeDir:        home,
		Provider:       "groq",
		APIKey:         "gsk_unit_test_key",
		FastModel:      "llama-3.1-8b-instant",
		ReasoningModel: "llama-3.3-70b-versatile",
		SkipTest:       true,
		Secrets:        secrets,
		Out:            &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("RunNonInteractive groq failed: %v", err)
	}
	if resGroq.Config.ActiveProvider != "groq" || resGroq.Config.Adapter != "openai_compatible" {
		t.Fatalf("unexpected groq config: %+v", resGroq.Config)
	}
	if resGroq.Config.BaseURL != "https://api.groq.com/openai/v1" {
		t.Fatalf("expected enriched groq base_url, got %q", resGroq.Config.BaseURL)
	}

	// 2) Add a custom localhost OpenAI-compatible provider without API key -> preserves groq in providers map
	resLocal, err := RunNonInteractive(context.Background(), Options{
		HomeDir:        home,
		Provider:       "lmstudio",
		BaseURL:        "http://127.0.0.1:1234/v1",
		FastModel:      "qwen2.5-coder",
		ReasoningModel: "qwen2.5-coder",
		SkipTest:       true,
		Secrets:        secrets,
		Out:            &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("RunNonInteractive local lmstudio failed: %v", err)
	}
	if len(resLocal.Config.Providers) != 2 {
		t.Fatalf("expected both groq and lmstudio preserved in config.json, got %+v", resLocal.Config.Providers)
	}
	if _, ok := resLocal.Config.Providers["groq"]; !ok {
		t.Fatal("expected groq entry preserved after adding lmstudio")
	}

	// Verify model selector form builds for both live list and manual fallback
	st := &FormState{Provider: "groq", FastModel: "llama-3.1-8b-instant", ReasoningModel: "llama-3.3-70b-versatile"}
	if f := BuildModelSelectForm(st, []string{"llama-3.1-8b-instant", "llama-3.3-70b-versatile"}, "Live"); f == nil {
		t.Fatal("expected non-nil live model select form")
	}
	if f := BuildModelSelectForm(st, nil, "Manual"); f == nil {
		t.Fatal("expected non-nil manual model input form")
	}
}

func TestOnboardEmptyDaemonConnectionErrorPrintsClearDiagnostic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/config/credentials":
			_, _ = w.Write([]byte(`{"configured":true,"provider_id":"google","provider":"google","adapter":"google","tier_fast_model":"gemini-4-helium","tier_reasoning_model":"gemini-4-neon"}`))
		case "/v1/providers/test":
			// Simulate older daemon returning TimeoutError with empty string error
			_, _ = w.Write([]byte(`{"ok":false,"provider":"google","model":"gemini-4-helium","latency_ms":15000,"error":""}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	daemonClient, err := client.NewFromDescriptor(&client.DaemonDescriptor{
		Transport: "tcp",
		Endpoint:  srv.URL,
		AuthToken: "tok",
	})
	if err != nil {
		t.Fatalf("NewFromDescriptor: %v", err)
	}

	var out bytes.Buffer
	res, err := RunNonInteractive(context.Background(), Options{
		HomeDir:        t.TempDir(),
		Provider:       "google",
		APIKey:         "AIza-test-key",
		FastModel:      "gemini-4-helium",
		ReasoningModel: "gemini-4-neon",
		Secrets:        config.NewMemorySecretStore(),
		DaemonClient:   daemonClient,
		Out:            &out,
	})
	if err != nil {
		t.Fatalf("RunNonInteractive failed: %v", err)
	}
	if res.ConnectionOK {
		t.Fatal("expected ConnectionOK == false")
	}
	if strings.TrimSpace(res.ConnectionError) == "" {
		t.Fatal("expected non-empty fallback ConnectionError")
	}
	if !strings.Contains(out.String(), "probe timed out") || !strings.Contains(out.String(), "bizagent model set") {
		t.Fatalf("expected clear diagnostic + model switch tip, got:\n%s", out.String())
	}
}
