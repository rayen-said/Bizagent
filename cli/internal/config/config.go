package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

const (
	DefaultKeyringService = "bizagent"
	DefaultDailyCapUSD    = 5.0
	DefaultMonthlyCapUSD  = 50.0
	DefaultOllamaBaseURL  = "http://127.0.0.1:11434/v1"
	DefaultOpenAIBaseURL  = "https://api.openai.com/v1"
)

// ValidProviders lists featured built-in provider IDs (arbitrary provider IDs are also accepted).
var ValidProviders = []string{
	"openai",
	"anthropic",
	"google",
	"gemini",
	"openrouter",
	"groq",
	"deepseek",
	"mistral",
	"together",
	"nvidia",
	"xai",
	"ollama",
	"custom",
}

// ModelDefaults holds default tier_fast and tier_reasoning model names for a provider.
type ModelDefaults struct {
	Fast      string
	Reasoning string
}

// InferAdapter resolves the PydanticAI runtime adapter for a provider ID.
func InferAdapter(providerID, explicitAdapter string) string {
	a := strings.ToLower(strings.TrimSpace(explicitAdapter))
	id := strings.ToLower(strings.TrimSpace(providerID))
	if a == "anthropic" || id == "anthropic" {
		return "anthropic"
	}
	if a == "google" || a == "gemini" || id == "google" || id == "gemini" {
		return "google"
	}
	return "openai_compatible"
}

// DefaultBaseURLForProvider returns the canonical API base URL for common providers.
func DefaultBaseURLForProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai":
		return DefaultOpenAIBaseURL
	case "anthropic":
		return "https://api.anthropic.com"
	case "google", "gemini":
		return "https://generativelanguage.googleapis.com/v1beta"
	case "openrouter":
		return "https://openrouter.ai/api/v1"
	case "groq":
		return "https://api.groq.com/openai/v1"
	case "deepseek":
		return "https://api.deepseek.com/v1"
	case "mistral":
		return "https://api.mistral.ai/v1"
	case "together", "togetherai":
		return "https://api.together.xyz/v1"
	case "nvidia":
		return "https://integrate.api.nvidia.com/v1"
	case "xai":
		return "https://api.x.ai/v1"
	case "cerebras":
		return "https://api.cerebras.ai/v1"
	case "fireworks":
		return "https://api.fireworks.ai/inference/v1"
	case "perplexity":
		return "https://api.perplexity.ai"
	case "deepinfra":
		return "https://api.deepinfra.com/v1/openai"
	case "ollama":
		return DefaultOllamaBaseURL
	default:
		return ""
	}
}

// DefaultDisplayName returns a human-readable display name for a provider ID.
func DefaultDisplayName(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case "google", "gemini":
		return "Google"
	case "openrouter":
		return "OpenRouter"
	case "groq":
		return "Groq"
	case "deepseek":
		return "DeepSeek"
	case "mistral":
		return "Mistral"
	case "together", "togetherai":
		return "Together AI"
	case "nvidia":
		return "NVIDIA"
	case "xai":
		return "xAI"
	case "ollama":
		return "Ollama (Local)"
	case "custom":
		return "Custom (OpenAI-Compatible)"
	default:
		trimmed := strings.TrimSpace(provider)
		if trimmed == "" {
			return "Custom"
		}
		return strings.ToUpper(trimmed[:1]) + trimmed[1:]
	}
}

// DefaultsForProvider returns default model names matching Track B agent/bizagent/router.py.
func DefaultsForProvider(provider string) ModelDefaults {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai":
		return ModelDefaults{Fast: "gpt-4o-mini", Reasoning: "gpt-4o"}
	case "anthropic":
		return ModelDefaults{Fast: "claude-3-5-haiku-latest", Reasoning: "claude-sonnet-4-0"}
	case "gemini", "google":
		return ModelDefaults{Fast: "gemini-2.5-flash", Reasoning: "gemini-2.5-pro"}
	case "ollama":
		return ModelDefaults{Fast: "llama3.2", Reasoning: "qwen2.5"}
	case "openrouter":
		return ModelDefaults{Fast: "google/gemini-2.5-flash", Reasoning: "anthropic/claude-sonnet-4-0"}
	case "groq":
		return ModelDefaults{Fast: "llama-3.1-8b-instant", Reasoning: "llama-3.3-70b-versatile"}
	case "deepseek":
		return ModelDefaults{Fast: "deepseek-chat", Reasoning: "deepseek-reasoner"}
	case "mistral":
		return ModelDefaults{Fast: "mistral-small-latest", Reasoning: "mistral-large-latest"}
	case "together", "togetherai":
		return ModelDefaults{Fast: "meta-llama/Llama-3.3-70B-Instruct-Turbo", Reasoning: "deepseek-ai/DeepSeek-R1"}
	case "nvidia":
		return ModelDefaults{Fast: "meta/llama-3.1-8b-instruct", Reasoning: "meta/llama-3.3-70b-instruct"}
	case "xai":
		return ModelDefaults{Fast: "grok-3-mini", Reasoning: "grok-3"}
	default:
		return ModelDefaults{Fast: "gpt-4o-mini", Reasoning: "gpt-4o"}
	}
}

// IsValidProvider checks whether provider is a non-empty valid provider ID.
func IsValidProvider(provider string) bool {
	return strings.TrimSpace(provider) != ""
}

// IsLocalEndpoint reports whether the provider or base URL targets localhost / 127.0.0.1 (no API key required).
func IsLocalEndpoint(providerID, baseURL string) bool {
	if strings.ToLower(strings.TrimSpace(providerID)) == "ollama" {
		return true
	}
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// ProviderConfig stores non-secret configuration for one configured BYOK provider.
type ProviderConfig struct {
	Name               string `json:"name"`
	BaseURL            string `json:"base_url,omitempty"`
	Adapter            string `json:"adapter"`
	TierFastModel      string `json:"tier_fast_model"`
	TierReasoningModel string `json:"tier_reasoning_model"`
}

// Config stores non-secret local CLI configuration in <home>/config.json.
// API keys MUST NEVER be stored in this struct or serialized to disk.
type Config struct {
	ActiveProvider string                    `json:"active_provider"`
	Providers      map[string]ProviderConfig `json:"providers"`
	DailyCapUSD    float64                   `json:"daily_cap_usd"`
	MonthlyCapUSD  float64                   `json:"monthly_cap_usd"`
	DefaultTier    string                    `json:"default_tier,omitempty"`
	AutoUpdate     *bool                     `json:"auto_update,omitempty"`
	NoIcons        bool                      `json:"no_icons,omitempty"`

	// Convenience in-memory fields mirrored from Providers[ActiveProvider] for callers.
	// Excluded from JSON so config.json stays strictly in the universal schema.
	Provider           string `json:"-"`
	Adapter            string `json:"-"`
	BaseURL            string `json:"-"`
	TierFastModel      string `json:"-"`
	TierReasoningModel string `json:"-"`
}

// NormalizeTier validates and normalizes user tier input ("auto", "fast"/"tier_fast", "reasoning"/"tier_reasoning").
func NormalizeTier(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "auto", nil
	case "fast", "tier_fast":
		return "tier_fast", nil
	case "reasoning", "tier_reasoning":
		return "tier_reasoning", nil
	default:
		return "", fmt.Errorf("invalid tier %q (supported: auto, tier_fast, tier_reasoning)", raw)
	}
}

// AutoUpdateEnabled reports whether automatic background update checks are enabled (default true).
func (c *Config) AutoUpdateEnabled() bool {
	if c == nil || c.AutoUpdate == nil {
		return true
	}
	return *c.AutoUpdate
}

// SetAutoUpdate explicitly sets the automatic update check preference.
func (c *Config) SetAutoUpdate(enabled bool) {
	v := enabled
	c.AutoUpdate = &v
}

// UpsertProvider adds or updates a provider entry in c.Providers and optionally activates it.
func (c *Config) UpsertProvider(id string, p ProviderConfig, setActive bool) {
	normID := strings.ToLower(strings.TrimSpace(id))
	if normID == "" {
		return
	}
	if c.Providers == nil {
		c.Providers = make(map[string]ProviderConfig)
	}
	p.Adapter = InferAdapter(normID, p.Adapter)
	if strings.TrimSpace(p.Name) == "" {
		p.Name = DefaultDisplayName(normID)
	}
	if strings.TrimSpace(p.BaseURL) == "" {
		p.BaseURL = DefaultBaseURLForProvider(normID)
	}
	defaults := DefaultsForProvider(normID)
	if strings.TrimSpace(p.TierFastModel) == "" && strings.TrimSpace(p.TierReasoningModel) != "" {
		p.TierFastModel = strings.TrimSpace(p.TierReasoningModel)
	}
	if strings.TrimSpace(p.TierReasoningModel) == "" && strings.TrimSpace(p.TierFastModel) != "" {
		p.TierReasoningModel = strings.TrimSpace(p.TierFastModel)
	}
	if strings.TrimSpace(p.TierFastModel) == "" {
		p.TierFastModel = defaults.Fast
	}
	if strings.TrimSpace(p.TierReasoningModel) == "" {
		p.TierReasoningModel = defaults.Reasoning
	}
	c.Providers[normID] = p
	if setActive || c.ActiveProvider == "" {
		c.ActiveProvider = normID
		c.syncActiveFields()
	}
}

// SwitchProvider activates an already-configured provider ID.
func (c *Config) SwitchProvider(id string) error {
	normID := strings.ToLower(strings.TrimSpace(id))
	if c.Providers == nil {
		return fmt.Errorf("provider %q is not configured", normID)
	}
	if _, ok := c.Providers[normID]; !ok {
		return fmt.Errorf("provider %q is not configured", normID)
	}
	c.ActiveProvider = normID
	c.syncActiveFields()
	return nil
}

// ConfiguredProviderIDs returns sorted configured provider IDs.
func (c *Config) ConfiguredProviderIDs() []string {
	if len(c.Providers) == 0 {
		return nil
	}
	ids := make([]string, 0, len(c.Providers))
	for k := range c.Providers {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	return ids
}

func (c *Config) syncActiveFields() {
	if c.Providers == nil || c.ActiveProvider == "" {
		return
	}
	if entry, ok := c.Providers[c.ActiveProvider]; ok {
		c.Provider = c.ActiveProvider
		c.Adapter = entry.Adapter
		c.BaseURL = entry.BaseURL
		c.TierFastModel = entry.TierFastModel
		c.TierReasoningModel = entry.TierReasoningModel
	}
}

// Normalize fills default models, adapter, base URLs, and spend caps, and synchronizes active fields.
func (c *Config) Normalize() error {
	active := strings.ToLower(strings.TrimSpace(c.ActiveProvider))
	legacy := strings.ToLower(strings.TrimSpace(c.Provider))
	if active == "" {
		active = legacy
	}
	if active == "" && len(c.Providers) > 0 {
		ids := c.ConfiguredProviderIDs()
		active = ids[0]
	}
	if active == "" {
		return fmt.Errorf("active_provider is required")
	}
	c.ActiveProvider = active

	if c.Providers == nil {
		c.Providers = make(map[string]ProviderConfig)
	}

	// Merge any top-level in-memory fields onto the active provider entry.
	existing := c.Providers[active]
	if strings.TrimSpace(existing.Name) == "" {
		existing.Name = DefaultDisplayName(active)
	}
	if strings.TrimSpace(c.Adapter) != "" {
		existing.Adapter = c.Adapter
	}
	existing.Adapter = InferAdapter(active, existing.Adapter)

	if strings.TrimSpace(c.BaseURL) != "" {
		existing.BaseURL = strings.TrimSpace(c.BaseURL)
	}
	if strings.TrimSpace(existing.BaseURL) == "" {
		existing.BaseURL = DefaultBaseURLForProvider(active)
	}
	if strings.TrimSpace(c.TierFastModel) != "" {
		existing.TierFastModel = strings.TrimSpace(c.TierFastModel)
	}
	if strings.TrimSpace(c.TierReasoningModel) != "" {
		existing.TierReasoningModel = strings.TrimSpace(c.TierReasoningModel)
	}
	defaults := DefaultsForProvider(active)
	if strings.TrimSpace(existing.TierFastModel) == "" && strings.TrimSpace(existing.TierReasoningModel) != "" {
		existing.TierFastModel = existing.TierReasoningModel
	}
	if strings.TrimSpace(existing.TierReasoningModel) == "" && strings.TrimSpace(existing.TierFastModel) != "" {
		existing.TierReasoningModel = existing.TierFastModel
	}
	if strings.TrimSpace(existing.TierFastModel) == "" {
		existing.TierFastModel = defaults.Fast
	}
	if strings.TrimSpace(existing.TierReasoningModel) == "" {
		existing.TierReasoningModel = defaults.Reasoning
	}
	c.Providers[active] = existing

	// Normalize all other stored provider entries too.
	for id, entry := range c.Providers {
		normID := strings.ToLower(strings.TrimSpace(id))
		if normID == "" {
			delete(c.Providers, id)
			continue
		}
		if normID != id {
			delete(c.Providers, id)
		}
		entry.Adapter = InferAdapter(normID, entry.Adapter)
		if strings.TrimSpace(entry.Name) == "" {
			entry.Name = DefaultDisplayName(normID)
		}
		if strings.TrimSpace(entry.BaseURL) == "" {
			entry.BaseURL = DefaultBaseURLForProvider(normID)
		}
		c.Providers[normID] = entry
	}

	if c.DailyCapUSD <= 0 {
		c.DailyCapUSD = DefaultDailyCapUSD
	}
	if c.MonthlyCapUSD <= 0 {
		c.MonthlyCapUSD = DefaultMonthlyCapUSD
	}
	if strings.TrimSpace(c.DefaultTier) != "" {
		if normTier, err := NormalizeTier(c.DefaultTier); err == nil {
			c.DefaultTier = normTier
		} else {
			c.DefaultTier = "auto"
		}
	}
	c.syncActiveFields()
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

// rawDiskConfig decodes both the universal schema (active_provider + providers map) and legacy single-provider files.
type rawDiskConfig struct {
	ActiveProvider    string                    `json:"active_provider"`
	Providers         map[string]ProviderConfig `json:"providers"`
	DailyCapUSD       float64                   `json:"daily_cap_usd"`
	MonthlyCapUSD     float64                   `json:"monthly_cap_usd"`
	DefaultTier       string                    `json:"default_tier"`
	AutoUpdate        *bool                     `json:"auto_update"`
	NoIcons           bool                      `json:"no_icons"`
	LegacyProvider    string                    `json:"provider"`
	LegacyBaseURL     string                    `json:"base_url"`
	LegacyFastModel   string                    `json:"tier_fast_model"`
	LegacyReasonModel string                    `json:"tier_reasoning_model"`
}

// Load reads <homeDir>/config.json (transparently migrating legacy single-provider schemas).
func Load(homeDir string) (*Config, error) {
	raw, err := os.ReadFile(ConfigPath(homeDir))
	if err != nil {
		return nil, err
	}
	var disk rawDiskConfig
	if err := json.Unmarshal(raw, &disk); err != nil {
		return nil, fmt.Errorf("parse config.json: %w", err)
	}
	cfg := Config{
		ActiveProvider: disk.ActiveProvider,
		Providers:      disk.Providers,
		DailyCapUSD:    disk.DailyCapUSD,
		MonthlyCapUSD:  disk.MonthlyCapUSD,
		DefaultTier:    disk.DefaultTier,
		AutoUpdate:     disk.AutoUpdate,
		NoIcons:        disk.NoIcons,
	}
	if cfg.ActiveProvider == "" && strings.TrimSpace(disk.LegacyProvider) != "" {
		cfg.Provider = disk.LegacyProvider
		cfg.BaseURL = disk.LegacyBaseURL
		cfg.TierFastModel = disk.LegacyFastModel
		cfg.TierReasoningModel = disk.LegacyReasonModel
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

// KeyringAccount returns the canonical keyring account name `provider:<provider_id>`.
func KeyringAccount(provider string) string {
	return "provider:" + strings.ToLower(strings.TrimSpace(provider))
}

func legacyKeyringAccount(provider string) string {
	return "api_key:" + strings.ToLower(strings.TrimSpace(provider))
}

func (s *OSKeyringStore) SetAPIKey(provider, apiKey string) error {
	return keyring.Set(s.Service, KeyringAccount(provider), apiKey)
}

func (s *OSKeyringStore) GetAPIKey(provider string) (string, error) {
	val, err := keyring.Get(s.Service, KeyringAccount(provider))
	if err == nil {
		return val, nil
	}
	if errors.Is(err, keyring.ErrNotFound) {
		if legacyVal, lErr := keyring.Get(s.Service, legacyKeyringAccount(provider)); lErr == nil {
			return legacyVal, nil
		}
	}
	return "", err
}

func (s *OSKeyringStore) DeleteAPIKey(provider string) error {
	err := keyring.Delete(s.Service, KeyringAccount(provider))
	if errors.Is(err, keyring.ErrNotFound) {
		err = nil
	}
	lErr := keyring.Delete(s.Service, legacyKeyringAccount(provider))
	if errors.Is(lErr, keyring.ErrNotFound) {
		lErr = nil
	}
	if err != nil {
		return err
	}
	return lErr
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
	m.keys[KeyringAccount(provider)] = apiKey
	return nil
}

func (m *MemorySecretStore) GetAPIKey(provider string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if val, ok := m.keys[KeyringAccount(provider)]; ok {
		return val, nil
	}
	if val, ok := m.keys[legacyKeyringAccount(provider)]; ok {
		return val, nil
	}
	return "", keyring.ErrNotFound
}

func (m *MemorySecretStore) DeleteAPIKey(provider string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, KeyringAccount(provider))
	delete(m.keys, legacyKeyringAccount(provider))
	return nil
}
