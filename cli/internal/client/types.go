package client

import (
	"encoding/json"
	"fmt"
)

const SchemaVersion = "1.0"

// DaemonDescriptor matches ~/.bizagent/daemon.json from docs/api_contract.md v1.0.0.
type DaemonDescriptor struct {
	Version   string `json:"version"`
	PID       int    `json:"pid"`
	Transport string `json:"transport"` // "unix" or "tcp"
	Endpoint  string `json:"endpoint"`
	AuthToken string `json:"auth_token"`
	StartedAt string `json:"started_at"`
}

// ErrorEnvelope matches the standard non-2xx JSON response format.
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

type ErrorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// APIError is a typed HTTP error returned by the local daemon.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	Details    map[string]any
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("daemon error (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("daemon error (%d): %s", e.StatusCode, e.Message)
}

type HealthModels struct {
	TierFast      string `json:"tier_fast"`
	TierReasoning string `json:"tier_reasoning"`
}

type HealthSpend struct {
	DailySpendUSD   float64 `json:"daily_spend_usd"`
	DailyCapUSD     float64 `json:"daily_cap_usd"`
	MonthlySpendUSD float64 `json:"monthly_spend_usd"`
	MonthlyCapUSD   float64 `json:"monthly_cap_usd"`
}

type HealthResponse struct {
	Status             string       `json:"status"`
	SchemaVersion      string       `json:"schema_version"`
	PID                int          `json:"pid"`
	UptimeSec          int          `json:"uptime_sec"`
	ActiveRuns         int          `json:"active_runs"`
	ProviderConfigured bool         `json:"provider_configured"`
	Provider           string       `json:"provider"`
	Adapter            string       `json:"adapter,omitempty"`
	Models             HealthModels `json:"models"`
	Spend              HealthSpend  `json:"spend"`
	DBOK               bool         `json:"db_ok"`
}

type ShutdownRequest struct {
	Force bool `json:"force"`
}

type ShutdownResponse struct {
	Status string `json:"status"`
}

type ProviderTestRequest struct {
	ProviderID string  `json:"provider_id,omitempty"`
	Provider   string  `json:"provider,omitempty"`
	Adapter    string  `json:"adapter,omitempty"`
	APIKey     *string `json:"api_key,omitempty"`
	BaseURL    *string `json:"base_url,omitempty"`
	Model      *string `json:"model,omitempty"`
}

type ProviderTestResponse struct {
	OK         bool    `json:"ok"`
	ProviderID string  `json:"provider_id,omitempty"`
	Provider   string  `json:"provider"`
	Adapter    string  `json:"adapter,omitempty"`
	Model      string  `json:"model"`
	LatencyMS  int     `json:"latency_ms"`
	Error      *string `json:"error,omitempty"`
}

type CredentialsConfigRequest struct {
	ProviderID         string  `json:"provider_id,omitempty"`
	Provider           string  `json:"provider,omitempty"`
	Adapter            string  `json:"adapter,omitempty"`
	APIKey             *string `json:"api_key,omitempty"`
	BaseURL            *string `json:"base_url,omitempty"`
	TierFastModel      *string `json:"tier_fast_model,omitempty"`
	TierReasoningModel *string `json:"tier_reasoning_model,omitempty"`
	DailyCapUSD        float64 `json:"daily_cap_usd"`
	MonthlyCapUSD      float64 `json:"monthly_cap_usd"`
}

type CredentialsConfigResponse struct {
	Configured         bool   `json:"configured"`
	ProviderID         string `json:"provider_id,omitempty"`
	Provider           string `json:"provider"`
	Adapter            string `json:"adapter,omitempty"`
	BaseURL            string `json:"base_url,omitempty"`
	TierFastModel      string `json:"tier_fast_model"`
	TierReasoningModel string `json:"tier_reasoning_model"`
}

type CreateSessionRequest struct {
	Title string `json:"title,omitempty"`
}

type MessageRecord struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

type SessionSummary struct {
	SessionID    string  `json:"session_id"`
	Title        string  `json:"title"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	TotalCostUSD float64 `json:"total_cost_usd"`
}

type SessionListResponse struct {
	Sessions []SessionSummary `json:"sessions"`
}

type SessionDetail struct {
	SessionSummary
	ActiveRunID *string         `json:"active_run_id,omitempty"`
	Messages    []MessageRecord `json:"messages"`
}

type CreateRunRequest struct {
	Prompt         string   `json:"prompt"`
	Attachments    []string `json:"attachments,omitempty"`
	Headless       bool     `json:"headless"`
	TierPreference string   `json:"tier_preference,omitempty"`
}

type CreateRunResponse struct {
	RunID     string `json:"run_id"`
	SessionID string `json:"session_id"`
	Status    string `json:"status"`
	EventsURL string `json:"events_url"`
}

type CancelRunResponse struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
}

type SignoffInput struct {
	Mode  string `json:"mode"`
	Value string `json:"value"`
}

type ApprovalDecisionRequest struct {
	RunID           string         `json:"run_id"`
	Decision        string         `json:"decision"`
	EditedArguments map[string]any `json:"edited_arguments,omitempty"`
	Signoff         *SignoffInput  `json:"signoff,omitempty"`
	Reason          string         `json:"reason,omitempty"`
}

type ApprovalDecisionResponse struct {
	ApprovalID string `json:"approval_id"`
	Status     string `json:"status"`
	AuditLogID string `json:"audit_log_id"`
	Resumed    bool   `json:"resumed"`
}

// SSEEnvelope matches the shared SSE data payload envelope.
type SSEEnvelope struct {
	SchemaVersion string          `json:"schema_version"`
	Seq           int             `json:"seq"`
	Timestamp     string          `json:"timestamp"`
	SessionID     string          `json:"session_id"`
	RunID         string          `json:"run_id"`
	Type          string          `json:"type"`
	Payload       json.RawMessage `json:"payload"`
}

func (e SSEEnvelope) IsTerminal() bool {
	return e.Type == "run_completed" || e.Type == "run_failed" || e.Type == "run_cancelled"
}

type RunStartedPayload struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Tier     string `json:"tier"`
}

type RunUsageSummary struct {
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	TotalTokens  int     `json:"total_tokens"`
	RunCostUSD   float64 `json:"run_cost_usd"`
}

type RunCompletedPayload struct {
	Status       string          `json:"status"`
	FinalText    string          `json:"final_text"`
	UsageSummary RunUsageSummary `json:"usage_summary"`
}

type RunFailedPayload struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	Recoverable bool   `json:"recoverable"`
}

type RunCancelledPayload struct {
	Reason string `json:"reason"`
}

type TextDeltaPayload struct {
	Delta string `json:"delta"`
	Role  string `json:"role"`
}

type ThinkingDeltaPayload struct {
	Delta string `json:"delta"`
}

type ToolStatusPayload struct {
	ToolCallID string  `json:"tool_call_id"`
	ToolName   string  `json:"tool_name"`
	Source     string  `json:"source"`
	MCPServer  *string `json:"mcp_server,omitempty"`
	Tier       int     `json:"tier"`
	Status     string  `json:"status"`
	Summary    string  `json:"summary"`
	DurationMS *int    `json:"duration_ms,omitempty"`
	Error      *string `json:"error,omitempty"`
}

type ApprovalPreview struct {
	Format         string   `json:"format"`
	Content        string   `json:"content"`
	EditableFields []string `json:"editable_fields"`
}

type Tier2Challenge struct {
	Mode           string  `json:"mode"`
	ExpectedPhrase *string `json:"expected_phrase,omitempty"`
}

type ApprovalRequiredPayload struct {
	ApprovalID       string          `json:"approval_id"`
	ToolCallID       string          `json:"tool_call_id"`
	ToolName         string          `json:"tool_name"`
	MCPServer        *string         `json:"mcp_server,omitempty"`
	Tier             int             `json:"tier"`
	Title            string          `json:"title"`
	RiskReason       string          `json:"risk_reason"`
	Arguments        map[string]any  `json:"arguments"`
	Preview          ApprovalPreview `json:"preview"`
	Tier2Challenge   *Tier2Challenge `json:"tier2_challenge,omitempty"`
	EstimatedCostUSD *float64        `json:"estimated_cost_usd,omitempty"`
	ExpiresAt        string          `json:"expires_at"`
}

type ApprovalResolvedPayload struct {
	ApprovalID string `json:"approval_id"`
	ToolCallID string `json:"tool_call_id"`
	Status     string `json:"status"`
	AuditLogID string `json:"audit_log_id"`
}

type TokenUsagePayload struct {
	Provider              string  `json:"provider"`
	Model                 string  `json:"model"`
	Tier                  string  `json:"tier"`
	InputTokens           int     `json:"input_tokens"`
	OutputTokens          int     `json:"output_tokens"`
	CachedInputTokens     int     `json:"cached_input_tokens"`
	TotalTokens           int     `json:"total_tokens"`
	CallCostUSD           float64 `json:"call_cost_usd"`
	RunCostUSD            float64 `json:"run_cost_usd"`
	SessionCostUSD        float64 `json:"session_cost_usd"`
	DailySpendUSD         float64 `json:"daily_spend_usd"`
	DailyCapUSD           float64 `json:"daily_cap_usd"`
	MonthlySpendUSD       float64 `json:"monthly_spend_usd"`
	MonthlyCapUSD         float64 `json:"monthly_cap_usd"`
	ContextUsedTokens     int     `json:"context_used_tokens"`
	ContextWindowTokens   int     `json:"context_window_tokens"`
	ContextUtilizationPct float64 `json:"context_utilization_pct"`
}

type SpendWarningPayload struct {
	Severity             string  `json:"severity"`
	Period               string  `json:"period"`
	EstimatedCallCostUSD float64 `json:"estimated_call_cost_usd"`
	CurrentSpendUSD      float64 `json:"current_spend_usd"`
	CapUSD               float64 `json:"cap_usd"`
	Message              string  `json:"message"`
}

type ContextCompactedPayload struct {
	BeforeTokens        int     `json:"before_tokens"`
	AfterTokens         int     `json:"after_tokens"`
	ContextWindowTokens int     `json:"context_window_tokens"`
	TriggerPct          float64 `json:"trigger_pct"`
}

// StreamItem delivers either a decoded SSEEnvelope or a terminal stream error.
type StreamItem struct {
	Envelope *SSEEnvelope
	Err      error
}

// DecodePayload unmarshals an SSEEnvelope payload into target.
func DecodePayload[T any](env SSEEnvelope) (T, error) {
	var out T
	err := json.Unmarshal(env.Payload, &out)
	return out, err
}
