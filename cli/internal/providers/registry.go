package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hermes/bizagent/cli/internal/config"
)

const (
	DefaultModelsDevURL = "https://models.dev/api.json"
	DefaultCacheTTL     = 24 * time.Hour
	defaultFetchTimeout = 5 * time.Second
)

// ModelMeta holds cached pricing and context metadata for a single model from models.dev.
type ModelMeta struct {
	ID              string  `json:"id"`
	Name            string  `json:"name,omitempty"`
	ContextWindow   int     `json:"context_window,omitempty"`
	InputCostPer1M  float64 `json:"input_cost_per_1m,omitempty"`
	OutputCostPer1M float64 `json:"output_cost_per_1m,omitempty"`
	Reasoning       bool    `json:"reasoning,omitempty"`
}

// ProviderMeta describes a BYOK AI provider available for onboarding and live discovery.
type ProviderMeta struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	BaseURL        string      `json:"base_url"`
	Adapter        string      `json:"adapter"` // "openai_compatible", "anthropic", "google"
	EnvVars        []string    `json:"env,omitempty"`
	Models         []string    `json:"models,omitempty"`
	ModelDetails   []ModelMeta `json:"model_details,omitempty"`
	RequiresCustom bool        `json:"requires_custom,omitempty"`
}

// Registry manages fetching, caching, and offline fallback for the models.dev provider directory.
type Registry struct {
	EndpointURL string
	CachePath   string
	TTL         time.Duration
	HTTPClient  *http.Client
	Now         func() time.Time
}

// NewRegistry builds a provider Registry caching models.dev under <homeDir>/cache/models_dev.json.
func NewRegistry(homeDir string) *Registry {
	cachePath := ""
	if strings.TrimSpace(homeDir) != "" {
		cachePath = filepath.Join(homeDir, "cache", "models_dev.json")
	}
	return &Registry{
		EndpointURL: DefaultModelsDevURL,
		CachePath:   cachePath,
		TTL:         DefaultCacheTTL,
		HTTPClient:  &http.Client{Timeout: defaultFetchTimeout},
		Now:         time.Now,
	}
}

// ListProviders returns all known providers using the default bizagent home cache.
func ListProviders() []ProviderMeta {
	home, _ := config.HomeDir("")
	return NewRegistry(home).ListProviders(context.Background())
}

// GetProvider looks up a provider by ID using the default bizagent home cache.
func GetProvider(id string) (ProviderMeta, bool) {
	home, _ := config.HomeDir("")
	return NewRegistry(home).GetProvider(context.Background(), id)
}

// ListProviders returns providers from a fresh 24h cache, live models.dev fetch, stale cache, or embedded fallback.
func (r *Registry) ListProviders(ctx context.Context) []ProviderMeta {
	nowFn := r.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	ttl := r.TTL
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}

	// 1) Try fresh cache (< 24h)
	if r.CachePath != "" {
		if info, err := os.Stat(r.CachePath); err == nil && nowFn().Sub(info.ModTime()) < ttl {
			if raw, rErr := os.ReadFile(r.CachePath); rErr == nil {
				if parsed, pErr := parseModelsDevPayload(raw); pErr == nil && len(parsed) > 0 {
					return mergeAndSortProviders(parsed)
				}
			}
		}
	}

	// 2) Try fetching live models.dev/api.json (5s timeout)
	if raw, err := r.fetchModelsDev(ctx); err == nil {
		if parsed, pErr := parseModelsDevPayload(raw); pErr == nil && len(parsed) > 0 {
			r.writeCache(raw)
			return mergeAndSortProviders(parsed)
		}
	}

	// 3) Offline fallback: stale cache if available
	if r.CachePath != "" {
		if raw, rErr := os.ReadFile(r.CachePath); rErr == nil {
			if parsed, pErr := parseModelsDevPayload(raw); pErr == nil && len(parsed) > 0 {
				return mergeAndSortProviders(parsed)
			}
		}
	}

	// 4) Embedded minimal fallback registry
	return mergeAndSortProviders(embeddedFallbackProviders())
}

// GetProvider looks up a provider by ID (supporting common aliases like gemini -> google and together <-> togetherai).
func (r *Registry) GetProvider(ctx context.Context, id string) (ProviderMeta, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	if target == "" {
		return ProviderMeta{}, false
	}
	all := r.ListProviders(ctx)
	byID := make(map[string]ProviderMeta, len(all))
	for _, p := range all {
		byID[strings.ToLower(p.ID)] = p
	}
	if p, ok := byID[target]; ok {
		return p, true
	}
	switch target {
	case "gemini":
		if p, ok := byID["google"]; ok {
			return p, true
		}
	case "together":
		if p, ok := byID["togetherai"]; ok {
			return p, true
		}
	case "togetherai":
		if p, ok := byID["together"]; ok {
			return p, true
		}
	}
	return ProviderMeta{}, false
}

func (r *Registry) fetchModelsDev(ctx context.Context) ([]byte, error) {
	endpoint := strings.TrimSpace(r.EndpointURL)
	if endpoint == "" {
		endpoint = DefaultModelsDevURL
	}
	hc := r.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultFetchTimeout}
	}
	reqCtx, cancel := context.WithTimeout(ctx, defaultFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "bizagent-cli/1.0")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &httpStatusError{StatusCode: resp.StatusCode}
	}
	// Cap read at 16 MiB to keep cache bounded.
	return io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
}

type httpStatusError struct {
	StatusCode int
}

func (e *httpStatusError) Error() string {
	return http.StatusText(e.StatusCode)
}

func (r *Registry) writeCache(raw []byte) {
	if r.CachePath == "" || len(raw) == 0 {
		return
	}
	dir := filepath.Dir(r.CachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp := r.CachePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, r.CachePath)
}

type rawModelsDevProvider struct {
	ID     string                       `json:"id"`
	Name   string                       `json:"name"`
	API    string                       `json:"api"`
	NPM    string                       `json:"npm"`
	Env    []string                     `json:"env"`
	Models map[string]rawModelsDevModel `json:"models"`
}

type rawModelsDevModel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Reasoning bool   `json:"reasoning"`
	Limit     struct {
		Context int `json:"context"`
	} `json:"limit"`
	Cost struct {
		Input  float64 `json:"input"`
		Output float64 `json:"output"`
	} `json:"cost"`
}

var knownBaseURLs = map[string]string{
	"openai":     "https://api.openai.com/v1",
	"anthropic":  "https://api.anthropic.com",
	"google":     "https://generativelanguage.googleapis.com/v1beta",
	"gemini":     "https://generativelanguage.googleapis.com/v1beta",
	"openrouter": "https://openrouter.ai/api/v1",
	"groq":       "https://api.groq.com/openai/v1",
	"deepseek":   "https://api.deepseek.com/v1",
	"mistral":    "https://api.mistral.ai/v1",
	"together":   "https://api.together.xyz/v1",
	"togetherai": "https://api.together.xyz/v1",
	"nvidia":     "https://integrate.api.nvidia.com/v1",
	"xai":        "https://api.x.ai/v1",
	"cerebras":   "https://api.cerebras.ai/v1",
	"perplexity": "https://api.perplexity.ai",
	"deepinfra":  "https://api.deepinfra.com/v1/openai",
	"fireworks":  "https://api.fireworks.ai/inference/v1",
	"cohere":     "https://api.cohere.ai/compatibility/v1",
	"ollama":     config.DefaultOllamaBaseURL,
}

func parseModelsDevPayload(raw []byte) ([]ProviderMeta, error) {
	var decoded map[string]rawModelsDevProvider
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}
	out := make([]ProviderMeta, 0, len(decoded))
	for key, entry := range decoded {
		id := strings.ToLower(strings.TrimSpace(entry.ID))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(key))
		}
		if id == "" {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = config.DefaultDisplayName(id)
		}
		adapter := inferAdapterFromRegistry(id, entry.NPM)
		baseURL := strings.TrimSpace(entry.API)
		if baseURL == "" {
			baseURL = knownBaseURLs[id]
		}
		// Ensure DeepSeek and OpenAI-style bare hosts work cleanly with /models & chat completions
		if id == "deepseek" && strings.TrimRight(baseURL, "/") == "https://api.deepseek.com" {
			baseURL = "https://api.deepseek.com/v1"
		}

		modelIDs := make([]string, 0, len(entry.Models))
		details := make([]ModelMeta, 0, len(entry.Models))
		for mKey, m := range entry.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				mid = strings.TrimSpace(mKey)
			}
			if mid == "" {
				continue
			}
			modelIDs = append(modelIDs, mid)
			details = append(details, ModelMeta{
				ID:              mid,
				Name:            strings.TrimSpace(m.Name),
				ContextWindow:   m.Limit.Context,
				InputCostPer1M:  m.Cost.Input,
				OutputCostPer1M: m.Cost.Output,
				Reasoning:       m.Reasoning,
			})
		}
		sort.Strings(modelIDs)
		sort.Slice(details, func(i, j int) bool { return details[i].ID < details[j].ID })

		out = append(out, ProviderMeta{
			ID:           id,
			Name:         name,
			BaseURL:      baseURL,
			Adapter:      adapter,
			EnvVars:      entry.Env,
			Models:       modelIDs,
			ModelDetails: details,
		})
	}
	return out, nil
}

func inferAdapterFromRegistry(id, npm string) string {
	lowerNPM := strings.ToLower(strings.TrimSpace(npm))
	if id == "anthropic" || lowerNPM == "@ai-sdk/anthropic" {
		return "anthropic"
	}
	if id == "google" || id == "gemini" || lowerNPM == "@ai-sdk/google" {
		return "google"
	}
	return "openai_compatible"
}

func embeddedFallbackProviders() []ProviderMeta {
	return []ProviderMeta{
		{
			ID:      "openai",
			Name:    "OpenAI",
			BaseURL: knownBaseURLs["openai"],
			Adapter: "openai_compatible",
			EnvVars: []string{"OPENAI_API_KEY"},
			Models:  []string{"gpt-4.1", "gpt-4.1-mini", "gpt-4o", "gpt-4o-mini", "o3-mini"},
		},
		{
			ID:      "anthropic",
			Name:    "Anthropic",
			BaseURL: knownBaseURLs["anthropic"],
			Adapter: "anthropic",
			EnvVars: []string{"ANTHROPIC_API_KEY"},
			Models:  []string{"claude-3-5-haiku-latest", "claude-3-7-sonnet-latest", "claude-sonnet-4-0"},
		},
		{
			ID:      "google",
			Name:    "Google",
			BaseURL: knownBaseURLs["google"],
			Adapter: "google",
			EnvVars: []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
			Models:  []string{"gemini-2.0-flash", "gemini-2.5-flash", "gemini-2.5-pro"},
		},
		{
			ID:      "openrouter",
			Name:    "OpenRouter",
			BaseURL: knownBaseURLs["openrouter"],
			Adapter: "openai_compatible",
			EnvVars: []string{"OPENROUTER_API_KEY"},
			Models:  []string{"anthropic/claude-3.7-sonnet", "google/gemini-2.5-flash", "openai/gpt-4o-mini"},
		},
		{
			ID:      "groq",
			Name:    "Groq",
			BaseURL: knownBaseURLs["groq"],
			Adapter: "openai_compatible",
			EnvVars: []string{"GROQ_API_KEY"},
			Models:  []string{"llama-3.1-8b-instant", "llama-3.3-70b-versatile"},
		},
		{
			ID:      "deepseek",
			Name:    "DeepSeek",
			BaseURL: knownBaseURLs["deepseek"],
			Adapter: "openai_compatible",
			EnvVars: []string{"DEEPSEEK_API_KEY"},
			Models:  []string{"deepseek-chat", "deepseek-reasoner"},
		},
		{
			ID:      "mistral",
			Name:    "Mistral",
			BaseURL: knownBaseURLs["mistral"],
			Adapter: "openai_compatible",
			EnvVars: []string{"MISTRAL_API_KEY"},
			Models:  []string{"mistral-large-latest", "mistral-small-latest"},
		},
		{
			ID:      "together",
			Name:    "Together AI",
			BaseURL: knownBaseURLs["together"],
			Adapter: "openai_compatible",
			EnvVars: []string{"TOGETHER_API_KEY"},
			Models:  []string{"deepseek-ai/DeepSeek-R1", "meta-llama/Llama-3.3-70B-Instruct-Turbo"},
		},
		{
			ID:      "nvidia",
			Name:    "NVIDIA",
			BaseURL: knownBaseURLs["nvidia"],
			Adapter: "openai_compatible",
			EnvVars: []string{"NVIDIA_API_KEY"},
			Models:  []string{"meta/llama-3.1-8b-instruct", "meta/llama-3.3-70b-instruct"},
		},
		{
			ID:      "xai",
			Name:    "xAI",
			BaseURL: knownBaseURLs["xai"],
			Adapter: "openai_compatible",
			EnvVars: []string{"XAI_API_KEY"},
			Models:  []string{"grok-3", "grok-3-mini"},
		},
		{
			ID:      "ollama",
			Name:    "Ollama (Local)",
			BaseURL: config.DefaultOllamaBaseURL,
			Adapter: "openai_compatible",
			Models:  []string{"llama3.2", "qwen2.5"},
		},
		{
			ID:             "custom",
			Name:           "Custom (OpenAI-Compatible)",
			BaseURL:        "",
			Adapter:        "openai_compatible",
			RequiresCustom: true,
		},
	}
}

var featuredRank = map[string]int{
	"openai":     1,
	"anthropic":  2,
	"google":     3,
	"openrouter": 4,
	"groq":       5,
	"deepseek":   6,
	"mistral":    7,
	"togetherai": 8,
	"together":   9,
	"nvidia":     10,
	"xai":        11,
	"ollama":     12,
	"custom":     13,
}

func mergeAndSortProviders(primary []ProviderMeta) []ProviderMeta {
	byID := make(map[string]ProviderMeta, len(primary)+2)
	for _, p := range primary {
		byID[strings.ToLower(p.ID)] = p
	}
	// Always ensure ollama and custom are present.
	if _, ok := byID["ollama"]; !ok {
		byID["ollama"] = ProviderMeta{
			ID:      "ollama",
			Name:    "Ollama (Local)",
			BaseURL: config.DefaultOllamaBaseURL,
			Adapter: "openai_compatible",
			Models:  []string{"llama3.2", "qwen2.5"},
		}
	}
	byID["custom"] = ProviderMeta{
		ID:             "custom",
		Name:           "Custom (OpenAI-Compatible)",
		BaseURL:        "",
		Adapter:        "openai_compatible",
		RequiresCustom: true,
	}

	out := make([]ProviderMeta, 0, len(byID))
	for _, p := range byID {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, okI := featuredRank[out[i].ID]
		rj, okJ := featuredRank[out[j].ID]
		if okI && okJ {
			return ri < rj
		}
		if okI {
			return true
		}
		if okJ {
			return false
		}
		return out[i].ID < out[j].ID
	})
	return out
}
