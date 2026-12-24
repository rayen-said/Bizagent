"""Unit tests for BYOK multi-provider router, tier selection, and cost calculation."""

from __future__ import annotations

import pytest
from pydantic import SecretStr, ValidationError
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.google import GoogleModel
from pydantic_ai.models.openai import OpenAIChatModel
from pydantic_ai.providers.openai_compatible import OpenAICompatibleProvider

from bizagent.router import (
    BYOKCredentials,
    build_model,
    build_pydantic_model,
    estimate_cost_usd,
    get_context_window,
    is_local_provider,
    normalize_ollama_base_url,
    redact_secret,
    select_tier,
)


def test_secret_masking_and_validation() -> None:
    creds = BYOKCredentials(provider="openai", api_key=SecretStr("sk-super-secret-123"))
    assert "sk-super-secret-123" not in repr(creds)
    assert "sk-super-secret-123" not in str(creds)
    assert creds.get_api_key() == "sk-super-secret-123"
    assert creds.tier_fast_model == "gpt-4o-mini"
    assert creds.tier_reasoning_model == "gpt-4o"

    with pytest.raises(ValidationError):
        BYOKCredentials(provider="openai", api_key=None)
    with pytest.raises(ValidationError):
        BYOKCredentials(provider="anthropic", api_key=SecretStr("   "))
    with pytest.raises(ValidationError):
        BYOKCredentials(provider="gemini", api_key=None)


def test_build_models_for_all_four_providers(monkeypatch: pytest.MonkeyPatch) -> None:
    # Ensure provider env vars are unset so credentials must come strictly from BYOKCredentials.
    for env_key in ("OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY"):
        monkeypatch.delenv(env_key, raising=False)

    openai_creds = BYOKCredentials(provider="openai", api_key=SecretStr("sk-openai-test"))
    m_openai, name_openai = build_pydantic_model(openai_creds, tier="tier_fast")
    assert isinstance(m_openai, OpenAIChatModel)
    assert name_openai == "gpt-4o-mini"

    anth_creds = BYOKCredentials(provider="anthropic", api_key=SecretStr("sk-ant-test"))
    m_anth, name_anth = build_pydantic_model(anth_creds, tier="tier_reasoning")
    assert isinstance(m_anth, AnthropicModel)
    assert name_anth == "claude-sonnet-4-0"

    gem_creds = BYOKCredentials(provider="gemini", api_key=SecretStr("AIza-test-key"))
    m_gem, name_gem = build_pydantic_model(gem_creds, tier="tier_fast")
    assert isinstance(m_gem, GoogleModel)
    assert name_gem == "gemini-2.5-flash"

    ollama_creds = BYOKCredentials(
        provider="ollama",
        api_key=None,
        base_url="http://127.0.0.1:11434",
    )
    assert ollama_creds.base_url == "http://127.0.0.1:11434/v1"
    m_ollama, name_ollama = build_pydantic_model(ollama_creds, tier="tier_fast")
    assert isinstance(m_ollama, OpenAIChatModel)
    assert name_ollama == "llama3.2"


def test_normalize_ollama_base_url() -> None:
    assert normalize_ollama_base_url(None) == "http://127.0.0.1:11434/v1"
    assert normalize_ollama_base_url("http://localhost:11434/") == "http://localhost:11434/v1"
    assert normalize_ollama_base_url("http://localhost:11434/v1") == "http://localhost:11434/v1"


def test_select_tier_routing() -> None:
    assert select_tier("tier_fast", "Audit discrepancies across invoices") == "tier_fast"
    assert select_tier("tier_reasoning", "Summarize bank.csv") == "tier_reasoning"
    assert select_tier("auto", "Summarize ./bank_december.csv totals") == "tier_fast"
    assert select_tier("auto", "Extract invoice table from receipt.pdf") == "tier_fast"
    assert select_tier("auto", "Reconcile Q4 ledger discrepancies and audit anomalies") == "tier_reasoning"


def test_cost_and_context_estimation() -> None:
    assert estimate_cost_usd("ollama", "llama3.2", 50_000, 10_000) == 0.0

    # gpt-4o-mini: $0.15/1M in, $0.60/1M out
    cost = estimate_cost_usd("openai", "gpt-4o-mini", 1_000_000, 500_000)
    assert cost == pytest.approx(0.45)

    # Cached tokens receive discounted input rate
    cached_cost = estimate_cost_usd("openai", "gpt-4o-mini", 1_000_000, 0, cached_input_tokens=500_000)
    assert cached_cost < estimate_cost_usd("openai", "gpt-4o-mini", 1_000_000, 0)

    assert get_context_window("openai", "gpt-4o-mini") == 128_000
    assert get_context_window("gemini", "gemini-2.5-flash") == 1_000_000
    assert get_context_window("openrouter", "google/gemini-2.5-flash") == 1_000_000
    assert get_context_window("ollama", "llama3.2") == 32_768
    assert redact_secret("Error with sk-12345 failed", "sk-12345") == "Error with [REDACTED] failed"


def test_universal_build_model_supports_arbitrary_openai_compatible_and_native_adapters(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    for env_key in (
        "OPENAI_API_KEY",
        "ANTHROPIC_API_KEY",
        "GEMINI_API_KEY",
        "GOOGLE_API_KEY",
        "GROQ_API_KEY",
        "OPENROUTER_API_KEY",
    ):
        monkeypatch.delenv(env_key, raising=False)

    # Native Anthropic
    anth = build_model("anthropic", "anthropic", "claude-3-7-sonnet-latest", "sk-ant-123")
    assert isinstance(anth, AnthropicModel)

    # Native Google (handles default base_url cleanly)
    goog = build_model(
        "google",
        "google",
        "gemini-2.5-flash",
        "AIza-123",
        base_url="https://generativelanguage.googleapis.com/v1beta",
    )
    assert isinstance(goog, GoogleModel)

    # Universal OpenAICompatibleProvider for Groq, OpenRouter, and Custom local endpoint
    groq = build_model(
        "groq",
        "openai_compatible",
        "llama-3.3-70b-versatile",
        "gsk_test_key",
        base_url="https://api.groq.com/openai/v1",
    )
    assert isinstance(groq, OpenAIChatModel)
    assert isinstance(groq._provider, OpenAICompatibleProvider)
    assert groq._provider.name == "groq"
    assert groq._provider.base_url.rstrip("/") == "https://api.groq.com/openai/v1"

    openrouter = build_model(
        "openrouter",
        "openai_compatible",
        "anthropic/claude-3.7-sonnet",
        "sk-or-test-key",
        base_url="https://openrouter.ai/api/v1",
    )
    assert isinstance(openrouter, OpenAIChatModel)
    assert isinstance(openrouter._provider, OpenAICompatibleProvider)
    assert openrouter._provider.name == "openrouter"
    assert openrouter._provider.base_url.rstrip("/") == "https://openrouter.ai/api/v1"

    # Localhost custom endpoint requires no API key and incurs zero cloud cost
    local_creds = BYOKCredentials(
        provider="custom",
        adapter="openai_compatible",
        api_key=None,
        base_url="http://127.0.0.1:1234/v1",
        tier_fast_model="qwen2.5-coder",
        tier_reasoning_model="qwen2.5-coder",
    )
    assert is_local_provider(local_creds.provider, local_creds.base_url) is True
    assert estimate_cost_usd("custom", "qwen2.5-coder", 10_000, 2_000, base_url="http://127.0.0.1:1234/v1") == 0.0
    local_model, local_name = build_pydantic_model(local_creds, tier="tier_fast")
    assert isinstance(local_model, OpenAIChatModel)
    assert isinstance(local_model._provider, OpenAICompatibleProvider)
    assert local_name == "qwen2.5-coder"

    # Single-attempt probe models (max_retries=0) construct cleanly for all adapters
    assert isinstance(
        build_model("google", "google", "gemini-2.5-flash", "AIza-probe", max_retries=0),
        GoogleModel,
    )
    assert isinstance(
        build_model("anthropic", "anthropic", "claude-3-5-haiku-latest", "sk-ant-probe", max_retries=0),
        AnthropicModel,
    )
    assert isinstance(
        build_model("groq", "openai_compatible", "llama-3.1-8b-instant", "gsk-probe", max_retries=0),
        OpenAIChatModel,
    )


async def test_provider_connection_timeout_never_returns_empty_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from bizagent import router as router_mod

    async def _slow_model_request(*_args: object, **_kwargs: object) -> object:
        raise TimeoutError()

    monkeypatch.setattr(router_mod, "model_request", _slow_model_request)
    ok, _latency, model_name, err = await router_mod.test_provider_connection(
        provider="google",
        api_key="AIza-secret-should-not-leak",
        model="gemini-4-helium",
        timeout_sec=1.0,
    )
    assert ok is False
    assert model_name == "gemini-4-helium"
    assert err is not None and err.strip() != ""
    assert "Timed out" in err
    assert "gemini-4-helium" in err
    assert "AIza-secret-should-not-leak" not in err
