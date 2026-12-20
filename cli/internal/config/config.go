package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

const (
	DefaultKeyringService = "bizagent"
	DefaultDailyCapUSD    = 5.0
	DefaultMonthlyCapUSD  = 50.0
	DefaultOllamaBaseURL  = "http://127.0.0.1:11434/v1"
)

var ValidProviders = []string{"openai", "anthropic", "gemini", "ollama"}

// ModelDefaults holds default tier_fast and tier_reasoning model names for a provider.
type ModelDefaults struct {
	Fast      string
	Reasoning string
}

// DefaultsForProvider returns default model names matching Track B agent/bizagent/router.py.
func DefaultsForProvider(provider string) ModelDefaults {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai":
		return ModelDefaults{Fast: "gpt-4o-mini", Reasoning: "gpt-4o"}
	case "anthropic":
		return ModelDefaults{Fast: "claude-3-5-haiku-latest", Reasoning: "claude-sonnet-4-0"}
	case "gemini":
		return ModelDefaults{Fast: "gemini-2.5-flash", Reasoning: "gemini-2.5-pro"}
	case "ollama":
		return ModelDefaults{Fast: "llama3.2", Reasoning: "qwen2.5"}
	default:
		return ModelDefaults{Fast: "gpt-4o-mini", Reasoning: "gpt-4o"}
	}
}

// IsValidProvider checks whether provider is one of the 4 supported BYOK providers.
func IsValidProvider(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	for _, candidate := range ValidProviders {
		if p == candidate {
			return true
		}
	}
	return false
}

// Config stores non-secret local CLI configuration in <home>/config.json.
// API keys MUST NEVER be stored in this struct or serialized to disk.
type Config struct {
	Provider           string  `json:"provider"`
	BaseURL            string  `json:"base_url,omitempty"`
	TierFastModel      string  `json:"tier_fast_model"`
	TierReasoningModel string  `json:"tier_reasoning_model"`
	DailyCapUSD        float64 `json:"daily_cap_usd"`
	MonthlyCapUSD      float64 `json:"monthly_cap_usd"`
}

// Normalize fills default models and spend caps and validates provider.
func (c *Config) Normalize() error {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	if !IsValidProvider(c.Provider) {
		return fmt.Errorf("unsupported provider %q (supported: %s)", c.Provider, strings.Join(ValidProviders, ", "))
	}
	defaults := DefaultsForProvider(c.Provider)
	if strings.TrimSpace(c.TierFastModel) == "" {
		c.TierFastModel = defaults.Fast
	}
	if strings.TrimSpace(c.TierReasoningModel) == "" {
		c.TierReasoningModel = defaults.Reasoning
	}
	if c.Provider == "ollama" && strings.TrimSpace(c.BaseURL) == "" {
		c.BaseURL = DefaultOllamaBaseURL
	}
	if c.DailyCapUSD <= 0 {
		c.DailyCapUSD = DefaultDailyCapUSD
	}
	if c.MonthlyCapUSD <= 0 {
		c.MonthlyCapUSD = DefaultMonthlyCapUSD
	}
	return nil
}

// HomeDir resolves --home flag -> BIZAGENT_HOME env -> ~/.bizagent.
func HomeDir(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return filepath.Clean(override), nil
	}
	if envHome := strings.TrimSpace(os.Getenv("BIZAGENT_HOME")); envHome != "" {
		return filepath.Clean(envHome), nil
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(userHome, ".bizagent"), nil
}

// ConfigPath returns <homeDir>/config.json.
func ConfigPath(homeDir string) string {
	return filepath.Join(homeDir, "config.json")
}

// Save writes non-secret Config to <homeDir>/config.json.
func Save(homeDir string, cfg Config) error {
	if err := cfg.Normalize(); err != nil {
		return err
	}
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(ConfigPath(homeDir), raw, 0o600); err != nil {
		return fmt.Errorf("write config.json: %w", err)
	}
	return nil
}

// Load reads <homeDir>/config.json.
func Load(homeDir string) (*Config, error) {
	raw, err := os.ReadFile(ConfigPath(homeDir))
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config.json: %w", err)
	}
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// SecretStore abstracts BYOK API key storage in the OS keyring.
type SecretStore interface {
	SetAPIKey(provider, apiKey string) error
	GetAPIKey(provider string) (string, error)
	DeleteAPIKey(provider string) error
}

// OSKeyringStore stores BYOK credentials in the native OS keyring via zalando/go-keyring.
type OSKeyringStore struct {
	Service string
}

// NewOSKeyringStore returns an OSKeyringStore honoring BIZAGENT_KEYRING_SERVICE for test isolation.
func NewOSKeyringStore() *OSKeyringStore {
	svc := strings.TrimSpace(os.Getenv("BIZAGENT_KEYRING_SERVICE"))
	if svc == "" {
		svc = DefaultKeyringService
	}
	return &OSKeyringStore{Service: svc}
}

func keyringAccount(provider string) string {
	return "api_key:" + strings.ToLower(strings.TrimSpace(provider))
}

func (s *OSKeyringStore) SetAPIKey(provider, apiKey string) error {
	return keyring.Set(s.Service, keyringAccount(provider), apiKey)
}

func (s *OSKeyringStore) GetAPIKey(provider string) (string, error) {
	return keyring.Get(s.Service, keyringAccount(provider))
}

func (s *OSKeyringStore) DeleteAPIKey(provider string) error {
	err := keyring.Delete(s.Service, keyringAccount(provider))
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// MemorySecretStore is an in-memory SecretStore for unit tests.
type MemorySecretStore struct {
	mu   sync.RWMutex
	keys map[string]string
}

func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{keys: make(map[string]string)}
}

func (m *MemorySecretStore) SetAPIKey(provider, apiKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[keyringAccount(provider)] = apiKey
	return nil
}

func (m *MemorySecretStore) GetAPIKey(provider string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	val, ok := m.keys[keyringAccount(provider)]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return val, nil
}

func (m *MemorySecretStore) DeleteAPIKey(provider string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, keyringAccount(provider))
	return nil
}
