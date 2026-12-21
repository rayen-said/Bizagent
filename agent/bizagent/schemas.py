"""Pydantic v2 request, response, and SSE schemas matching docs/api_contract.md v1.0.0."""

from __future__ import annotations

from datetime import datetime, timezone
from typing import Any, Literal

from pydantic import BaseModel, Field, model_validator

from bizagent.router import AdapterType, ModelTier, ProviderName, TierPreference, infer_adapter

SCHEMA_VERSION = "1.0"

SSEEventType = Literal[
    "run_started",
    "run_completed",
    "run_failed",
    "run_cancelled",
    "text_delta",
    "thinking_delta",
    "tool_status",
    "approval_required",
    "approval_resolved",
    "token_usage",
    "spend_warning",
    "context_compacted",
    "heartbeat",
]

TERMINAL_EVENT_TYPES: frozenset[str] = frozenset(
    {"run_completed", "run_failed", "run_cancelled"}
)


def utc_now_iso() -> str:
    """Return RFC 3339 UTC timestamp string."""
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


class ErrorBody(BaseModel):
    code: str
    message: str
    details: dict[str, Any] = Field(default_factory=dict)


class ErrorEnvelope(BaseModel):
    error: ErrorBody


class DaemonDescriptor(BaseModel):
    version: str = SCHEMA_VERSION
    pid: int
    transport: Literal["unix", "tcp"]
    endpoint: str
    auth_token: str
    started_at: str


class HealthModels(BaseModel):
    tier_fast: str | None = None
    tier_reasoning: str | None = None


class HealthSpend(BaseModel):
    daily_spend_usd: float = 0.0
    daily_cap_usd: float = 5.0
    monthly_spend_usd: float = 0.0
    monthly_cap_usd: float = 50.0


class HealthResponse(BaseModel):
    status: Literal["ok"] = "ok"
    schema_version: str = SCHEMA_VERSION
    pid: int
    uptime_sec: int
    active_runs: int
    provider_configured: bool
    provider: ProviderName | None = None
    adapter: AdapterType | None = None
    models: HealthModels = Field(default_factory=HealthModels)
    spend: HealthSpend = Field(default_factory=HealthSpend)
    db_ok: bool = True


class ShutdownRequest(BaseModel):
    force: bool = False


class ShutdownResponse(BaseModel):
    status: Literal["shutting_down"] = "shutting_down"


class ProviderTestRequest(BaseModel):
    provider_id: ProviderName | None = None
    provider: ProviderName | None = None
    adapter: AdapterType | None = None
    api_key: str | None = None
    base_url: str | None = None
    model: str | None = None

    @model_validator(mode="after")
    def _sync_provider_id(self) -> ProviderTestRequest:
        resolved = (self.provider_id or self.provider or "").strip().lower()
        if not resolved:
            raise ValueError("provider_id (or provider) is required")
        self.provider_id = resolved
        self.provider = resolved
        self.adapter = infer_adapter(resolved, self.adapter)
        return self


class ProviderTestResponse(BaseModel):
    ok: bool
    provider_id: ProviderName
    provider: ProviderName
    adapter: AdapterType = "openai_compatible"
    model: str
    latency_ms: int
    error: str | None = None


class CredentialsConfigRequest(BaseModel):
    provider_id: ProviderName | None = None
    provider: ProviderName | None = None
    adapter: AdapterType | None = None
    api_key: str | None = None
    base_url: str | None = None
    tier_fast_model: str | None = None
    tier_reasoning_model: str | None = None
    daily_cap_usd: float = Field(default=5.0, ge=0.0)
    monthly_cap_usd: float = Field(default=50.0, ge=0.0)

    @model_validator(mode="after")
    def _sync_provider_id(self) -> CredentialsConfigRequest:
        resolved = (self.provider_id or self.provider or "").strip().lower()
        if not resolved:
            raise ValueError("provider_id (or provider) is required")
        self.provider_id = resolved
        self.provider = resolved
        self.adapter = infer_adapter(resolved, self.adapter)
        return self


class CredentialsConfigResponse(BaseModel):
    configured: bool = True
    provider_id: ProviderName
    provider: ProviderName
    adapter: AdapterType = "openai_compatible"
    base_url: str | None = None
    tier_fast_model: str
    tier_reasoning_model: str


class CreateSessionRequest(BaseModel):
    title: str | None = None


class MessageRecord(BaseModel):
    id: str
    role: Literal["user", "assistant", "system"]
    content: str
    created_at: str


class SessionSummary(BaseModel):
    session_id: str
    title: str
    created_at: str
    updated_at: str
    total_cost_usd: float = 0.0


class SessionListResponse(BaseModel):
    sessions: list[SessionSummary]


class SessionDetail(SessionSummary):
    active_run_id: str | None = None
    messages: list[MessageRecord] = Field(default_factory=list)


class CreateRunRequest(BaseModel):
    prompt: str = Field(min_length=1)
    attachments: list[str] = Field(default_factory=list)
    headless: bool = False
    tier_preference: TierPreference = "auto"


class CreateRunResponse(BaseModel):
    run_id: str
    session_id: str
    status: Literal["running"] = "running"
    events_url: str


class CancelRunResponse(BaseModel):
    run_id: str
    status: Literal["cancelling"] = "cancelling"


class SignoffInput(BaseModel):
    mode: Literal["phrase", "pin"]
    value: str


class ApprovalDecisionRequest(BaseModel):
    run_id: str
    decision: Literal["approve", "edit", "deny"]
    edited_arguments: dict[str, Any] | None = None
    signoff: SignoffInput | None = None
    reason: str | None = None


class ApprovalDecisionResponse(BaseModel):
    approval_id: str
    status: Literal["approved", "edited", "denied"]
    audit_log_id: str
    resumed: bool = True


# --- SSE Payloads ---


class SSEEnvelope(BaseModel):
    schema_version: str = SCHEMA_VERSION
    seq: int
    timestamp: str
    session_id: str
    run_id: str
    type: SSEEventType
    payload: dict[str, Any]


class RunStartedPayload(BaseModel):
    provider: ProviderName
    model: str
    tier: ModelTier


class RunUsageSummary(BaseModel):
    input_tokens: int = 0
    output_tokens: int = 0
    total_tokens: int = 0
    run_cost_usd: float = 0.0


class RunCompletedPayload(BaseModel):
    status: Literal["completed"] = "completed"
    final_text: str
    usage_summary: RunUsageSummary


class RunFailedPayload(BaseModel):
    code: str
    message: str
    recoverable: bool = False


class RunCancelledPayload(BaseModel):
    reason: str = "user_cancelled"


class TextDeltaPayload(BaseModel):
    delta: str
    role: Literal["assistant"] = "assistant"


class ThinkingDeltaPayload(BaseModel):
    delta: str


class ToolStatusPayload(BaseModel):
    tool_call_id: str
    tool_name: str
    source: Literal["local", "mcp", "skill", "sandbox"]
    mcp_server: str | None = None
    tier: Literal[0, 1, 2]
    status: Literal[
        "pending",
        "awaiting_approval",
        "running",
        "succeeded",
        "denied",
        "failed",
    ]
    summary: str
    duration_ms: int | None = None
    error: str | None = None


class ApprovalPreview(BaseModel):
    format: Literal["diff", "markdown", "json", "table"]
    content: str
    editable_fields: list[str] = Field(default_factory=list)


class Tier2Challenge(BaseModel):
    mode: Literal["phrase", "pin"]
    expected_phrase: str | None = None


class ApprovalRequiredPayload(BaseModel):
    approval_id: str
    tool_call_id: str
    tool_name: str
    mcp_server: str | None = None
    tier: Literal[1, 2]
    title: str
    risk_reason: str
    arguments: dict[str, Any]
    preview: ApprovalPreview
    tier2_challenge: Tier2Challenge | None = None
    estimated_cost_usd: float | None = None
    expires_at: str


class ApprovalResolvedPayload(BaseModel):
    approval_id: str
    tool_call_id: str
    status: Literal["approved", "edited", "denied"]
    audit_log_id: str


class TokenUsagePayload(BaseModel):
    provider: ProviderName
    model: str
    tier: ModelTier
    input_tokens: int
    output_tokens: int
    cached_input_tokens: int = 0
    total_tokens: int
    call_cost_usd: float
    run_cost_usd: float
    session_cost_usd: float
    daily_spend_usd: float
    daily_cap_usd: float
    monthly_spend_usd: float
    monthly_cap_usd: float
    context_used_tokens: int
    context_window_tokens: int
    context_utilization_pct: float


class SpendWarningPayload(BaseModel):
    severity: Literal["warning", "cutoff_blocked"]
    period: Literal["call", "daily", "monthly"]
    estimated_call_cost_usd: float
    current_spend_usd: float
    cap_usd: float
    message: str


class ContextCompactedPayload(BaseModel):
    before_tokens: int
    after_tokens: int
    context_window_tokens: int
    trigger_pct: float


class HeartbeatPayload(BaseModel):
    status: Literal["alive"] = "alive"
