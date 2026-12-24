"""Universal BYOK multi-provider factory, tier routing, and token cost estimation."""

from __future__ import annotations

import asyncio
import re
import time
from collections.abc import Sequence
from dataclasses import dataclass
from typing import Literal
from urllib.parse import urlparse

from anthropic import AsyncAnthropic
from google.genai.types import HttpRetryOptions
from openai import AsyncOpenAI
from pydantic import BaseModel, Field, SecretStr, model_validator
from pydantic_ai.direct import model_request
from pydantic_ai.messages import ModelRequest
from pydantic_ai.models import Model
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.google import GoogleModel
from pydantic_ai.models.openai import OpenAIChatModel
from pydantic_ai.providers.anthropic import AnthropicProvider
from pydantic_ai.providers.google import GoogleProvider
from pydantic_ai.providers.openai_compatible import OpenAICompatibleProvider
from pydantic_ai.settings import ModelSettings

ProviderName = str
AdapterType = Literal["openai_compatible", "anthropic", "google"]
ModelTier = Literal["tier_fast", "tier_reasoning"]
TierPreference = Literal["auto", "tier_fast", "tier_reasoning"]

DEFAULT_OLLAMA_BASE_URL = "http://127.0.0.1:11434/v1"
DEFAULT_OPENAI_BASE_URL = "https://api.openai.com/v1"

DEFAULT_BASE_URLS: dict[str, str] = {
    "openai": DEFAULT_OPENAI_BASE_URL,
    "anthropic": "https://api.anthropic.com",
    "google": "https://generativelanguage.googleapis.com",
    "gemini": "https://generativelanguage.googleapis.com",
    "openrouter": "https://openrouter.ai/api/v1",
    "groq": "https://api.groq.com/openai/v1",
    "deepseek": "https://api.deepseek.com/v1",
    "mistral": "https://api.mistral.ai/v1",
    "together": "https://api.together.xyz/v1",
    "togetherai": "https://api.together.xyz/v1",
    "nvidia": "https://integrate.api.nvidia.com/v1",
    "xai": "https://api.x.ai/v1",
    "cerebras": "https://api.cerebras.ai/v1",
    "fireworks": "https://api.fireworks.ai/inference/v1",
    "perplexity": "https://api.perplexity.ai",
    "deepinfra": "https://api.deepinfra.com/v1/openai",
    "ollama": DEFAULT_OLLAMA_BASE_URL,
}

DEFAULT_MODELS: dict[str, dict[ModelTier, str]] = {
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
    "google": {
        "tier_fast": "gemini-2.5-flash",
        "tier_reasoning": "gemini-2.5-pro",
    },
    "ollama": {
        "tier_fast": "llama3.2",
        "tier_reasoning": "qwen2.5",
    },
    "openrouter": {
        "tier_fast": "google/gemini-2.5-flash",
        "tier_reasoning": "anthropic/claude-sonnet-4-0",
    },
    "groq": {
        "tier_fast": "llama-3.1-8b-instant",
        "tier_reasoning": "llama-3.3-70b-versatile",
    },
    "deepseek": {
        "tier_fast": "deepseek-chat",
        "tier_reasoning": "deepseek-reasoner",
    },
    "mistral": {
        "tier_fast": "mistral-small-latest",
        "tier_reasoning": "mistral-large-latest",
    },
    "together": {
        "tier_fast": "meta-llama/Llama-3.3-70B-Instruct-Turbo",
        "tier_reasoning": "deepseek-ai/DeepSeek-R1",
    },
    "togetherai": {
        "tier_fast": "meta-llama/Llama-3.3-70B-Instruct-Turbo",
        "tier_reasoning": "deepseek-ai/DeepSeek-R1",
    },
    "nvidia": {
        "tier_fast": "meta/llama-3.1-8b-instruct",
        "tier_reasoning": "meta/llama-3.3-70b-instruct",
    },
    "xai": {
        "tier_fast": "grok-3-mini",
        "tier_reasoning": "grok-3",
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
    "claude-3.7-sonnet": (3.00, 15.00, 0.30),
    "claude-sonnet-4-0": (3.00, 15.00, 0.30),
    "claude-sonnet-4": (3.00, 15.00, 0.30),
    "gemini-2.5-flash": (0.15, 0.60, 0.0375),
    "gemini-2.0-flash": (0.10, 0.40, 0.025),
    "gemini-2.5-pro": (1.25, 10.00, 0.3125),
    "deepseek-chat": (0.27, 1.10, 0.07),
    "deepseek-reasoner": (0.55, 2.19, 0.14),
    "llama-3.1-8b-instant": (0.05, 0.08, 0.05),
    "llama-3.3-70b-versatile": (0.59, 0.79, 0.59),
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
    "claude-3.7-sonnet": 200_000,
    "claude-sonnet-4-0": 200_000,
    "claude-sonnet-4": 200_000,
    "gemini-2.5-flash": 1_000_000,
    "gemini-2.0-flash": 1_000_000,
    "gemini-2.5-pro": 1_000_000,
    "deepseek-chat": 64_000,
    "deepseek-reasoner": 64_000,
    "llama-3.1-8b-instant": 131_072,
    "llama-3.3-70b-versatile": 131_072,
}

_LOCAL_HOSTS: frozenset[str] = frozenset({"localhost", "127.0.0.1", "::1"})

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


def infer_adapter(provider_id: str, adapter: str | None = None) -> AdapterType:
    """Resolve runtime adapter ('anthropic', 'google', or universal 'openai_compatible')."""
    norm_adapter = (adapter or "").strip().lower()
    norm_id = provider_id.strip().lower()
    if norm_adapter == "anthropic" or norm_id == "anthropic":
        return "anthropic"
    if norm_adapter in ("google", "gemini") or norm_id in ("google", "gemini"):
        return "google"
    return "openai_compatible"


def is_local_provider(provider_id: str, base_url: str | None = None) -> bool:
    """Return True for Ollama or any OpenAI-compatible server bound to localhost/127.0.0.1."""
    if provider_id.strip().lower() == "ollama":
        return True
    if base_url and base_url.strip():
        parsed = urlparse(base_url.strip())
        host = (parsed.hostname or "").strip().lower()
        if host in _LOCAL_HOSTS:
            return True
    return False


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
    """In-memory universal BYOK provider configuration; API keys are masked in repr/str."""

    provider: ProviderName
    adapter: AdapterType | None = None
    api_key: SecretStr | None = None
    base_url: str | None = None
    tier_fast_model: str | None = None
    tier_reasoning_model: str | None = None
    daily_cap_usd: float = Field(default=5.0, ge=0.0)
    monthly_cap_usd: float = Field(default=50.0, ge=0.0)
    expensive_call_threshold_usd: float = Field(default=0.10, ge=0.0)

    @model_validator(mode="after")
    def _validate_and_fill_defaults(self) -> BYOKCredentials:
        self.provider = self.provider.strip().lower()
        if not self.provider:
            raise ValueError("provider is required")

        self.adapter = infer_adapter(self.provider, self.adapter)
        if self.base_url is not None:
            cleaned_url = self.base_url.strip()
            self.base_url = cleaned_url or None

        if self.provider == "ollama":
            self.base_url = normalize_ollama_base_url(self.base_url)
        elif not self.base_url:
            self.base_url = DEFAULT_BASE_URLS.get(self.provider)

        key_val = self.api_key.get_secret_value().strip() if self.api_key else ""
        if not is_local_provider(self.provider, self.base_url) and not key_val:
            raise ValueError(f"api_key is required for provider '{self.provider}'")

        defaults = DEFAULT_MODELS.get(self.provider)
        fast = (self.tier_fast_model or "").strip()
        reasoning = (self.tier_reasoning_model or "").strip()
        if not fast and reasoning:
            fast = reasoning
        elif not reasoning and fast:
            reasoning = fast
        elif not fast and not reasoning:
            if defaults is not None:
                fast = defaults["tier_fast"]
                reasoning = defaults["tier_reasoning"]
            else:
                fast = "gpt-4o-mini"
                reasoning = "gpt-4o"
        self.tier_fast_model = fast
        self.tier_reasoning_model = reasoning
        return self

    def get_api_key(self) -> str | None:
        if self.api_key is None:
            return None
        val = self.api_key.get_secret_value().strip()
        return val or None

    def model_for_tier(self, tier: ModelTier) -> str:
        defaults = DEFAULT_MODELS.get(self.provider)
        if tier == "tier_reasoning":
            return (
                self.tier_reasoning_model
                or self.tier_fast_model
                or (defaults["tier_reasoning"] if defaults else "gpt-4o")
            )
        return (
            self.tier_fast_model
            or self.tier_reasoning_model
            or (defaults["tier_fast"] if defaults else "gpt-4o-mini")
        )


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


def build_model(
    provider_id: str,
    adapter: str | None,
    model_id: str,
    api_key: str | None,
    base_url: str | None = None,
    *,
    max_retries: int | None = None,
) -> Model:
    """Universal PydanticAI model factory supporting native Anthropic/Google and any OpenAI-compatible provider."""
    norm_id = provider_id.strip().lower()
    resolved_adapter = infer_adapter(norm_id, adapter)
    cleaned_url = base_url.strip().rstrip("/") if base_url and base_url.strip() else None

    if resolved_adapter == "anthropic":
        custom_base = (
            None
            if not cleaned_url
            or cleaned_url in ("https://api.anthropic.com", "https://api.anthropic.com/v1")
            else cleaned_url
        )
        if max_retries is not None:
            anth_client = AsyncAnthropic(
                api_key=api_key,
                base_url=custom_base,
                max_retries=max_retries,
            )
            return AnthropicModel(
                model_id,
                provider=AnthropicProvider(anthropic_client=anth_client),
            )
        return AnthropicModel(
            model_id,
            provider=AnthropicProvider(api_key=api_key, base_url=custom_base),
        )

    if resolved_adapter == "google":
        custom_base = (
            None
            if not cleaned_url
            or cleaned_url.startswith("https://generativelanguage.googleapis.com")
            else cleaned_url
        )
        retry_opts = (
            HttpRetryOptions(attempts=max(1, max_retries + 1))
            if max_retries is not None
            else None
        )
        return GoogleModel(
            model_id,
            provider=GoogleProvider(
                api_key=api_key,
                base_url=custom_base,
                retry_options=retry_opts,
            ),
        )

    # Universal path: OpenAI, OpenRouter, Groq, DeepSeek, Mistral, Together, NVIDIA, Ollama, Custom
    if norm_id == "ollama":
        resolved_base = normalize_ollama_base_url(cleaned_url)
    else:
        resolved_base = cleaned_url or DEFAULT_BASE_URLS.get(norm_id, DEFAULT_OPENAI_BASE_URL)

    if max_retries is not None:
        oai_client = AsyncOpenAI(
            api_key=api_key or "not-needed",
            base_url=resolved_base,
            max_retries=max_retries,
        )
        provider = OpenAICompatibleProvider(
            name=norm_id or "custom",
            openai_client=oai_client,
        )
        return OpenAIChatModel(model_id, provider=provider)

    provider = OpenAICompatibleProvider(
        name=norm_id or "custom",
        base_url=resolved_base,
        api_key=api_key or "not-needed",
    )
    return OpenAIChatModel(model_id, provider=provider)


def build_pydantic_model(
    creds: BYOKCredentials,
    tier: ModelTier = "tier_fast",
    model_override: str | None = None,
) -> tuple[Model, str]:
    """Instantiate a PydanticAI Model using explicit in-memory BYOK credentials."""
    model_name = model_override or creds.model_for_tier(tier)
    model = build_model(
        provider_id=creds.provider,
        adapter=creds.adapter,
        model_id=model_name,
        api_key=creds.get_api_key(),
        base_url=creds.base_url,
    )
    return model, model_name


def _model_lookup_candidates(model_name: str) -> list[str]:
    normalized = model_name.strip().lower()
    candidates = [normalized]
    if "/" in normalized:
        candidates.append(normalized.split("/", 1)[1])
    return candidates


def estimate_cost_usd(
    provider: ProviderName,
    model_name: str,
    input_tokens: int,
    output_tokens: int,
    cached_input_tokens: int = 0,
    tier: ModelTier = "tier_fast",
    base_url: str | None = None,
) -> float:
    """Estimate call USD cost from token counts and provider/model rates."""
    if is_local_provider(provider, base_url):
        return 0.0

    rates = None
    for candidate_name in _model_lookup_candidates(model_name):
        rates = MODEL_PRICING_PER_1M.get(candidate_name)
        if rates is not None:
            break
        for prefix, candidate_rates in MODEL_PRICING_PER_1M.items():
            if candidate_name.startswith(prefix):
                rates = candidate_rates
                break
        if rates is not None:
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


def get_context_window(
    provider: ProviderName,
    model_name: str,
    base_url: str | None = None,
) -> int:
    """Return nominal context window tokens for a model."""
    if is_local_provider(provider, base_url):
        return 32_768
    for candidate_name in _model_lookup_candidates(model_name):
        if candidate_name in CONTEXT_WINDOWS:
            return CONTEXT_WINDOWS[candidate_name]
        for prefix, window in CONTEXT_WINDOWS.items():
            if candidate_name.startswith(prefix):
                return window
    return 128_000


async def test_provider_connection(
    provider: ProviderName,
    api_key: str | None,
    model: str | None = None,
    base_url: str | None = None,
    adapter: str | None = None,
    timeout_sec: float = 25.0,
) -> tuple[bool, int, str, str | None]:
    """Run a lightweight single-attempt BYOK connectivity probe for onboarding (POST /v1/providers/test)."""
    started = time.perf_counter()
    norm_id = provider.strip().lower()
    defaults = DEFAULT_MODELS.get(norm_id)
    resolved_model = model or (defaults["tier_fast"] if defaults else "gpt-4o-mini")
    try:
        creds = BYOKCredentials(
            provider=norm_id,
            adapter=infer_adapter(norm_id, adapter),
            api_key=SecretStr(api_key) if api_key else None,
            base_url=base_url,
            tier_fast_model=resolved_model,
        )
        resolved_model = creds.model_for_tier("tier_fast")
        llm_model = build_model(
            provider_id=creds.provider,
            adapter=creds.adapter,
            model_id=resolved_model,
            api_key=creds.get_api_key(),
            base_url=creds.base_url,
            max_retries=0,
        )
        await asyncio.wait_for(
            model_request(
                llm_model,
                [ModelRequest.user_text_prompt("Reply OK")],
                model_settings=ModelSettings(max_tokens=64),
            ),
            timeout=timeout_sec,
        )
        latency_ms = int((time.perf_counter() - started) * 1000)
        return True, latency_ms, resolved_model, None
    except Exception as exc:
        latency_ms = int((time.perf_counter() - started) * 1000)
        if isinstance(exc, TimeoutError):
            raw_msg = (
                f"Timed out after {timeout_sec:.0f}s probing model '{resolved_model}' "
                "(the model may be rate-limited, quota-restricted, or slow to respond; "
                "try switching models with 'bizagent model set' or '/model')."
            )
        else:
            raw_msg = str(exc).strip() or f"{type(exc).__name__} while probing model '{resolved_model}'"
        return False, latency_ms, resolved_model, redact_secret(raw_msg, api_key)
