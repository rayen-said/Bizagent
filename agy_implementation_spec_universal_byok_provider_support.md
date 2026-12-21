# Implementation Spec: Universal BYOK Provider & Live Model Discovery

> **Directive for AGY:**
> Implement universal AI provider support across `cli/` (Go) and `agent/` (Python/PydanticAI) so users are no longer limited to hardcoded OpenAI, Anthropic, Google, and Ollama providers. Users should be able to search/select any provider (via `models.dev` or a custom OpenAI-compatible `base_url`), enter their API key, see the live models available under that key, and switch providers seamlessly.
>
> After reading this spec, update `.workspace/STATUS.md` and `.workspace/MILESTONES.md` if `.workspace/` is present.

---

## 1. Architecture Overview

Replace the 4-provider hardcoded enum with a 3-part universal system (matching OpenCode / Hermes):

1. **Provider Registry (`models.dev`):** Fetch and locally cache `https://models.dev/api.json` into `~/.bizagent/cache/models_dev.json` (TTL: 24h) to map provider IDs (e.g., `groq`, `openrouter`, `deepseek`, `mistral`, `together`, `nvidia`, `xai`) to their display name, `base_url`, fallback model list, context windows, and pricing. Always include a `custom` (OpenAI-Compatible) option.
2. **Live Model Discovery (`GET <base_url>/models`):** After the user enters their API key, query `<base_url>/models` with `Authorization: Bearer <api_key>` to validate the key and populate a searchable list of available models. Fall back to the cached `models.dev` model list (or manual text entry) if `/models` is unsupported or returns an error.
3. **Universal Runtime Adapter (PydanticAI):** Keep native PydanticAI adapters for `anthropic` and `google`, and route **all other providers** (including `openai`, `openrouter`, `groq`, `deepseek`, `ollama`, and `custom`) through `OpenAIChatModel` + `OpenAICompatibleProvider`.

---

## 2. Config & Keyring Schema Changes

### `~/.bizagent/config.json` (Non-Secret)
Update the provider configuration schema to support arbitrary provider IDs and explicit `base_url`s:

```json
{
  "active_provider": "openrouter",
  "providers": {
    "openrouter": {
      "name": "OpenRouter",
      "base_url": "https://openrouter.ai/api/v1",
      "adapter": "openai_compatible",
      "tier_fast_model": "google/gemini-2.5-flash",
      "tier_reasoning_model": "anthropic/claude-3.7-sonnet"
    },
    "anthropic": {
      "name": "Anthropic",
      "base_url": "https://api.anthropic.com",
      "adapter": "anthropic",
      "tier_fast_model": "claude-3-5-haiku-latest",
      "tier_reasoning_model": "claude-3-7-sonnet-latest"
    }
  }
}
```

### OS Keyring (`zalando/go-keyring`)
* Store API keys per provider under service `bizagent` and account key `provider:<provider_id>` (e.g., `provider:groq`, `provider:openrouter`).
* **Hard Rule:** Never write raw API keys to `config.json`, `cache/models_dev.json`, SQLite, or logs.

---

## 3. Track A: Go CLI & TUI Changes (`cli/`)

### 3.1 Provider Registry & Discovery Package (`cli/internal/providers/`)
Create a new package `cli/internal/providers` with:
* `registry.go`:
  * Fetches `https://models.dev/api.json` with a 5-second timeout and caches it to `~/.bizagent/cache/models_dev.json`.
  * If offline, loads the stale cache; if no cache exists, falls back to a minimal embedded list (`openai`, `anthropic`, `google`, `openrouter`, `groq`, `deepseek`, `ollama`, `custom`).
  * Exposes `ListProviders() []ProviderMeta` and `GetProvider(id string) (ProviderMeta, bool)`.
* `discover.go`:
  * Implements `DiscoverModels(ctx context.Context, provider ProviderMeta, apiKey string) ([]string, error)`:
    * For `openai_compatible` / `openai` / `ollama`: sends `GET <base_url>/models` with `Authorization: Bearer <apiKey>` and parses `{ "data": [ { "id": "..." } ] }`.
    * For `anthropic`: sends `GET https://api.anthropic.com/v1/models` with `x-api-key: <apiKey>` and `anthropic-version: 2023-06-01`.
    * For `google`: sends `GET https://generativelanguage.googleapis.com/v1beta/models?key=<apiKey>`.
  * Sorts returned model IDs alphabetically and returns a clear authentication error on `401`/`403` so the onboarding wizard can prompt the user to re-enter their key.

### 3.2 Updated `bizagent init` Wizard (`cli/internal/tui/init.go`)
Update the `Huh?` onboarding flow:
1. **Select Provider:** Searchable `huh.NewSelect` populated from `providers.ListProviders()` + `"Custom (OpenAI-Compatible)"`.
2. **Base URL:** Auto-filled from registry; only prompt the user to enter/confirm `base_url` if they chose `custom` or `ollama`.
3. **API Key:** Password-masked input (`huh.EchoModePassword`). Allow empty key if `base_url` points to `localhost` or `127.0.0.1`.
4. **Live Model Discovery:** Show a Bubble Tea spinner while calling `DiscoverModels(...)`.
   * On success: render two searchable `huh.NewSelect` prompts for **Reasoning / Default Model** and **Fast / Cheap Model**.
   * On `/models` 404/unsupported: fall back to `models.dev` cached model list or a free-text `huh.NewInput` for the model ID.
5. **Persist:** Save provider metadata + selected models to `~/.bizagent/config.json`, save the API key to OS keyring, and push credentials to the daemon if running.

### 3.3 TUI Slash Command: `/connect` (`cli/internal/tui/`)
* Add a `/connect` command inside the Bubble Tea TUI that opens the same provider/model switcher flow (or switches between already-configured providers) and immediately calls `POST /v1/config/credentials` on the running daemon without requiring a restart.

---

## 4. Track B: Python PydanticAI Daemon Changes (`agent/`)

### 4.1 Credential Push Endpoint (`agent/bizagent/server.py`)
Update `POST /v1/config/credentials` payload to accept dynamic provider metadata in memory:

```json
{
  "provider_id": "groq",
  "adapter": "openai_compatible",
  "base_url": "https://api.groq.com/openai/v1",
  "api_key": "gsk_...",
  "tier_fast_model": "llama-3.1-8b-instant",
  "tier_reasoning_model": "llama-3.3-70b-versatile"
}
```
* Store credentials strictly in daemon RAM (never persisted to disk or logged).

### 4.2 Universal Model Factory (`agent/bizagent/router.py`)
Refactor the model builder to support any OpenAI-compatible provider via PydanticAI:

```python
from pydantic_ai.models.openai import OpenAIChatModel
from pydantic_ai.providers.openai_compatible import OpenAICompatibleProvider

def build_model(
    provider_id: str,
    adapter: str,
    model_id: str,
    api_key: str | None,
    base_url: str | None = None,
):
    if adapter == "anthropic" or provider_id == "anthropic":
        from pydantic_ai.models.anthropic import AnthropicModel
        from pydantic_ai.providers.anthropic import AnthropicProvider
        return AnthropicModel(model_id, provider=AnthropicProvider(api_key=api_key))

    if adapter == "google" or provider_id == "google":
        from pydantic_ai.models.google import GoogleModel
        from pydantic_ai.providers.google import GoogleProvider
        return GoogleModel(model_id, provider=GoogleProvider(api_key=api_key))

    # Universal path: OpenAI, OpenRouter, Groq, DeepSeek, Mistral, Together, NVIDIA, Ollama, Custom
    provider = OpenAICompatibleProvider(
        name=provider_id,
        base_url=base_url or "https://api.openai.com/v1",
        api_key=api_key or "not-needed",
    )
    return OpenAIChatModel(model_id, provider=provider)
```

---

## 5. Verification & Acceptance Criteria

1. **Go Unit Tests (`cli/`):**
   * Mock `models.dev/api.json` caching and offline fallback.
   * Mock `GET /models` discovery (success, `401 Unauthorized`, and `404` fallback).
   * Verify `go test -v -count=1 ./...` passes.
2. **Python Unit Tests (`agent/`):**
   * Verify `build_model` constructs `AnthropicModel`, `GoogleModel`, and `OpenAIChatModel` with `OpenAICompatibleProvider` for arbitrary `provider_id` + `base_url` (e.g., `groq`, `openrouter`, `custom`).
   * Verify `POST /v1/config/credentials` updates the active router in memory without writing secrets to disk.
   * Verify `uv run pytest -v` passes.
3. **End-to-End Smoke Test:**
   * Run `bizagent init`, select a non-hardcoded provider (e.g., `openrouter` or `groq`), paste an API key, confirm live models are listed and selectable, and verify `bizagent tui` streams a response using that provider.