# `bizagent` — Technical Architecture & Codebase Reference

> **Applies to:** `bizagent` `v0.3.1` (`docs/api_contract.md` schema `v1.0.0`)
> **Repository Root:** `.` (Monorepo housing Go Track A `cli/`, Python Track B `agent/`, locked IPC contract Track C `docs/api_contract.md`, FTS5 `skills/`, installers `scripts/`, and Charm VHS `demos/`)

This document is the complete engineering reference for `bizagent`. It explains **why** the system is designed the way it is, **how** data, control, credentials, and tool executions flow across process boundaries, and **what** every single tracked file in the repository contains.

---

## Table of Contents

1. [Executive Technical Overview & Design Principles](#1-executive-technical-overview--design-principles)
2. [System Topology & End-to-End Diagrams](#2-system-topology--end-to-end-diagrams)
3. [Runtime Filesystem & SQLite `state.db` Schema](#3-runtime-filesystem--sqlite-statedb-schema)
4. [Deep-Dive Subsystem Mechanics](#4-deep-dive-subsystem-mechanics)
   - [4.1 IPC Contract, Local Auth & Replayable SSE Engine](#41-ipc-contract-local-auth--replayable-sse-engine)
   - [4.2 Universal BYOK Registry, Live Discovery & Tier Router](#42-universal-byok-registry-live-discovery--tier-router)
   - [4.3 PydanticAI Agent Runtime, Dynamic Prompts & 70% Compaction](#43-pydanticai-agent-runtime-dynamic-prompts--70-compaction)
   - [4.4 3-Tier HITL Permission Engine & MCP Client Bus](#44-3-tier-hitl-permission-engine--mcp-client-bus)
   - [4.5 PII Redaction, Spend Cutoffs & Hardened Docker Sandbox](#45-pii-redaction-spend-cutoffs--hardened-docker-sandbox)
   - [4.6 Go CLI Architecture, Bubble Tea TUI State Machine & Self-Updater](#46-go-cli-architecture-bubble-tea-tui-state-machine--self-updater)
5. [Complete File-by-File Repository Reference](#5-complete-file-by-file-repository-reference)
   - [5.1 Repository Root & Build/Release Specs](#51-repository-root--buildrelease-specs)
   - [5.2 Workspace Context (`.workspace/`)](#52-workspace-context-workspace)
   - [5.3 Documentation (`docs/`)](#53-documentation-docs)
   - [5.4 Operational Playbooks (`skills/`)](#54-operational-playbooks-skills)
   - [5.5 Track B — Python PydanticAI Daemon (`agent/`)](#55-track-b--python-pydanticai-daemon-agent)
   - [5.6 Track A — Go CLI & Bubble Tea TUI (`cli/`)](#56-track-a--go-cli--bubble-tea-tui-cli)
   - [5.7 Installer Scripts (`scripts/`) & VHS Demos (`demos/`)](#57-installer-scripts-scripts--vhs-demos-demos)

---

## 1. Executive Technical Overview & Design Principles

`bizagent` is a **local-first, Bring-Your-Own-Key (BYOK) Small-Business Operations CLI AI Agent** designed for local financial/document workflows (CSV bank statements, PDF invoices, SQLite books) and connected business SaaS automation (Gmail, HubSpot CRM, QuickBooks Accounting, Odoo ERP via MCP).

Rather than embedding LLM orchestration directly into a terminal UI or shipping a slow Python CLI, `bizagent` strictly separates **user interaction** from **agent runtime execution** across three tracks:

| Track | Directory / Artifact | Language & Stack | Primary Responsibility |
| :--- | :--- | :--- | :--- |
| **Track A (Client)** | `cli/` | Go (`CGO_ENABLED=0`), Cobra, Charm (`bubbletea`, `lipgloss`, `bubbles`, `glamour`, `huh`), `zalando/go-keyring` | Single-binary CLI, interactive TUI, onboarding wizard, OS keyring access, `models.dev` + live `/models` discovery, daemon supervision, SHA-256 self-updater |
| **Track B (Daemon)** | `agent/` | Python (`uv`, `bizagent-daemon`), FastAPI, Uvicorn, PydanticAI, `polars`, `pdfplumber`, SQLite + FTS5, MCP SDK, Docker CLI | Persistent local HTTP/SSE daemon, PydanticAI `Agent[AgentDeps, str]` runtime, multi-provider LLM router, 3-Tier HITL policy engine, PII scrubber, spend/audit ledger, MCP client bus, Docker sandbox |
| **Track C (Contract)** | `docs/api_contract.md` | Locked JSON / REST + SSE (`v1.0.0`) | Transport, Bearer auth, endpoint payloads, monotonic SSE event envelopes, and structured error codes shared by Track A & Track B |

### Core Architectural Invariants

1. **Decoupled Run Execution:** Every prompt starts an asynchronous `asyncio.Task` inside the daemon (`POST /v1/sessions/{id}/runs` -> `202 Accepted`). Closing the Go TUI (`Ctrl+C` or `/quit`) leaves the OS-detached daemon running; re-opening with `bizagent tui --resume` re-attaches via `GET /v1/runs/{run_id}/events?after_seq=N` without losing events.
2. **Zero-Disk Secret Storage:** BYOK API keys are stored exclusively in the native OS keyring (service `"bizagent"`, account `"provider:<id>"`) by the Go CLI and synced into daemon RAM (`SecretStr` on `DaemonState.credentials`) via `POST /v1/config/credentials`. Keys are never written to `config.json`, `state.db`, `daemon.log`, or `audit_log`.
3. **Loopback-Only Local IPC:** The daemon refuses any non-loopback bind host (`validate_bind_host` permits only `127.0.0.1`, `localhost`, `::1`, or a `0600` Unix Domain Socket on POSIX), disables CORS middleware, and requires a per-boot 32-byte random hex `Authorization: Bearer <token>` written only to `~/.bizagent/daemon.json` (`0600`).
4. **Defense-in-Depth Mutating Boundaries:** Every local and MCP tool invocation passes through the 3-Tier Permission Engine (`HITLPolicyGate`), cloud PII redaction (`PIIScrubber`), daily/monthly spend caps (`SpendTracker`), SQLite trigger-enforced append-only `audit_log`, and (for dynamic Python scripts) a networkless, read-only, non-root Docker sandbox (`DockerSandboxRunner`) that fails closed if Docker is unavailable.

---

## 2. System Topology & End-to-End Diagrams

### 2.1 Component Architecture

```mermaid
flowchart TB
    subgraph UserSpace["User Terminal & OS Services"]
        cli["Go CLI / Bubble Tea TUI (cli/cmd/bizagent, cli/internal/tui)"]
        keyring["OS Keyring (zalando/go-keyring, service: bizagent)"]
        registry["Provider Registry & Discovery (models.dev 24h cache + live /models)"]
        updater["GitHub Releases Self-Updater (SHA-256 + uvx cache refresh)"]
    end

    subgraph IPC["Local IPC Boundary (docs/api_contract.md v1.0)"]
        desc["~/.bizagent/daemon.json (PID, endpoint, 32-byte Bearer token)"]
        transport["Unix Socket (~/.bizagent/run/daemon.sock) OR 127.0.0.1:8765 HTTP+SSE"]
    end

    subgraph Daemon["Local Persistent Python Daemon (agent/bizagent/)"]
        server["FastAPI + Uvicorn Server (server.py, schemas.py)"]
        core["PydanticAI Agent Core (agent_core.py, deps.py)"]
        context["Dynamic Context (profile.py, skills.py FTS5, compaction.py 70%)"]
        router["BYOK Router & Cost Pricing (router.py: Anthropic / Google / OpenAI-Compat)"]
        policy["3-Tier HITL Policy Gate (policy.py: Tier 0 / 1 / 2 + asyncio.Future)"]
        privacy["PII Scrubber (pii.py) & Audit/Spend Tracker (audit.py)"]
        localtools["Local Tier 0 Tools (tools.py: polars CSV, pdfplumber PDF, RO SQLite)"]
        mcpbus["MCP Client Bus (mcp_bus.py: stdio + Streamable HTTP)"]
        sandbox["Docker Sandbox Runner (sandbox.py: --network none --read-only)"]
        db[("SQLite state.db (WAL, sessions, messages_fts, skills_fts, approval_queue, append-only audit_log)")]
    end

    subgraph External["External & Local Backends"]
        llms["Cloud / Local BYOK LLMs (OpenAI, Anthropic, Google, OpenRouter, Groq, Ollama, Custom)"]
        saas["Business SaaS MCP Servers (Gmail, HubSpot CRM, QuickBooks, Odoo ERP)"]
        docker["Docker Engine (python:3.14-slim / Dockerfile.sandbox)"]
    end

    cli <--> keyring
    cli <--> registry
    cli --> updater
    cli --> desc
    cli <-->|"Bearer Auth JSON + Replayable SSE"| transport
    transport <--> server
    server --> core
    server <--> db
    core --> context
    core --> router
    core --> policy
    core --> privacy
    core --> localtools
    core --> mcpbus
    core --> sandbox
    context <--> db
    policy <--> db
    privacy --> db
    router --> llms
    mcpbus <--> saas
    sandbox --> docker
```

### 2.2 Daemon Discovery & Auto-Bootstrap (Dev vs Standalone Binary)

When `bizagent init`, `bizagent tui`, `bizagent run`, or `bizagent daemon start` executes, `cli/internal/daemon/manager.go` (`EnsureRunning`) resolves the daemon transparently regardless of whether the user is inside the git monorepo or running a standalone installed Go binary:

```mermaid
flowchart LR
    start["CLI Command Invoked"] --> probe["Read ~/.bizagent/daemon.json & GET /v1/health"]
    probe -->|"200 OK"| sync["POST /v1/config/credentials (OS Keyring -> Daemon RAM)"]
    probe -->|"Missing / Stale"| clean["Remove stale daemon.json"]
    clean --> find["FindAgentDir: --agent-dir / $BIZAGENT_AGENT_DIR / walk parents for agent/pyproject.toml"]
    find -->|"Found local agent/"| dev["Spawn detached: uv run python -m bizagent.server --workspace <cwd> (15s timeout)"]
    find -->|"Not found (standalone binary)"| uvx["Spawn detached: uvx --from bizagent-daemon>=0.2.0 bizagent-daemon --workspace <cwd> (90s cold-start timeout)"]
    dev --> wait["Poll daemon.json + GET /v1/health"]
    uvx --> wait
    wait -->|"Healthy"| sync
    sync --> ready["Return connected *client.Client"]
```

### 2.3 Agent Run, Replayable SSE & 3-Tier HITL Lifecycle

```mermaid
sequenceDiagram
    actor User
    participant TUI as Go Bubble Tea TUI (cli/internal/tui)
    participant API as FastAPI Daemon (server.py)
    participant Core as PydanticAI Core (agent_core.py)
    participant Gate as HITLPolicyGate (policy.py)
    participant DB as SQLite state.db (memory.py)
    participant LLM as BYOK LLM / MCP Tool

    User->>TUI: Submit prompt (e.g. "Pay invoice #1042 for $1,250")
    TUI->>API: POST /v1/sessions/{sid}/runs (prompt, attachments, tier_preference)
    API->>DB: Persist user message
    API-->>TUI: 202 Accepted (run_id, events_url)
    TUI->>API: GET /v1/runs/{run_id}/events?after_seq=0 (SSE)
    API->>Core: Spawn detached asyncio.Task(execute_agent_run)
    Core->>DB: Pre-call spend cap check & FTS5 SKILL.md retrieval
    Core->>Core: Load dynamic profile.md + 70% context compaction + PII scrub
    Core-->>TUI: SSE run_started (tier_fast or tier_reasoning, model)
    Core->>LLM: Stream model request
    LLM-->>Core: ToolCallPart (quickbooks_pay_bill, amount=$1,250)
    Core->>Gate: authorize(tool_name, args) -> classify_tool_call() -> Tier 2
    Gate->>DB: INSERT approval_queue (status="pending") + audit_log
    Gate-->>TUI: SSE approval_required (Tier 2 diff, phrase, optional PIN)
    Note over Gate: Coroutine awaits asyncio.Future (run paused)
    TUI->>User: Render Tier2Modal (diff preview + phrase + PIN)
    User->>TUI: Type "APPROVE PAY_BILL" + PIN and press Enter
    TUI->>API: POST /v1/approvals/{apr_id} (decision="approve", confirmation_phrase, pin)
    API->>DB: UPDATE approval_queue (status="approved") + audit_log
    API->>Gate: Resolve asyncio.Future(PolicyDecision(allowed=True))
    Gate-->>TUI: SSE approval_resolved
    Core->>LLM: Execute MCP tool & scrub cloud response
    Core-->>TUI: SSE tool_status (succeeded) + text_delta chunks
    Core->>DB: Persist assistant turn, RunUsage tokens/cost, audit_log
    Core-->>TUI: SSE token_usage + optional spend_warning + run_completed
```

---

## 3. Runtime Filesystem & SQLite `state.db` Schema

### 3.1 Home Directory Layout (`~/.bizagent/` or `$BIZAGENT_HOME` / `--home`)

| Path | Owner | Permissions / Format | Contents & Purpose |
| :--- | :--- | :--- | :--- |
| `~/.bizagent/config.json` | Go CLI (`config.go`) | JSON (`0600`) | Active provider ID (`active_provider`), per-provider map (`providers[<id>]` with `adapter`, `base_url`, `tier_fast_model`, `tier_reasoning_model`), `daily_cap_usd`, `monthly_cap_usd`, `default_tier`, `no_icons`, `auto_update`. **Never stores API keys.** |
| `~/.bizagent/daemon.json` | Python Daemon (`server.py`) | JSON (`0600`), ephemeral | Created on daemon boot and deleted on clean shutdown: `version`, `pid`, `transport` (`unix` or `tcp`), `endpoint`, 32-byte hex `auth_token`, `started_at`. |
| `~/.bizagent/run/daemon.sock` | Python Daemon (POSIX) | Unix socket (`0600`) | Default IPC transport on Linux/macOS. Windows uses loopback TCP (`http://127.0.0.1:8765`). |
| `~/.bizagent/daemon.log` | Go Supervisor (`manager.go`) | Plain text log | Stdout/stderr of the detached daemon process for diagnostics. |
| `~/.bizagent/state.db` | Python Daemon (`memory.py`) | SQLite 3 (`WAL` mode) | Persistent sessions, messages, FTS5 search indexes, `approval_queue`, and immutable `audit_log`. |
| `~/.bizagent/profile.md` | User / `profile.py` | Markdown (<=16,000 chars) | Global business context (company, currency, fiscal year, tone) hot-reloaded on every run and merged with workspace `profile.md` or `.bizagent/profile.md`. |
| `~/.bizagent/mcp_servers.json` | User / `mcp_bus.py` | JSON | Configured `stdio` and `streamable_http` MCP servers (`${ENV_VAR}` placeholders expanded at runtime). |
| `~/.bizagent/policy.json` | User / `policy.py` | JSON | Optional Tier 2 policy overrides (`high_value_threshold_usd`, default `1000.0`, and optional `tier2_pin` 4–8 digit PIN). |
| `~/.bizagent/cache/models_dev.json` | Go CLI (`registry.go`) | JSON (24h TTL) | Cached copy of `https://models.dev/api.json` for fast/offline universal provider lookup. |
| `~/.bizagent/cache/update_check.json` | Go CLI (`updater.go`) | JSON (24h TTL) | Cached GitHub Releases latest-version metadata to avoid spamming GitHub API on TUI launch. |
| **OS Keyring (`bizagent`)** | Go CLI (`config.go`) | OS Credential Store | Stores BYOK secrets under service `"bizagent"` and account `"provider:<id>"` (with legacy migration fallback). |

### 3.2 SQLite `state.db` Entity-Relationship Schema (`agent/bizagent/memory.py`)

SQLite is opened with `PRAGMA journal_mode = WAL; PRAGMA foreign_keys = ON;` and serialized via `threading.RLock`.

```mermaid
erDiagram
    sessions ||--o{ messages : "contains (ON DELETE CASCADE)"
    sessions ||--o{ approval_queue : "tracks HITL requests"
    sessions ||--o{ audit_log : "records immutable trail"
    messages ||--|| messages_fts : "FTS5 triggers (AI / AU / AD)"

    sessions {
        TEXT session_id PK "ses_<20hex>"
        TEXT title
        TEXT created_at "RFC3339 UTC"
        TEXT updated_at "RFC3339 UTC"
        REAL total_cost_usd
        INTEGER context_used_tokens
    }

    messages {
        TEXT id PK "msg_<20hex>"
        TEXT session_id FK
        TEXT run_id "run_<20hex>"
        TEXT role "user | assistant | system"
        TEXT content
        TEXT model_messages_json "Serialized PydanticAI ModelMessage list"
        INTEGER input_tokens
        INTEGER output_tokens
        REAL cost_usd
        TEXT created_at
    }

    messages_fts {
        TEXT message_id "UNINDEXED"
        TEXT session_id "UNINDEXED"
        TEXT role "UNINDEXED"
        TEXT content "FTS5 tokenized"
    }

    skills_fts {
        TEXT skill_name "FTS5 indexed"
        TEXT path "UNINDEXED"
        TEXT content "FTS5 tokenized"
    }

    approval_queue {
        TEXT approval_id PK "apr_<20hex>"
        TEXT run_id
        TEXT session_id
        TEXT tool_call_id "tc_<16hex>"
        TEXT tool_name
        TEXT mcp_server
        INTEGER tier "1 or 2"
        TEXT arguments_json
        TEXT preview_json
        TEXT challenge_json
        TEXT status "pending | approved | edited | denied | expired"
        TEXT edited_arguments_json
        TEXT reason
        TEXT expires_at
        TEXT created_at
        TEXT resolved_at
    }

    audit_log {
        TEXT audit_log_id PK "aud_<20hex>"
        TEXT timestamp
        TEXT session_id
        TEXT run_id
        TEXT approval_id
        TEXT event_type
        TEXT tool_name
        INTEGER tier
        TEXT decision
        TEXT actor
        TEXT details_json "Secret-redacted JSON"
        REAL cost_usd
    }
```

**Append-Only Immutability Enforcement:** Two database-level SQLite triggers prevent tampering with `audit_log`:
- `trg_audit_log_no_update`: `BEFORE UPDATE ON audit_log BEGIN SELECT RAISE(ABORT, 'audit_log is append-only'); END;`
- `trg_audit_log_no_delete`: `BEFORE DELETE ON audit_log BEGIN SELECT RAISE(ABORT, 'audit_log is append-only'); END;`

---

## 4. Deep-Dive Subsystem Mechanics

### 4.1 IPC Contract, Local Auth & Replayable SSE Engine

Defined in `docs/api_contract.md`, validated by Pydantic v2 models in `agent/bizagent/schemas.py`, served by `agent/bizagent/server.py`, and consumed by `cli/internal/client/client.go`.

#### Security & Transport Layer
- **Loopback enforcement:** `validate_bind_host()` rejects any host outside `{"127.0.0.1", "localhost", "::1"}`.
- **Auth middleware:** Every `/v1/*` route requires `Authorization: Bearer <auth_token>` matching `DaemonState.auth_token` (constant-time comparison). Missing/invalid tokens return `401 Unauthorized` (`{"error": {"code": "UNAUTHORIZED", ...}}`).
- **Dual client transport:** `client.NewFromDescriptor` builds an `http.Transport` with a custom `DialContext` dialing `unix` sockets (using synthetic base URL `http://unix`) when `transport == "unix"`, or standard TCP loopback when `transport == "tcp"`. Stream reads use a 4 MiB scanner buffer (`maxSSELineBytes`) for large Markdown/diff frames.

#### Canonical Endpoints (`/v1`)

| Method & Path | Purpose | Status / Error Codes |
| :--- | :--- | :--- |
| `GET /v1/health` | Liveness, PID, uptime, `active_runs`, active provider/adapter/models, daily/monthly spend, `db_ok` | `200 OK` |
| `POST /v1/daemon/shutdown` | Graceful (`force=false`) or forced (`force=true`) shutdown | `200 OK`, `409 DAEMON_BUSY` |
| `POST /v1/providers/test` | Ephemeral BYOK connection probe (`max_retries=0`, never persists key) | `200 OK` (`ok`, `latency_ms`, `error`) |
| `POST /v1/config/credentials` | Sync OS keyring credentials & caps into daemon RAM (`SecretStr`) | `200 OK` |
| `POST /v1/sessions` | Create a new persisted session | `201 Created` |
| `GET /v1/sessions` | List sessions ordered by `updated_at DESC` | `200 OK` |
| `GET /v1/sessions/{session_id}` | Session metadata, full message history, and `active_run_id` (for re-attach) | `200 OK`, `404` |
| `POST /v1/sessions/{session_id}/runs` | Launch decoupled async agent run (`prompt`, `attachments`, `headless`, `tier_preference`) | `202 Accepted` |
| `GET /v1/runs/{run_id}/events?after_seq=N` | Replayable SSE event stream with monotonic `seq` cursor | `200 text/event-stream` |
| `POST /v1/runs/{run_id}/cancel` | Cancel running task and emit `run_cancelled` | `200 OK`, `404` |
| `POST /v1/approvals/{approval_id}` | Resolve paused HITL Tier 1/2 tool call (`approve` / `edit` / `deny`, phrase, PIN) | `200 OK`, `400`, `404`, `409` |

#### Replayable SSE Architecture
Each active or recent run is tracked by a `RunRecord` holding:
- `events: list[SSEEnvelope]` — ordered in-memory event log where every frame has a monotonically increasing `seq` (`1, 2, ...`), `event`, `run_id`, `session_id`, `timestamp`, and typed `payload`.
- `condition: asyncio.Condition` — notified on every append so multiple concurrent SSE subscribers wake immediately with zero busy-polling.
- **Event Types:** `run_started`, `text_delta`, `thinking_delta`, `tool_status`, `approval_required`, `approval_resolved`, `token_usage`, `spend_warning`, `context_compacted`, `heartbeat`, and terminal events `run_completed`, `run_failed`, `run_cancelled`.
- When a client reconnects with `?after_seq=K`, the generator yields all buffered frames with `seq > K`, waits on `condition` for new frames (sending periodic `heartbeat` comments), and terminates cleanly upon delivering any event in `TERMINAL_EVENT_TYPES`.

---

### 4.2 Universal BYOK Registry, Live Discovery & Tier Router

#### Go Provider Registry (`cli/internal/providers/registry.go`)
`Registry.ListProviders(ctx)` implements a resilient 4-stage resolution pipeline so onboarding and `/connect` work both online and air-gapped:
1. **Fresh local cache:** Reads `~/.bizagent/cache/models_dev.json` if younger than `DefaultCacheTTL` (24h).
2. **Live `models.dev` fetch:** Fetches `https://models.dev/api.json` (5s timeout), parses providers/models/pricing/context windows, and writes the cache atomically.
3. **Stale cache fallback:** Uses an expired local cache if offline.
4. **Embedded fallback registry:** Built-in metadata for major providers (`openai`, `anthropic`, `google`, `openrouter`, `groq`, `deepseek`, `mistral`, `together`, `nvidia`, `xai`, `ollama`, `custom`).

#### Live Model Discovery (`cli/internal/providers/discover.go`)
Once the user enters a BYOK key (or selects Ollama), `DiscoverModels` queries the provider's live catalog instead of relying solely on static lists:
- **OpenAI-compatible providers:** `GET <base_url>/models` with `Authorization: Bearer <key>`.
- **Google Gemini (`discoverGoogleModels`):** `GET <base_url>/models?pageSize=1000` following `nextPageToken` (up to 5 pages), keeping only models advertising `"generateContent"` in `supportedGenerationMethods` and excluding non-chat families (`aqa`, `*embedding*`, `imagen-*`, `veo-*`, `*-tts*`).
- **Anthropic:** Queries `/v1/models` with `x-api-key` + `anthropic-version` headers (falling back to registry models).
- **Ollama:** Queries local `/api/tags` and `/v1/models` with no API key required.

#### Python Multi-Provider Factory & Tier Routing (`agent/bizagent/router.py`)
- **Three Runtime Adapters:** `infer_adapter(provider_id, explicit_adapter)` maps any provider to:
  - `"anthropic"` -> `AnthropicModel` + `AnthropicProvider` (`AsyncAnthropic`)
  - `"google"` -> `GoogleModel` + `GoogleProvider` (`google-genai` SDK)
  - `"openai_compatible"` -> `OpenAIChatModel` + `OpenAICompatibleProvider` (`AsyncOpenAI` pointed at `base_url`) — supports OpenAI, OpenRouter, Groq, DeepSeek, Mistral, Together, NVIDIA, xAI, Ollama, vLLM, LM Studio, and arbitrary custom endpoints.
- **Fast-Fail Connection Probing (`test_provider_connection`):** Calls `build_model(..., max_retries=0)` (setting `HttpRetryOptions(attempts=1)` for Google and `max_retries=0` for Anthropic/OpenAI clients) and invokes `pydantic_ai.direct.model_request(..., ModelSettings(max_tokens=64))` under a 25s timeout. This avoids 30s+ SDK retry backoffs on `429 RESOURCE_EXHAUSTED` / `503` and prevents output-validation loops on thinking models. Any empty exception string (such as Python's `str(TimeoutError()) == ""`) is normalized into a guaranteed non-empty, API-key-redacted diagnostic message.
- **Automatic Tier Routing (`classify_task_tier`):** When `tier_preference == "auto"`, extraction/summarization/lookup tasks route to `tier_fast` (e.g., `gpt-4o-mini`, `gemini-2.5-flash`, `claude-3-5-haiku-latest`), while complex multi-step reasoning, reconciliation, forecasting, variance analysis, or auditing tasks route to `tier_reasoning` (e.g., `gpt-4o`, `gemini-2.5-pro`, `claude-sonnet-4-0`). Users can override globally (`default_tier`) or per-run (`--tier` / `/tier`).

---

### 4.3 PydanticAI Agent Runtime, Dynamic Prompts & 70% Compaction

#### Agent Construction (`agent/bizagent/agent_core.py`, `deps.py`)
`create_bizagent(model, toolsets=...)` instantiates `Agent[AgentDeps, str]` where `RunContext[AgentDeps]` carries the run's `session_id`, `run_id`, `credentials`, `memory`, `policy_gate`, `skill_manager`, `matched_skills`, `sandbox_runner`, `emit_event` callback, `home_dir`, and `workspace_root`.

Registered local tools on the agent:
1. `tool_csv_extract` (Tier 0) -> `tools.csv_extract` (Polars schema/null stats, numeric aggregates, grouped vendor/category totals, row preview)
2. `tool_pdf_extract` (Tier 0) -> `tools.pdf_extract` (`pdfplumber` page text + structured tables)
3. `tool_sqlite_query` (Tier 0) -> `tools.sqlite_query` (strict read-only SQLite URI `?mode=ro` + regex AST/keyword guard rejecting DML/DDL)
4. `tool_load_skill` (Tier 0) -> loads full `SKILL.md` playbook by name on demand
5. `tool_run_python_sandbox` (Tier 1 HITL-gated) -> executes dynamic Python analysis code inside `DockerSandboxRunner`

#### Dynamic Layered System Prompts (`profile.py`, `skills.py`)
Two `@agent.system_prompt(dynamic=True)` hooks execute fresh on every run (no daemon restart needed when editing Markdown files):
- **`_inject_profile` (`load_dynamic_profile`):** Merges `~/.bizagent/profile.md` (global) + `<workspace>/profile.md` (or `.bizagent/profile.md`), scrubs accidental API key patterns (`_SECRET_RE`), and caps at `16,000` characters.
- **`_inject_skills` (`SkillManager`):** Indexes `skills/**/SKILL.md` (plus user `~/.bizagent/skills/`) into SQLite `skills_fts`. Before each run, `sanitize_fts5_query` strips FTS5 reserved operators (`AND`/`OR`/`NOT`/`NEAR`) and stopwords from the user prompt and runs an FTS5 `MATCH` query to inject only top-relevant playbooks into context.

#### Atomic 70% Context Window Compaction (`compaction.py`)
Before calling the LLM, `maybe_compact_history` checks `estimate_message_tokens(history, extra_text)` against `get_context_window(model_name)`:
- **Trigger:** When utilization `>= 0.70` (`DEFAULT_COMPACT_THRESHOLD`), compaction runs targeting `<= 0.35` (`DEFAULT_COMPACT_TARGET`).
- **Tool-Call Atomicity:** `group_atomic_turns()` groups `ModelMessage` objects starting at each `UserPromptPart` (excluding pure `ToolReturnPart` continuations) so an assistant `ToolCallPart` and its subsequent `ToolReturnPart` are **never** split across the compaction boundary (which would cause provider 400 API errors).
- **Fact Preservation:** Evicted older turns are condensed into a deterministic structured summary preserving monetary amounts (`_MONEY_RE`, e.g., `$1,250.00`) and file references (`_FILE_RE`), persisted back to SQLite, and announced via a `context_compacted` SSE event.

---

### 4.4 3-Tier HITL Permission Engine & MCP Client Bus

#### Permission Classification (`agent/bizagent/policy.py`)
`classify_tool_call(tool_name, arguments, mcp_server=..., high_value_threshold_usd=1000.0)` deterministically classifies every tool call into one of three tiers:

| Tier | Classification Criteria | Execution Behavior |
| :--- | :--- | :--- |
| **Tier 0 (Auto-Allow)** | Exact read-only local tools (`csv_extract`, `pdf_extract`, `sqlite_query`) OR unprefixed MCP verbs starting with `list_`, `get_`, `search_`, `read_`, `fetch_`, `check_`, `find_`, `inspect_`, `query_`, `describe_` | Executes immediately; logged in `audit_log`. |
| **Tier 1 (Confirm-Once)** | Standard mutations: `send_email`, `create_draft`, `reply`, `forward`, `run_python_sandbox`, or verbs matching `create_*`, `update_*`, `edit_*`, `patch_*`, `record_*`, `add_*`, `post_*`, `schedule_*`, `sync_*` (with amount `< $1,000`) | Run pauses on an `asyncio.Future`. Daemon records `approval_queue` row and emits `approval_required` SSE with unified diff preview. TUI shows `Tier1Modal` (`[y]` approve, `[n]` deny, `[e]` inline JSON argument editor). |
| **Tier 2 (High-Risk / Irreversible)** | Destructive/financial patterns (`pay_bill`, `send_wire`, `wire_transfer`, `transfer_funds`, `approve_payroll`, `void_invoice`, `refund`, `chargeback`, `delete_*`, `purge_*`, `destroy_*`, `drop_*`, `cancel_order`, `close_account`) **OR** any mutating tool whose `amount`/`total`/`total_amount`/`payment_amount`/`value` >= `$1,000.00` (configurable via `policy.json`) | Run pauses on `asyncio.Future`. Emits `approval_required` with `Tier2Challenge` requiring exact confirmation phrase (e.g., `APPROVE PAY_BILL`) plus optional 4–8 digit PIN verified server-side. TUI shows `Tier2Modal`. |

In `--headless` mode (`bizagent run --headless`), `HITLPolicyGate` immediately denies all Tier 1 and Tier 2 tool calls and writes a `tool_denied` entry to `audit_log` so unattended cron scripts can never perform unapproved side effects.

#### MCP Client Bus (`agent/bizagent/mcp_bus.py`, `mcp_servers.py`)
- `MCPBus` loads enabled server configs from `~/.bizagent/mcp_servers.json` (supporting both `StdioTransport` and `StreamableHttpTransport` with `${ENV_VAR}` expansion) and ships presets (`KNOWN_MCP_PRESETS`) plus runnable built-in reference MCP servers (`mcp_servers.py`) for **Gmail**, **HubSpot CRM**, **QuickBooks Accounting**, and **Odoo ERP**.
- Every `MCPToolset` is wrapped with `process_tool_call=build_policy_process_tool_call(...)`, guaranteeing that **no external MCP tool can bypass** `HITLPolicyGate`, `tool_status` SSE telemetry, `PIIScrubber` (on cloud LLM return values), or `AuditLogger`.

---

### 4.5 PII Redaction, Spend Cutoffs & Hardened Docker Sandbox

#### PII Scrubbing (`agent/bizagent/pii.py`)
When `not is_local_provider(provider_id, base_url)`, `PIIScrubber.scrub_text()` runs on outbound prompts and tool outputs before sending data to external cloud APIs:
- Deterministic regex detectors: API secrets (`sk-*`, `AIza*`, `xox*`), US SSNs, IBANs, labeled bank account/routing numbers, Luhn-validated 13–19 digit payment card numbers, email addresses, and phone numbers.
- Optional **Microsoft Presidio** (`AnalyzerEngine` + `AnonymizerEngine`) if installed in the Python environment, gracefully falling back to regex-only when absent.
- Bypassed automatically for local endpoints (`ollama`, `127.0.0.1`, `localhost`).

#### Spend Cutoffs & Immutable Auditing (`agent/bizagent/audit.py`)
- **`SpendTracker`:** Computes pre-call projected cost (`estimate_pre_call_cost_usd`) and actual post-call cost from PydanticAI `RunUsage` (`input_tokens`, `output_tokens`, `cache_read_tokens`) using `MODEL_PRICING_PER_1M`.
- **Thresholds:** Emits `spend_warning` SSE at `>= 80%` of daily or monthly cap (rendered as a pinned warning banner in the Go TUI) and hard-aborts runs (`SPEND_CAP_EXCEEDED`) when projected or cumulative spend hits `>= 100%` of `daily_cap_usd` or `monthly_cap_usd`.
- **`AuditLogger`:** Redacts any dictionary keys matching `api_key|secret|password|token|authorization|pin` and token-like values before inserting into the trigger-protected SQLite `audit_log` table.

#### Hardened Docker Sandbox (`agent/bizagent/sandbox.py`, `agent/Dockerfile.sandbox`)
Dynamic Python data analysis scripts executed via `tool_run_python_sandbox` (Tier 1 HITL-gated) never run directly on the host OS:
1. **Input validation (`validate_sandbox_inputs`):** Resolves requested file paths, rejects any traversal outside `workspace_root`, and blocks sensitive filenames (`daemon.json`, `config.json`, `state.db*`, `mcp_servers.json`, `policy.json`).
2. **Fail-closed availability:** If the Docker CLI or daemon is unreachable, raises `SandboxUnavailableError` — **never** falls back to host `exec()`.
3. **Ephemeral locked-down container:** Copies approved input files into a temp staging directory mounted read-only (`/workspace:ro`) and runs `python:3.14-slim` (or built `Dockerfile.sandbox`) with:
   - `--rm`, `--network none`, `--read-only`
   - `--cap-drop ALL`, `--security-opt no-new-privileges`
   - `--pids-limit 64`, `--memory 256m`, `--cpus 1.0`, `--user 65534:65534`
   - `--tmpfs /tmp:rw,noexec,nosuid,size=64m`
   - Strict `30s` execution timeout and `32 KiB` stdout/stderr truncation cap.

---

### 4.6 Go CLI Architecture, Bubble Tea TUI State Machine & Self-Updater

#### Cobra Command Tree (`cli/cmd/bizagent/`)
- `bizagent` (`--home`, `--no-icons`, `--update`, `--check-update`, `--version`) — `PersistentPreRun` cleans up any Windows `<exe>.old` self-update artifact.
  - `bizagent init` — Interactive Charm `Huh?` wizard (or non-interactive flags) selecting provider from `models.dev`, discovering live `/models`, storing API key in OS keyring, and running `POST /v1/providers/test`.
  - `bizagent tui [--session <id>] [--resume]` — Launches full-screen Bubble Tea TUI (`tea.WithAltScreen()`), auto-starts daemon, syncs credentials, and re-attaches active runs.
  - `bizagent run [prompt] [--headless] [--json] [--tier ...] [--attach ...]` — Single-shot CLI/cron execution (supports piped `stdin`, auto-extracts local file paths from prompt).
  - `bizagent daemon start|stop|status` — Manages detached daemon lifecycle.
  - `bizagent model [list|set|tier]` — Lists live models, updates `tier_fast`/`tier_reasoning` or default tier, and live-syncs running daemon.
  - `bizagent usage [--json]` — Reports active provider, spend totals, caps, and session count.
  - `bizagent settings [show|set]` — Views or edits spend caps, default tier, `--no-icons`, and `auto_update`.
  - `bizagent update [--check]` — Runs GitHub Releases self-update + `uvx` daemon wheel upgrade.

#### Bubble Tea TUI State Machine (`cli/internal/tui/`)
`tui.Model` follows the Elm Architecture (`Init() -> Update(tea.Msg) -> View()`):
- **Async SSE Pump:** `startRunCmd` opens `client.StreamRunEvents`; `waitNextSSEMsg` recursively reads one `SSEEnvelope` at a time into `sseEventMsg`, streaming `text_delta` tokens directly into the live `ChatEntry`, rendering completed Markdown through Glamour (`markdown.go`), and updating live token/context/cost metrics in the top banner (`banner.go`, auto-collapsing under `< 80` columns, supporting `Ctrl+B` manual toggle and `--no-icons` 7-bit ASCII).
- **Modal Priority Stack:** While any modal is active, keyboard input routes exclusively to the top modal in priority order: `ConnectModal` (`/connect`), `ModelModal` (`/model`), `SettingsModal` (`/settings`), `Tier2Modal` (high-risk HITL), `Tier1Modal` (confirm/edit HITL).
- **Internal Slash Commands (`commands.go`):** Typing `/` renders a live filtered autocomplete menu across all 13 commands: `/help`, `/model`, `/tier`, `/connect`, `/usage`, `/settings`, `/status`, `/new`, `/sessions`, `/session`, `/clear`, `/update`, `/quit`.

#### SHA-256 Self-Updater (`cli/internal/updater/updater.go`, `update_cmd.go`)
- Queries GitHub Releases (`rayen-said/Bizagent`, overridable via `BIZAGENT_UPDATE_REPO`), compares SemVer (`CompareSemVer`), selects the matching OS/arch `.tar.gz` (Linux/macOS) or `.zip` (Windows) archive, and downloads `checksums.txt`.
- Verifies SHA-256 digest before extracting the binary and performs an atomic replacement (on Windows, renames running `<exe>` -> `<exe>.old`, moves new binary into place, and deletes `<exe>.old` on next CLI invocation).
- Runs a best-effort `uvx --upgrade-package bizagent-daemon --from bizagent-daemon>=0.2.0 bizagent-daemon --help` (`refreshUVXDaemonCache`) so standalone installations stay aligned with the latest PyPI daemon wheel.

---

## 5. Complete File-by-File Repository Reference

Every tracked file in the repository (`git ls-files`) is documented below by directory.

### 5.1 Repository Root & Build/Release Specs

| File | Role & Contents |
| :--- | :--- |
| `.gitignore` | Ignores build artifacts (`dist/`, `*.exe`, Go test binaries), Python caches (`.venv/`, `__pycache__/`, `.pytest_cache/`), local SQLite DBs, and editor/OS temp files. |
| `.goreleaser.yaml` | GoReleaser v2 build & packaging spec: runs `go -C cli mod tidy`, builds static (`CGO_ENABLED=0`) `bizagent` binaries for `linux`/`darwin`/`windows` x `amd64`/`arm64` injecting `version.Version` via `-ldflags`, archives `.tar.gz`/`.zip` with `README.md`, `docs/api_contract.md`, `skills/`, `scripts/`, and `agent/` sources, and emits SHA-256 `checksums.txt`. |
| `README.md` | User-facing project overview: value proposition, Homebrew / Scoop / WinGet / archive / source installation, quickstart (`bizagent init`, `tui`, `run`), CLI & TUI slash command tables, security overview, and FAQ targeting `https://github.com/rayen-said/Bizagent`. |
| `bizagent_task_plan.md` | Original read-only Phase 0–4 architectural specification and milestone task breakdown (never modified). |
| `agy_implementation_spec_universal_byok_provider_support.md` | Read-only Milestone 6 engineering specification for `models.dev` universal BYOK provider support, live `/models` discovery, `provider:<id>` keyring schema, `/connect`, and `OpenAICompatibleProvider`. |

---

### 5.2 Workspace Context (`.workspace/`)

| File | Role & Contents |
| :--- | :--- |
| `.workspace/CONTEXT.md` | Persistent architectural brief, tech stack summary, monorepo conventions, and non-negotiable engineering constraints. |
| `.workspace/MILESTONES.md` | Complete execution roadmap tracking Phases 0–4 plus Milestones 6–7 with per-task completion markers and commit history. |
| `.workspace/STATUS.md` | Concise (<150 lines) live project status brief, test counts, environment notes, and chronological engineering change log. |

---

### 5.3 Documentation (`docs/`)

| File | Role & Contents |
| :--- | :--- |
| `docs/ARCHITECTURE.md` | **This document** — deep technical architecture, Mermaid topology/sequence/ER diagrams, subsystem internals, and exhaustive file-by-file reference. |
| `docs/api_contract.md` | Locked `v1.0.0` Track C IPC contract specifying Unix socket / `127.0.0.1` transport, `~/.bizagent/daemon.json`, Bearer auth, all 10 REST/SSE endpoints, all SSE payload schemas, and error codes. |
| `docs/RELEASE_GUIDE.md` | Step-by-step operator release runbook covering single-binary Go distribution, PyPI `bizagent-daemon` publishing (`uv build`/`uv publish`), Docker/GHCR sandbox image publishing, GoReleaser GitHub Releases, and Homebrew/Scoop/WinGet taps. |

---

### 5.4 Operational Playbooks (`skills/`)

Indexed automatically into SQLite `skills_fts` by `agent/bizagent/skills.py` and injected into system prompts on matching prompts:

| File | Role & Contents |
| :--- | :--- |
| `skills/bank-reconciliation/SKILL.md` | Playbook for reconciling bank statement CSVs (`csv_extract`) against accounting ledgers, detecting duplicates/unmatched fees, and formatting variance tables. |
| `skills/expense-categorization/SKILL.md` | Playbook for classifying vendor transactions into chart-of-accounts categories, flagging recurring SaaS charges, and identifying deductible expenses. |
| `skills/inventory-reorder/SKILL.md` | Playbook for checking stock levels (Odoo ERP / CSV exports), computing reorder points and lead times, and drafting Tier 1/2 purchase orders. |
| `skills/invoice-followup/SKILL.md` | Playbook for identifying overdue AR invoices (QuickBooks / PDF extracts), looking up customer contacts (HubSpot CRM), and drafting polite Tier 1 follow-up emails (Gmail). |

---

### 5.5 Track B — Python PydanticAI Daemon (`agent/`)

#### Packaging & Sandbox Image
| File | Role & Contents |
| :--- | :--- |
| `agent/pyproject.toml` | Hatchling/uv package manifest for `bizagent-daemon` (`v0.3.1`), declaring Python runtime dependencies (`pydantic-ai`, `fastapi`, `uvicorn`, `polars`, `pdfplumber`, `mcp`), console entrypoint `bizagent-daemon = "bizagent.server:main"`, and pytest dev dependencies. |
| `agent/uv.lock` | Deterministic `uv` dependency lockfile pinning all Python wheels and transitive versions. |
| `agent/Dockerfile.sandbox` | Hardened non-root sandbox image (`python:3.14-slim`) pre-installing safe data-analysis libraries (`polars`, `pypdf`/CSV utilities) and dropping privileges to `65534:65534` (`nobody`) for `DockerSandboxRunner`. |

#### Core Daemon Package (`agent/bizagent/`)
| File | Role & Key Exports |
| :--- | :--- |
| `agent/bizagent/__init__.py` | Package marker and version export for `bizagent`. |
| `agent/bizagent/server.py` | FastAPI + Uvicorn daemon entrypoint (`main`, `create_app`, `DaemonState`, `RunRecord`, `DaemonStore`, `InMemoryStore`, `validate_bind_host`). Manages `~/.bizagent/daemon.json` lifecycle, Bearer auth dependency, all `/v1/*` REST endpoints, replayable SSE event streaming, background run tasks, and HITL approval resolution. |
| `agent/bizagent/schemas.py` | Pydantic v2 models implementing `docs/api_contract.md` `v1.0.0`: `DaemonDescriptor`, `HealthResponse`, `ProviderTestRequest`/`Response`, `CredentialsConfigRequest`/`Response`, `SessionSummary`/`Detail`, `CreateRunRequest`/`Response`, `SSEEnvelope`, all 13 `SSEEventType` payload models, `ApprovalDecisionRequest`/`Response`, and `ErrorEnvelope`. |
| `agent/bizagent/agent_core.py` | PydanticAI runtime orchestration (`create_bizagent`, `execute_agent_run`). Wires `Agent[AgentDeps, str]`, dynamic `profile.md` & FTS5 `SKILL.md` system prompts, Tier 0 local tools, Tier 1 sandbox tool, MCP toolsets, PII scrubbing, 70% context compaction, streaming `text_delta` emission, and post-run `SpendTracker` + SQLite persistence. |
| `agent/bizagent/deps.py` | Defines `AgentDeps` (`RunContext` payload), base `PolicyGate` / `PolicyDecision` interfaces, `EventEmitter` / `ApprovalRequester` callbacks, and `load_profile_markdown`. |
| `agent/bizagent/router.py` | Universal BYOK multi-provider factory (`BYOKCredentials`, `infer_adapter`, `build_model`, `build_pydantic_model`, `test_provider_connection`, `classify_task_tier`, `estimate_cost_usd`, `get_context_window`, `is_local_provider`, `redact_secret`), `DEFAULT_BASE_URLS`, `DEFAULT_MODELS`, and `MODEL_PRICING_PER_1M`. |
| `agent/bizagent/memory.py` | Thread-safe `SQLiteMemoryStore` managing `state.db` (`WAL`, foreign keys): sessions, messages + serialized `ModelMessage` JSON, FTS5 `messages_fts` & `skills_fts`, `approval_queue` CRUD, spend aggregation queries (`get_spend_totals`), and append-only `audit_log` writes protected by SQLite `ABORT` triggers. |
| `agent/bizagent/policy.py` | 3-Tier Permission Engine (`classify_tool_call`, `ToolClassification`, `HITLPolicyGate`, `PolicyConfig`, `load_policy_config`). Implements Tier 0/1/2 verb/regex & `$1,000` amount classification, unified diff preview builder, Tier 2 confirmation phrase + PIN verification, `asyncio.Future` pause/resume registry, and headless auto-deny. |
| `agent/bizagent/mcp_bus.py` | MCP client orchestrator (`MCPServerConfig`, `KNOWN_MCP_PRESETS`, `builtin_stdio_server_configs`, `MCPBus`, `build_policy_process_tool_call`). Connects `stdio` and `streamable_http` `MCPToolset` instances via `AsyncExitStack` and wraps every tool invocation with HITL policy, PII scrubbing, SSE telemetry, and audit logging. |
| `agent/bizagent/mcp_servers.py` | Standalone runnable reference MCP servers (`create_business_mcp_server`, `SUPPORTED_BUILTIN_SERVERS`) implementing realistic Tier 0/1/2 tools for **Gmail**, **HubSpot CRM**, **QuickBooks Accounting**, and **Odoo ERP** over real MCP `stdio` or Streamable HTTP transports. |
| `agent/bizagent/tools.py` | Tier 0 read-only local data tools: `csv_extract` (`polars` profiling + grouping), `pdf_extract` (`pdfplumber` text + table extraction), and `sqlite_query` (strict `?mode=ro` read-only SQLite execution with DML/DDL regex blocking). |
| `agent/bizagent/profile.py` | Dynamic layered `profile.md` loader (`load_dynamic_profile`, `DEFAULT_PROFILE_TEMPLATE`) merging global `~/.bizagent/profile.md` and workspace `profile.md` / `.bizagent/profile.md` with secret redaction and 16k-char truncation. |
| `agent/bizagent/skills.py` | FTS5 playbook engine (`SkillDocument`, `SkillManager`, `sanitize_fts5_query`, `default_skill_dirs`). Parses YAML frontmatter + Markdown bodies from `SKILL.md` files, indexes them into `skills_fts`, and ranks top matches per user prompt. |
| `agent/bizagent/compaction.py` | 70% context-window auto-compaction engine (`maybe_compact_history`, `group_atomic_turns`, `estimate_message_tokens`, `CompactionOutcome`). Compacts older turns to <=35% target while preserving `$` amounts, filenames, and `ToolCallPart`/`ToolReturnPart` atomicity. |
| `agent/bizagent/pii.py` | Outbound cloud privacy filter (`PIIScrubber`, `_passes_luhn`). Redacts API keys, SSNs, IBANs, labeled bank/routing numbers, Luhn-valid card numbers, emails, and phones, with optional Microsoft Presidio enhancement. |
| `agent/bizagent/audit.py` | `AuditLogger` (secret-scrubbing facade over immutable `audit_log`), `SpendTracker` (`80%` warning / `100%` daily & monthly cutoff enforcement), and `estimate_pre_call_cost_usd`. |
| `agent/bizagent/sandbox.py` | Hardened ephemeral Docker script executor (`DockerSandboxRunner`, `validate_sandbox_inputs`, `SandboxExecutionResult`, `SandboxUnavailableError`, `SandboxSecurityError`) enforcing `--network none`, `--read-only`, `--cap-drop ALL`, memory/CPU/PID limits, non-root UID, and fail-closed behavior. |

#### Python Test Suite (`agent/tests/`)
| File | Verified Subsystem & Invariants |
| :--- | :--- |
| `agent/tests/test_smoke.py` | Basic package import and daemon environment smoke checks. |
| `agent/tests/test_server.py` | FastAPI endpoints, loopback host rejection, Bearer auth (`401`), `daemon.json` creation/cleanup, session CRUD, decoupled runs, and `?after_seq=` SSE replay. |
| `agent/tests/test_memory.py` | `SQLiteMemoryStore` persistence, `messages_fts` / `skills_fts` search, `approval_queue` transitions, and SQLite trigger enforcement rejecting `UPDATE`/`DELETE` on `audit_log`. |
| `agent/tests/test_router.py` | Multi-provider adapter inference (`anthropic`/`google`/`openai_compatible`), `build_model` with `max_retries=0`, `test_provider_connection` `TimeoutError` non-empty diagnostic formatting, and pricing/context lookups. |
| `agent/tests/test_tier_routing.py` | `classify_task_tier` heuristics routing extraction prompts to `tier_fast` and complex analysis prompts to `tier_reasoning`, plus explicit override precedence. |
| `agent/tests/test_tools.py` | `csv_extract` Polars aggregation/grouping, `pdf_extract` table/text parsing, and `sqlite_query` read-only enforcement (blocking `DROP`/`INSERT`/`UPDATE`). |
| `agent/tests/test_profile.py` | Layered global + workspace `profile.md` loading, hot-reloading on edits, secret scrubbing, and 16k truncation. |
| `agent/tests/test_skills.py` | `SKILL.md` frontmatter parsing, FTS5 indexing, `sanitize_fts5_query` injection/operator safety, and on-demand retrieval. |
| `agent/tests/test_compaction.py` | 70% threshold trigger, <=35% target reduction, preservation of monetary figures/file paths, and unbroken `ToolCallPart`/`ToolReturnPart` pairs. |
| `agent/tests/test_policy.py` | 3-Tier tool classification (Tier 0 read-only, Tier 1 mutations, Tier 2 destructive verbs & `>=$1,000` threshold), diff preview formatting, and phrase/PIN validation. |
| `agent/tests/test_hitl_flow.py` | End-to-end daemon HITL pause/resume over HTTP+SSE: Tier 1 approve/edit/deny, Tier 2 phrase/PIN challenge rejection & acceptance, and headless auto-deny. |
| `agent/tests/test_mcp_bus.py` | Real `stdio` and `streamable_http` MCP connections against built-in Gmail, HubSpot, QuickBooks, and Odoo reference servers. |
| `agent/tests/test_mcp_policy_gate.py` | Verifies `build_policy_process_tool_call` intercepts every MCP tool call with HITL approval, PII scrubbing, and audit logging. |
| `agent/tests/test_pii.py` | Regex + Luhn credit card, SSN, IBAN, bank account, secret key, email, and phone redaction, plus local-provider bypass. |
| `agent/tests/test_audit.py` | `AuditLogger` secret sanitization and append-only persistence across tool and run events. |
| `agent/tests/test_spend_cutoffs.py` | Pre-call cost projection, `80%` `spend_warning` SSE emission, and `100%` daily/monthly hard run rejection (`SPEND_CAP_EXCEEDED`). |
| `agent/tests/test_sandbox.py` | Docker CLI flag hardening (`--network none`, `--read-only`, `--cap-drop ALL`, UID `65534`), path traversal & sensitive-file blocking, timeout enforcement, and fail-closed `SandboxUnavailableError`. |
| `agent/tests/test_agent_e2e.py` | Full end-to-end PydanticAI daemon run tests using deterministic `FunctionModel` across CSV summarization, tools, streaming SSE, and persistence. |
| `agent/tests/test_packaging.py` | Validates `.goreleaser.yaml`, `pyproject.toml` version alignment (`0.3.1`), `version.go` parity, installer script presence (`scripts/install.sh`, `scripts/install-dev.ps1`), and `Dockerfile.sandbox`. |
| `agent/tests/test_vhs_tapes.py` | Validates Charm VHS `.tape` demo scripts and sample fixtures in `demos/` for syntax, expected outputs, and non-empty rendered `.gif` artifacts. |

---

### 5.6 Track A — Go CLI & Bubble Tea TUI (`cli/`)

#### Module Root
| File | Role & Contents |
| :--- | :--- |
| `cli/go.mod` | Go module `github.com/hermes/bizagent/cli` declaring Cobra, Charm (`bubbletea`, `bubbles`, `lipgloss`, `glamour`, `huh`), `zalando/go-keyring`, and `mattn/go-isatty`. |
| `cli/go.sum` | Cryptographic module checksums for Go dependencies. |
| `cli/deps_test.go` | Sanity test ensuring all core Track A dependencies compile and resolve cleanly. |

#### Cobra CLI Entrypoint & Subcommands (`cli/cmd/bizagent/`)
| File | Role & Key Symbols |
| :--- | :--- |
| `cli/cmd/bizagent/main.go` | Binary `main()` invoking `NewRootCmd().Execute()` with standard exit code handling. |
| `cli/cmd/bizagent/root.go` | `NewRootCmd()`, `RootOptions` (`--home`, `--no-icons`, `--update`, `--check-update`, `--version`), `PersistentPreRun` (`updater.CleanupOldBinary`), and registration of all 8 subcommands. |
| `cli/cmd/bizagent/init_cmd.go` | `newInitCmd`: launches interactive `onboard.RunInteractive` (`Huh?` wizard) or non-interactive `onboard.RunNonInteractive` when `--provider` is supplied. |
| `cli/cmd/bizagent/tui_cmd.go` | `newTUICmd`: ensures daemon is running, syncs OS keyring credentials, loads or creates session (supporting `--session` and `--resume` with `AttachRunID`), detects terminal dark/light background, and starts `tea.NewProgram(model, tea.WithAltScreen())`. |
| `cli/cmd/bizagent/run_cmd.go` | `newRunCmd`: single-shot and `--headless` cron runner reading prompts from args or `stdin`, auto-extracting local file attachments, streaming SSE events to stdout or structured JSON (`--json`). |
| `cli/cmd/bizagent/daemon_cmd.go` | `newDaemonCmd`: `daemon status [--json]`, `daemon start [--port] [--json]`, and `daemon stop [--force] [--timeout]`. |
| `cli/cmd/bizagent/ops_cmds.go` | `newUsageCmd`, `newSettingsCmd` (`show`, `set`), and `newModelCmd` (`list`, `set`, `tier`) with live daemon credential re-sync (`syncIfDaemonRunning`). |
| `cli/cmd/bizagent/update_cmd.go` | `newUpdateCmd`, `runSelfUpdateCLI`, and `refreshUVXDaemonCache` (invoking `uvx --upgrade-package bizagent-daemon` after binary self-update). |
| `cli/cmd/bizagent/root_test.go` | Unit tests for root flags, `--version`, `--no-icons`, and Cobra subcommand wiring. |
| `cli/cmd/bizagent/phase3_cli_test.go` | Integration tests for `daemon start|status|stop`, `run --headless --json`, stdin piping, and `model`/`usage`/`settings` CLI commands. |

#### Internal Packages (`cli/internal/`)
| File | Role & Key Symbols |
| :--- | :--- |
| `cli/internal/client/client.go` | `Client`, `LoadDescriptor`, `NewFromHome`, `NewFromDescriptor` (Unix socket & TCP loopback `http.Transport`), Bearer auth header injection, REST methods for every `/v1/*` endpoint, and 4 MiB buffered `StreamRunEvents` SSE reader. |
| `cli/internal/client/types.go` | Go struct equivalents of `docs/api_contract.md` payloads (`DaemonDescriptor`, `HealthResponse`, `ProviderTestRequest`/`Response`, `CredentialsConfigRequest`, `SessionSummary`/`Detail`, `CreateRunRequest`/`Response`, `SSEEnvelope`, `StreamItem`, `ApprovalDecisionRequest`/`Response`, `APIError`). |
| `cli/internal/client/client_test.go` | Tests HTTP/Unix-socket client auth, error envelope decoding, and SSE framing/replay. |
| `cli/internal/config/config.go` | `Config`, `ProviderConfig`, `SecretStore` interface, `OSKeyringStore` (`zalando/go-keyring` service `"bizagent"`, account `"provider:<id>"`), `MemorySecretStore` (tests), `Load`/`Save` (`~/.bizagent/config.json`), `InferAdapter`, `DefaultBaseURLForProvider`, `NormalizeTier`. |
| `cli/internal/config/config_test.go` | Tests multi-provider `config.json` persistence, legacy config migration, keyring secret isolation, and spend cap defaults. |
| `cli/internal/daemon/manager.go` | `Status`, `StopAndWait`, `FindAgentDir`, `EnsureRunning` (dev `uv run` + standalone `uvx --from bizagent-daemon>=0.2.0` 90s cold-start fallback + `--workspace` forwarding), and `SyncCredentials`. |
| `cli/internal/daemon/sysproc_unix.go` | POSIX (`!windows`) `detachSysProcAttr` setting `Setsid: true` so the daemon survives TUI exit/SIGHUP. |
| `cli/internal/daemon/sysproc_windows.go` | Windows `detachSysProcAttr` setting `CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS` and `HideWindow: true`. |
| `cli/internal/daemon/manager_test.go` | Tests daemon status probing, stale descriptor cleanup, `FindAgentDir`, and standalone `uvx` launch command construction. |
| `cli/internal/onboard/wizard.go` | `RunInteractive` and `RunNonInteractive` BYOK onboarding orchestration: saves `config.json`, writes key to OS keyring, ensures daemon is running, probes `POST /v1/providers/test` (35s timeout), and formats actionable fallback diagnostics on failure. |
| `cli/internal/onboard/wizard_test.go` | Tests non-interactive onboarding, keyring persistence, and clear diagnostic output when daemon probe fails or returns an empty error string. |
| `cli/internal/providers/registry.go` | `Registry`, `ProviderMeta`, `ModelMeta`, `NewRegistry`, `ListProviders`, `GetProvider` — 24h `models.dev/api.json` disk cache, live fetch, stale cache fallback, and embedded provider directory. |
| `cli/internal/providers/discover.go` | `DiscoverModels`, `discoverGoogleModels` (`pageSize=1000` + `nextPageToken` pagination + `generateContent` / non-chat filtering), OpenAI-compatible `/models`, Anthropic `/v1/models`, and Ollama `/api/tags`. |
| `cli/internal/providers/providers_test.go` | Tests `models.dev` caching/offline fallback, live OpenAI-compatible discovery, and Google pagination + embedding/imagen/TTS exclusion. |
| `cli/internal/theme/theme.go` | `Theme`, `IconSet`, `New(noIcons)`, `GlamourStyle(noIcons, darkBg)` — `lipgloss.AdaptiveColor` light/dark palettes plus pure 7-bit ASCII `--no-icons` fallback icons & borders. |
| `cli/internal/theme/theme_test.go` | Verifies 7-bit ASCII purity in `--no-icons` mode and adaptive theme construction. |
| `cli/internal/tui/model.go` | Core Bubble Tea `Model` (`NewModel`, `Init`, `Update`, `View`), `DaemonAPI` interface, SSE event stream pump, chat viewport + input layout, spend warning/cutoff banners, modal dispatch, and `ExtractLocalAttachments`. |
| `cli/internal/tui/init.go` | Interactive Charm `Huh?` onboarding form (`RunHuhOnboardingForm`) with searchable provider selection from `models.dev`, masked API key input, live discovered model dropdowns, and custom endpoint/spend-cap configuration. |
| `cli/internal/tui/banner.go` | Top telemetry status bar (`renderBanner`) displaying provider, active tier/model, session/daily/monthly USD spend, token/context %, and automatic `<80`-column compact collapse (`Ctrl+B` toggle). |
| `cli/internal/tui/markdown.go` | Glamour Markdown renderer (`renderMarkdown`) adapting word wrap to terminal viewport width and switching styles for dark/light/ASCII modes. |
| `cli/internal/tui/commands.go` | Registry and handlers for all 13 internal TUI slash commands (`SlashCommands`, `FilterSlashCommands` live `/` autocomplete, `/help`, `/model`, `/tier`, `/connect`, `/usage`, `/settings`, `/status`, `/new`, `/sessions`, `/session`, `/clear`, `/update`, `/quit`). |
| `cli/internal/tui/connect_modal.go` | Interactive `/connect` Bubble Tea modal (`ConnectModal`) for hot-switching BYOK providers, entering/updating keyring API keys, discovering live models, and pushing `POST /v1/config/credentials` without restarting the daemon. |
| `cli/internal/tui/model_modal.go` | Interactive `/model` modal (`ModelModal`) for browsing live-discovered models and reassigning `tier_fast` / `tier_reasoning` on the fly. |
| `cli/internal/tui/settings_modal.go` | Interactive `/settings` modal (`SettingsModal`) for editing daily/monthly spend caps, default tier, `--no-icons`, and `auto_update` flags. |
| `cli/internal/tui/hitl_tier1.go` | `Tier1Modal` rendering unified tool diff previews with `[y]` approve, `[n]` deny, and `[e]` inline JSON argument editor. |
| `cli/internal/tui/hitl_tier2.go` | `Tier2Modal` rendering high-risk warning box, diff preview, required confirmation phrase input (`APPROVE <VERB>`), and masked PIN input. |
| `cli/internal/tui/model_test.go` | Unit tests for `tui.Model` layout, SSE streaming updates, banner collapse under `<80` cols, and `--no-icons` rendering. |
| `cli/internal/tui/acceptance_test.go` | Phase 1 Go TUI acceptance tests against live/mock daemon SSE streams and Markdown rendering. |
| `cli/internal/tui/phase2_acceptance_test.go` | Phase 2 acceptance tests verifying Tier 1 & Tier 2 HITL approvals, argument editing, and rejection flows end-to-end. |
| `cli/internal/tui/phase3_acceptance_test.go` | Phase 3 acceptance tests verifying session resume (`--resume`), active run re-attachment, spend warnings, and context compaction notices. |
| `cli/internal/tui/hitl_test.go` | Focused unit tests for `Tier1Modal` (approve/deny/JSON edit validation) and `Tier2Modal` (phrase + PIN verification). |
| `cli/internal/tui/connect_test.go` | Unit tests for `/connect` provider search, keyring writes, live discovery, and daemon credential hot-sync. |
| `cli/internal/tui/slash_commands_test.go` | Tests all 13 TUI slash commands, live `/` prefix autocomplete, `ModelModal`, `SettingsModal`, and `/update`. |
| `cli/internal/updater/updater.go` | `Updater`, `ReleaseInfo`, `UpdateResult`, `CheckLatest`, `CheckLatestCached` (24h TTL), `SelfUpdate` (tar.gz/zip extraction, SHA-256 `checksums.txt` check, atomic Windows `.old` swap), `CleanupOldBinary`, `CompareSemVer`. |
| `cli/internal/updater/updater_test.go` | Unit tests for SemVer comparison, release asset matching across OS/arch, SHA-256 verification/mismatch rejection, and atomic binary swap. |
| `cli/internal/version/version.go` | Holds build-time `var Version = "0.3.1"` overridden by GoReleaser `-ldflags` during release builds. |

---

### 5.7 Installer Scripts (`scripts/`) & VHS Demos (`demos/`)

| File | Role & Contents |
| :--- | :--- |
| `scripts/install.sh` | End-user POSIX installer downloading the latest GoReleaser `.tar.gz`, verifying SHA-256 checksum, and installing `bizagent` to `~/.local/bin` (or `/usr/local/bin`). |
| `scripts/script.ps1` | End-user Windows PowerShell installer downloading the latest Windows `.zip` release, verifying SHA-256, installing `bizagent.exe`, and updating user `PATH`. |
| `scripts/install-dev.sh` | Developer POSIX installer building/installing `cli/` and syncing `agent/` with `uv` from a local checkout. |
| `scripts/install-dev.ps1` | Developer Windows PowerShell installer building `bizagent.exe` and preparing the local `uv` Python daemon environment. |
| `demos/01_onboarding.tape` & `01_onboarding.gif` | Charm VHS script and rendered terminal demo showing `bizagent init` BYOK onboarding and OS keyring setup. |
| `demos/02_bank_csv_summary.tape` & `02_bank_csv_summary.gif` | Charm VHS script and rendered demo showing `bizagent tui` summarizing `sample_bank_december.csv` with Polars and live cost telemetry. |
| `demos/03_hitl_and_headless.tape` & `03_hitl_and_headless.gif` | Charm VHS script and rendered demo showing Tier 1/2 HITL approval modals and `bizagent run --headless --json` cron automation. |
| `demos/fixtures/profile.md` | Sample small-business `profile.md` fixture used in VHS recordings and E2E tests. |
| `demos/fixtures/sample_bank_december.csv` | Realistic December small-business bank statement CSV fixture used in demos and CSV extraction tests. |
