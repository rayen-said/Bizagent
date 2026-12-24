package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

const sampleModelsDevJSON = `{
  "groq": {
    "id": "groq",
    "name": "Groq",
    "npm": "@ai-sdk/groq",
    "api": null,
    "env": ["GROQ_API_KEY"],
    "models": {
      "llama-3.3-70b-versatile": {"id": "llama-3.3-70b-versatile", "name": "Llama 3.3 70B", "limit": {"context": 131072}, "cost": {"input": 0.59, "output": 0.79}},
      "llama-3.1-8b-instant": {"id": "llama-3.1-8b-instant", "name": "Llama 3.1 8B", "limit": {"context": 131072}, "cost": {"input": 0.05, "output": 0.08}}
    }
  },
  "openrouter": {
    "id": "openrouter",
    "name": "OpenRouter",
    "npm": "@openrouter/ai-sdk-provider",
    "api": "https://openrouter.ai/api/v1",
    "env": ["OPENROUTER_API_KEY"],
    "models": {
      "google/gemini-2.5-flash": {"id": "google/gemini-2.5-flash", "name": "Gemini 2.5 Flash"},
      "anthropic/claude-3.7-sonnet": {"id": "anthropic/claude-3.7-sonnet", "name": "Claude 3.7 Sonnet"}
    }
  },
  "anthropic": {
    "id": "anthropic",
    "name": "Anthropic",
    "npm": "@ai-sdk/anthropic",
    "api": null,
    "env": ["ANTHROPIC_API_KEY"],
    "models": {
      "claude-3-7-sonnet-latest": {"id": "claude-3-7-sonnet-latest", "name": "Claude 3.7 Sonnet"}
    }
  },
  "google": {
    "id": "google",
    "name": "Google",
    "npm": "@ai-sdk/google",
    "api": null,
    "env": ["GEMINI_API_KEY"],
    "models": {
      "gemini-2.5-flash": {"id": "gemini-2.5-flash", "name": "Gemini 2.5 Flash"}
    }
  }
}`

func TestRegistryFetchCacheTTLAndOfflineFallback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleModelsDevJSON))
	}))

	home := t.TempDir()
	reg := NewRegistry(home)
	reg.EndpointURL = srv.URL
	reg.HTTPClient = srv.Client()

	// 1) Initial live fetch caches models_dev.json and enriches null api URLs
	list1 := reg.ListProviders(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("expected 1 live fetch, got %d", hits.Load())
	}
	if _, err := os.Stat(filepath.Join(home, "cache", "models_dev.json")); err != nil {
		t.Fatalf("expected cache file to exist: %v", err)
	}
	groq, ok := reg.GetProvider(context.Background(), "groq")
	if !ok {
		t.Fatalf("expected groq in registry, got %+v", list1)
	}
	if groq.BaseURL != "https://api.groq.com/openai/v1" || groq.Adapter != "openai_compatible" {
		t.Fatalf("unexpected enriched groq meta: %+v", groq)
	}
	if !reflect.DeepEqual(groq.Models, []string{"llama-3.1-8b-instant", "llama-3.3-70b-versatile"}) {
		t.Fatalf("unexpected groq models: %+v", groq.Models)
	}
	// Custom and Ollama must always be included
	if _, ok := reg.GetProvider(context.Background(), "custom"); !ok {
		t.Fatal("expected custom provider always present")
	}
	if _, ok := reg.GetProvider(context.Background(), "ollama"); !ok {
		t.Fatal("expected ollama provider always present")
	}
	// Alias lookup gemini -> google
	if g, ok := reg.GetProvider(context.Background(), "gemini"); !ok || g.Adapter != "google" {
		t.Fatalf("expected gemini alias to resolve to google adapter, got (%+v, %v)", g, ok)
	}

	// 2) Second call within 24h TTL hits cache without making HTTP calls
	_ = reg.ListProviders(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("expected cache hit with 1 total HTTP call, got %d", hits.Load())
	}

	// 3) Expire TTL and shut down server -> falls back to stale cache
	srv.Close()
	reg.Now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	staleList := reg.ListProviders(context.Background())
	foundOpenRouter := false
	for _, p := range staleList {
		if p.ID == "openrouter" && p.BaseURL == "https://openrouter.ai/api/v1" {
			foundOpenRouter = true
		}
	}
	if !foundOpenRouter {
		t.Fatalf("expected stale cache fallback to include openrouter, got %+v", staleList)
	}

	// 4) Offline with no cache at all -> embedded fallback list
	emptyReg := NewRegistry(t.TempDir())
	emptyReg.EndpointURL = srv.URL // closed
	fallback := emptyReg.ListProviders(context.Background())
	if len(fallback) < 8 {
		t.Fatalf("expected embedded fallback list (>=8 providers), got %d", len(fallback))
	}
	if _, ok := emptyReg.GetProvider(context.Background(), "deepseek"); !ok {
		t.Fatal("expected deepseek in embedded fallback")
	}
	if _, ok := emptyReg.GetProvider(context.Background(), "custom"); !ok {
		t.Fatal("expected custom in embedded fallback")
	}
}

func TestDiscoverModelsOpenAICompatibleAnthropicGoogleAndErrors(t *testing.T) {
	// 1) OpenAI-compatible success + alphabetical sorting
	var capturedAuth string
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		capturedAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"z-model"},{"id":"a-model"},{"id":"m-model"},{"id":"a-model"}]}`))
	}))
	defer oaiSrv.Close()

	models, err := DiscoverModelsWithClient(context.Background(), oaiSrv.Client(), ProviderMeta{
		ID:      "groq",
		BaseURL: oaiSrv.URL + "/v1",
		Adapter: "openai_compatible",
	}, "gsk_test_123")
	if err != nil {
		t.Fatalf("DiscoverModels openai_compatible failed: %v", err)
	}
	if capturedAuth != "Bearer gsk_test_123" {
		t.Fatalf("expected Bearer auth header, got %q", capturedAuth)
	}
	if !reflect.DeepEqual(models, []string{"a-model", "m-model", "z-model"}) {
		t.Fatalf("expected sorted deduplicated models, got %+v", models)
	}

	// 2) Anthropic headers
	var anthKey, anthVer string
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		anthKey = r.Header.Get("x-api-key")
		anthVer = r.Header.Get("anthropic-version")
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-0"},{"id":"claude-3-5-haiku-latest"}]}`))
	}))
	defer anthSrv.Close()

	anthModels, err := DiscoverModelsWithClient(context.Background(), anthSrv.Client(), ProviderMeta{
		ID:      "anthropic",
		BaseURL: anthSrv.URL,
		Adapter: "anthropic",
	}, "sk-ant-key")
	if err != nil {
		t.Fatalf("DiscoverModels anthropic failed: %v", err)
	}
	if anthKey != "sk-ant-key" || anthVer != "2023-06-01" {
		t.Fatalf("unexpected anthropic headers: key=%q ver=%q", anthKey, anthVer)
	}
	if !reflect.DeepEqual(anthModels, []string{"claude-3-5-haiku-latest", "claude-sonnet-4-0"}) {
		t.Fatalf("unexpected anthropic models: %+v", anthModels)
	}

	// 3) Google query param + models/ prefix stripping + pagination + generateContent filter
	var gotQueryKey string
	var gotPageSize string
	googSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotQueryKey = r.URL.Query().Get("key")
		gotPageSize = r.URL.Query().Get("pageSize")
		if r.URL.Query().Get("pageToken") == "" {
			_, _ = w.Write([]byte(`{
				"models": [
					{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]},
					{"name":"models/text-embedding-004","supportedGenerationMethods":["embedContent"]},
					{"name":"models/imagen-3.0-generate-002","supportedGenerationMethods":["predict"]},
					{"name":"models/gemini-2.5-flash-tts","supportedGenerationMethods":["generateContent"]}
				],
				"nextPageToken": "page2"
			}`))
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]}]}`))
	}))
	defer googSrv.Close()

	googModels, err := DiscoverModelsWithClient(context.Background(), googSrv.Client(), ProviderMeta{
		ID:      "google",
		BaseURL: googSrv.URL + "/v1beta",
		Adapter: "google",
	}, "AIza-test")
	if err != nil {
		t.Fatalf("DiscoverModels google failed: %v", err)
	}
	if gotQueryKey != "AIza-test" || gotPageSize != "1000" {
		t.Fatalf("expected key=AIza-test and pageSize=1000, got key=%q pageSize=%q", gotQueryKey, gotPageSize)
	}
	if !reflect.DeepEqual(googModels, []string{"gemini-2.5-flash", "gemini-2.5-pro"}) {
		t.Fatalf("unexpected filtered/paginated google models: %+v", googModels)
	}

	// 4) 401 Unauthorized -> IsAuthError(err) == true
	unauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer unauthSrv.Close()

	_, err = DiscoverModelsWithClient(context.Background(), unauthSrv.Client(), ProviderMeta{
		ID:      "groq",
		BaseURL: unauthSrv.URL + "/v1",
		Adapter: "openai_compatible",
	}, "bad-key")
	if err == nil || !IsAuthError(err) {
		t.Fatalf("expected AuthError on 401, got: %v", err)
	}

	// 5) 404 Not Found -> IsDiscoveryUnsupported(err) == true
	notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFoundSrv.Close()

	_, err = DiscoverModelsWithClient(context.Background(), notFoundSrv.Client(), ProviderMeta{
		ID:      "custom",
		BaseURL: notFoundSrv.URL + "/v1",
		Adapter: "openai_compatible",
	}, "sk-custom")
	if err == nil || !IsDiscoveryUnsupported(err) {
		t.Fatalf("expected UnsupportedDiscoveryError on 404, got: %v", err)
	}
}
