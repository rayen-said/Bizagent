"""Unit tests for BYOK multi-provider router, tier selection, and cost calculation."""

from __future__ import annotations

import pytest
from pydantic import SecretStr, ValidationError
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.google import GoogleModel
from pydantic_ai.models.openai import OpenAIChatModel

from bizagent.router import (
    BYOKCredentials,
    build_pydantic_model,
    estimate_cost_usd,
    get_context_window,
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
    assert get_context_window("ollama", "llama3.2") == 32_768
    assert redact_secret("Error with sk-12345 failed", "sk-12345") == "Error with [REDACTED] failed"
