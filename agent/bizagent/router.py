"""BYOK multi-provider factory, tier routing, and token cost estimation."""

from __future__ import annotations

import asyncio
import re
import time
from collections.abc import Sequence
from dataclasses import dataclass
from typing import Literal

from pydantic import BaseModel, Field, SecretStr, model_validator
from pydantic_ai import Agent
from pydantic_ai.models import Model
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.google import GoogleModel
from pydantic_ai.models.openai import OpenAIChatModel
from pydantic_ai.providers.anthropic import AnthropicProvider
from pydantic_ai.providers.google import GoogleProvider
from pydantic_ai.providers.openai import OpenAIProvider

ProviderName = Literal["openai", "anthropic", "gemini", "ollama"]
ModelTier = Literal["tier_fast", "tier_reasoning"]
TierPreference = Literal["auto", "tier_fast", "tier_reasoning"]

DEFAULT_OLLAMA_BASE_URL = "http://127.0.0.1:11434/v1"

DEFAULT_MODELS: dict[ProviderName, dict[ModelTier, str]] = {
    "openai": {
        "tier_fast": "gpt-4o-mini",
        "tier_reasoning": "gpt-4o",
    },
    "anthropic": {
        "tier_fast": "claude-3-5-haiku-latest",
        "tier_reasoning": "claude-sonnet-4-0",
    },
    "gemini": {
        "tier_fast": "gemini-2.5-flash",
        "tier_reasoning": "gemini-2.5-pro",
    },
    "ollama": {
        "tier_fast": "llama3.2",
        "tier_reasoning": "qwen2.5",
    },
}

# USD per 1,000,000 tokens: (input, output, cached_input)
MODEL_PRICING_PER_1M: dict[str, tuple[float, float, float]] = {
    "gpt-4o-mini": (0.15, 0.60, 0.075),
    "gpt-4o": (2.50, 10.00, 1.25),
    "gpt-4.1-mini": (0.40, 1.60, 0.10),
    "gpt-4.1": (2.00, 8.00, 0.50),
    "o3-mini": (1.10, 4.40, 0.55),
    "claude-3-5-haiku-latest": (0.80, 4.00, 0.08),
    "claude-3-5-haiku": (0.80, 4.00, 0.08),
    "claude-3-7-sonnet-latest": (3.00, 15.00, 0.30),
    "claude-sonnet-4-0": (3.00, 15.00, 0.30),
    "gemini-2.5-flash": (0.15, 0.60, 0.0375),
    "gemini-2.0-flash": (0.10, 0.40, 0.025),
    "gemini-2.5-pro": (1.25, 10.00, 0.3125),
}

FALLBACK_PRICING_PER_1M: dict[ModelTier, tuple[float, float, float]] = {
    "tier_fast": (0.25, 1.00, 0.06),
    "tier_reasoning": (2.50, 10.00, 0.625),
}

CONTEXT_WINDOWS: dict[str, int] = {
    "gpt-4o-mini": 128_000,
    "gpt-4o": 128_000,
    "gpt-4.1-mini": 1_000_000,
    "gpt-4.1": 1_000_000,
    "o3-mini": 200_000,
    "claude-3-5-haiku-latest": 200_000,
    "claude-3-5-haiku": 200_000,
    "claude-3-7-sonnet-latest": 200_000,
    "claude-sonnet-4-0": 200_000,
    "gemini-2.5-flash": 1_000_000,
    "gemini-2.0-flash": 1_000_000,
    "gemini-2.5-pro": 1_000_000,
}

_FAST_HINTS = re.compile(
    r"\b(extract\w*|parse\w*|summariz\w*|summary|csv|pdf|list|count|format|table|convert|total|lookup|categoriz\w*|receipt\w*)\b",
    re.IGNORECASE,
)
_REASONING_HINTS = re.compile(
    r"\b(reconcil\w*|discrepanc\w*|anomal\w*|audit\w*|forecast\w*|strateg\w*|root cause|plan|compare multi|cross[- ]check|tax\b|compliance|fraud|investigat\w*|variance)\b",
    re.IGNORECASE,
)


@dataclass
class RoutingDecision:
    """Automatic or explicit BYOK model tier routing result."""

    tier: ModelTier
    task_category: Literal["explicit", "extraction", "reasoning", "general"]
    reason: str


def normalize_ollama_base_url(base_url: str | None) -> str:
    """Ensure Ollama base URL points to the OpenAI-compatible /v1 endpoint."""
    if not base_url or not base_url.strip():
        return DEFAULT_OLLAMA_BASE_URL
    cleaned = base_url.strip().rstrip("/")
    if not cleaned.endswith("/v1"):
        cleaned = f"{cleaned}/v1"
    return cleaned


def redact_secret(text: str, secret: str | None) -> str:
    """Remove any accidental API key occurrences from error messages or logs."""
    if not secret:
        return text
    return text.replace(secret, "[REDACTED]")


class BYOKCredentials(BaseModel):
    """In-memory BYOK provider configuration; API keys are masked in repr/str."""

    provider: ProviderName
    api_key: SecretStr | None = None
    base_url: str | None = None
    tier_fast_model: str | None = None
    tier_reasoning_model: str | None = None
    daily_cap_usd: float = Field(default=5.0, ge=0.0)
    monthly_cap_usd: float = Field(default=50.0, ge=0.0)
    expensive_call_threshold_usd: float = Field(default=0.10, ge=0.0)

    @model_validator(mode="after")
    def _validate_and_fill_defaults(self) -> BYOKCredentials:
        key_val = self.api_key.get_secret_value().strip() if self.api_key else ""
        if self.provider != "ollama" and not key_val:
            raise ValueError(f"api_key is required for provider '{self.provider}'")

        defaults = DEFAULT_MODELS[self.provider]
        if not self.tier_fast_model:
            self.tier_fast_model = defaults["tier_fast"]
        if not self.tier_reasoning_model:
            self.tier_reasoning_model = defaults["tier_reasoning"]
        if self.provider == "ollama":
            self.base_url = normalize_ollama_base_url(self.base_url)
        return self

    def get_api_key(self) -> str | None:
        if self.api_key is None:
            return None
        val = self.api_key.get_secret_value().strip()
        return val or None

    def model_for_tier(self, tier: ModelTier) -> str:
        if tier == "tier_reasoning":
            return self.tier_reasoning_model or DEFAULT_MODELS[self.provider]["tier_reasoning"]
        return self.tier_fast_model or DEFAULT_MODELS[self.provider]["tier_fast"]


def classify_task_tier(
    tier_preference: TierPreference,
    prompt: str = "",
    attachments: Sequence[str] | None = None,
) -> RoutingDecision:
    """Classify a prompt + attachments into tier_fast or tier_reasoning with an audit reason."""
    if tier_preference in ("tier_fast", "tier_reasoning"):
        return RoutingDecision(
            tier=tier_preference,
            task_category="explicit",
            reason=f"Explicit user tier preference ({tier_preference})",
        )

    attached = list(attachments or [])
    if _REASONING_HINTS.search(prompt):
        return RoutingDecision(
            tier="tier_reasoning",
            task_category="reasoning",
            reason="Complex reconciliation, audit, anomaly, or planning signals detected",
        )
    if len(attached) >= 2:
        return RoutingDecision(
            tier="tier_reasoning",
            task_category="reasoning",
            reason=f"Multi-file cross-analysis ({len(attached)} attachments)",
        )
    if _FAST_HINTS.search(prompt) or len(attached) == 1:
        return RoutingDecision(
            tier="tier_fast",
            task_category="extraction",
            reason="Extraction, parsing, or single-document summarization routed to tier_fast",
        )
    if len(prompt) > 1500:
        return RoutingDecision(
            tier="tier_reasoning",
            task_category="reasoning",
            reason="Long complex prompt (>1500 chars)",
        )
    return RoutingDecision(
        tier="tier_fast",
        task_category="general",
        reason="Default cost-efficient tier_fast routing",
    )


def select_tier(
    tier_preference: TierPreference,
    prompt: str = "",
    attachments: Sequence[str] | None = None,
) -> ModelTier:
    """Resolve model tier from explicit preference or automatic task classification."""
    return classify_task_tier(tier_preference, prompt, attachments).tier


def build_pydantic_model(
    creds: BYOKCredentials,
    tier: ModelTier = "tier_fast",
    model_override: str | None = None,
) -> tuple[Model, str]:
    """Instantiate a PydanticAI Model using explicit in-memory BYOK credentials."""
    model_name = model_override or creds.model_for_tier(tier)
    api_key = creds.get_api_key()

    if creds.provider == "openai":
        provider = OpenAIProvider(api_key=api_key, base_url=creds.base_url)
        return OpenAIChatModel(model_name, provider=provider), model_name

    if creds.provider == "anthropic":
        provider = AnthropicProvider(api_key=api_key, base_url=creds.base_url)
        return AnthropicModel(model_name, provider=provider), model_name

    if creds.provider == "gemini":
        provider = GoogleProvider(api_key=api_key, base_url=creds.base_url)
        return GoogleModel(model_name, provider=provider), model_name

    if creds.provider == "ollama":
        base_url = normalize_ollama_base_url(creds.base_url)
        provider = OpenAIProvider(base_url=base_url, api_key=api_key or "ollama")
        return OpenAIChatModel(model_name, provider=provider), model_name

    raise ValueError(f"Unsupported provider: {creds.provider}")


def estimate_cost_usd(
    provider: ProviderName,
    model_name: str,
    input_tokens: int,
    output_tokens: int,
    cached_input_tokens: int = 0,
    tier: ModelTier = "tier_fast",
) -> float:
    """Estimate call USD cost from token counts and provider/model rates."""
    if provider == "ollama":
        return 0.0

    normalized = model_name.strip().lower()
    rates = MODEL_PRICING_PER_1M.get(normalized)
    if rates is None:
        # Prefix fallback for dated snapshots (e.g., gpt-4o-mini-2024-07-18)
        for prefix, candidate in MODEL_PRICING_PER_1M.items():
            if normalized.startswith(prefix):
                rates = candidate
                break
    if rates is None:
        rates = FALLBACK_PRICING_PER_1M[tier]

    input_rate, output_rate, cached_rate = rates
    billable_cached = max(0, min(cached_input_tokens, input_tokens))
    billable_uncached = max(0, input_tokens - billable_cached)
    billable_output = max(0, output_tokens)

    cost = (
        (billable_uncached / 1_000_000) * input_rate
        + (billable_cached / 1_000_000) * cached_rate
        + (billable_output / 1_000_000) * output_rate
    )
    return round(cost, 8)


def get_context_window(provider: ProviderName, model_name: str) -> int:
    """Return nominal context window tokens for a model."""
    if provider == "ollama":
        return 32_768
    normalized = model_name.strip().lower()
    if normalized in CONTEXT_WINDOWS:
        return CONTEXT_WINDOWS[normalized]
    for prefix, window in CONTEXT_WINDOWS.items():
        if normalized.startswith(prefix):
            return window
    return 128_000


async def test_provider_connection(
    provider: ProviderName,
    api_key: str | None,
    model: str | None = None,
    base_url: str | None = None,
    timeout_sec: float = 15.0,
) -> tuple[bool, int, str, str | None]:
    """Run a lightweight BYOK connectivity probe for onboarding (POST /v1/providers/test)."""
    started = time.perf_counter()
    resolved_model = model or DEFAULT_MODELS[provider]["tier_fast"]
    try:
        creds = BYOKCredentials(
            provider=provider,
            api_key=SecretStr(api_key) if api_key else None,
            base_url=base_url,
            tier_fast_model=resolved_model,
        )
        llm_model, resolved_model = build_pydantic_model(creds, tier="tier_fast")
        probe_agent = Agent(llm_model, instructions="Reply with OK.")
        await asyncio.wait_for(probe_agent.run("ping"), timeout=timeout_sec)
        latency_ms = int((time.perf_counter() - started) * 1000)
        return True, latency_ms, resolved_model, None
    except Exception as exc:
        latency_ms = int((time.perf_counter() - started) * 1000)
        return False, latency_ms, resolved_model, redact_secret(str(exc), api_key)
