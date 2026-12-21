# bizagent Local Daemon API Contract

> **Schema Version:** `1.0` (`v1.0.0`)
> **Status:** `LOCKED (v1.0.0 — 2026-12-20)` (Phase 0 — `P0.3`)
> **API Base Prefix:** `/v1`
> **Owners:** Track A (Go CLI & TUI) and Track B (Python PydanticAI Daemon)

---

## 1. Purpose & Scope

This document defines the canonical HTTP/JSON and Server-Sent Events (SSE) contract between:
- **Track A (`cli/`):** Go Cobra CLI and Bubble Tea TUI client.
- **Track B (`agent/`):** Local Python FastAPI/Uvicorn + PydanticAI daemon.

All timestamps use RFC 3339 UTC (`YYYY-MM-DDTHH:MM:SSZ`). All monetary amounts use USD floating-point numbers (`*_usd`). All identifier strings use prefixed opaque IDs (`ses_`, `run_`, `tc_`, `apr_`, `aud_`).

---

## 2. Transport, Discovery & Local Authentication

### 2.1 Transport Defaults
| Platform | Default Transport | Default Endpoint |
| :--- | :--- | :--- |
| Linux / macOS | Unix Domain Socket (`unix`) | `~/.bizagent/run/daemon.sock` (`0600`) |
| Windows (and explicit fallback) | Loopback TCP (`tcp`) | `http://127.0.0.1:8765` |

- The Go client (`cli/internal/client/`) MUST support both Unix domain socket HTTP transport and loopback TCP HTTP transport.
- The Python daemon (`agent/bizagent/server.py`) MUST bind only to the local Unix socket or `127.0.0.1` (never `0.0.0.0`).
- CORS middleware MUST remain disabled so browser origins cannot probe local loopback endpoints.

### 2.2 Daemon Discovery Descriptor (`~/.bizagent/daemon.json`)
On startup, the daemon writes `~/.bizagent/daemon.json` (`0600` on POSIX, current-user profile directory on Windows) and removes it on clean shutdown:

```json
{
  "version": "1.0",
  "pid": 12345,
  "transport": "tcp",
  "endpoint": "http://127.0.0.1:8765",
  "auth_token": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
  "started_at": "2026-12-20T02:00:00Z"
}
```

### 2.3 Local Authentication
- Every `/v1/*` request MUST include:
  ```http
  Authorization: Bearer <auth_token>
  ```
- `<auth_token>` is a cryptographically random 32-byte hex string generated per daemon boot and stored only in `~/.bizagent/daemon.json`.
- Missing or invalid tokens return `401 Unauthorized` with error code `UNAUTHORIZED`.

---

## 3. REST Endpoints

### 3.1 Health & Daemon Status
`GET /v1/health`

Returns daemon liveness, active run count, configured models, and live BYOK spend telemetry.

**Response (`200 OK`):**
```json
{
  "status": "ok",
  "schema_version": "1.0",
  "pid": 12345,
  "uptime_sec": 342,
  "active_runs": 1,
  "provider_configured": true,
  "provider": "openai",
  "models": {
    "tier_fast": "gpt-4o-mini",
    "tier_reasoning": "gpt-4o"
  },
  "spend": {
    "daily_spend_usd": 0.42,
    "daily_cap_usd": 5.0,
    "monthly_spend_usd": 8.15,
    "monthly_cap_usd": 50.0
  },
  "db_ok": true
}
```

---

### 3.2 Graceful Daemon Shutdown
`POST /v1/daemon/shutdown`

Used by `bizagent daemon stop`. Refuses shutdown when runs are active unless `force` is `true`.

**Request:**
```json
{
  "force": false
}
```

**Response (`200 OK`):**
```json
{
  "status": "shutting_down"
}
```
If `active_runs > 0` and `force == false`, returns `409 Conflict` with error code `DAEMON_BUSY`.

---

### 3.3 Provider Connection Test (Onboarding)
`POST /v1/providers/test`

Used by the `Huh?` onboarding wizard (`bizagent init`) to verify BYOK credentials before or after saving them in the OS keyring. Credentials in this request are never persisted.

**Request:**
```json
{
  "provider_id": "groq",
  "provider": "groq",
  "adapter": "openai_compatible",
  "api_key": "gsk_...",
  "base_url": "https://api.groq.com/openai/v1",
  "model": "llama-3.1-8b-instant"
}
```
- `provider_id` (or legacy `provider`): any provider ID from `models.dev`, `ollama`, or `custom` (e.g., `"openai"`, `"anthropic"`, `"google"`, `"openrouter"`, `"groq"`, `"deepseek"`, `"ollama"`, `"custom"`)
- `adapter`: `"openai_compatible" | "anthropic" | "google"` (inferred automatically if omitted)
- `api_key`: string or `null` (optional for `ollama` or `localhost`/`127.0.0.1` endpoints)
- `base_url`: explicit provider base URL (required for custom OpenAI-compatible endpoints)

**Response (`200 OK`):**
```json
{
  "ok": true,
  "provider_id": "groq",
  "provider": "groq",
  "adapter": "openai_compatible",
  "model": "llama-3.1-8b-instant",
  "latency_ms": 180,
  "error": null
}
```

---

### 3.4 In-Memory BYOK Credential Sync
`POST /v1/config/credentials`

Transfers BYOK credentials retrieved by the Go CLI from the OS keyring (`zalando/go-keyring`) into the daemon's **in-memory** runtime state. The daemon MUST NOT write `api_key` to `state.db`, logs, or any file on disk. Keeping credentials in daemon memory allows background runs to continue after the Go TUI closes and enables zero-restart provider switching via `/connect`.

**Request:**
```json
{
  "provider_id": "groq",
  "provider": "groq",
  "adapter": "openai_compatible",
  "base_url": "https://api.groq.com/openai/v1",
  "api_key": "gsk_...",
  "tier_fast_model": "llama-3.1-8b-instant",
  "tier_reasoning_model": "llama-3.3-70b-versatile",
  "daily_cap_usd": 5.0,
  "monthly_cap_usd": 50.0
}
```

**Response (`200 OK`):**
```json
{
  "configured": true,
  "provider": "openai",
  "tier_fast_model": "gpt-4o-mini",
  "tier_reasoning_model": "gpt-4o"
}
```

---

### 3.5 Sessions
Persisted in SQLite `state.db` (`sessions` and `messages` tables).

- **`POST /v1/sessions`** — Create a new session.
  - Request: `{ "title": "December Bank Reconciliation" }` (`title` optional).
  - Response (`201 Created`):
    ```json
    {
      "session_id": "ses_01JFM2A8W9Q0R2T4V6X8Z0A1B2",
      "title": "December Bank Reconciliation",
      "created_at": "2026-12-20T02:05:00Z",
      "updated_at": "2026-12-20T02:05:00Z",
      "total_cost_usd": 0.0
    }
    ```
- **`GET /v1/sessions`** — List sessions ordered by `updated_at DESC`.
  - Response (`200 OK`): `{ "sessions": [ { "session_id": "...", "title": "...", "created_at": "...", "updated_at": "...", "total_cost_usd": 0.012 } ] }`
- **`GET /v1/sessions/{session_id}`** — Fetch session metadata, message history, and any active `run_id`.
  - Response (`200 OK`):
    ```json
    {
      "session_id": "ses_01JFM2A8W9Q0R2T4V6X8Z0A1B2",
      "title": "December Bank Reconciliation",
      "created_at": "2026-12-20T02:05:00Z",
      "updated_at": "2026-12-20T02:06:15Z",
      "total_cost_usd": 0.00412,
      "active_run_id": null,
      "messages": [
        {
          "id": "msg_01JFM2B...",
          "role": "user",
          "content": "Summarize ./bank_december.csv",
          "created_at": "2026-12-20T02:05:10Z"
        }
      ]
    }
    ```

---

### 3.6 Decoupled Background Runs
`POST /v1/sessions/{session_id}/runs`

Starts an asynchronous PydanticAI agent run inside the daemon. Run execution is decoupled from client SSE connections so closing the Go TUI does not terminate active jobs, and `--headless` mode uses the exact same endpoint.

**Request:**
```json
{
  "prompt": "Summarize ./bank_december.csv and highlight recurring vendor charges.",
  "attachments": ["./bank_december.csv"],
  "headless": false,
  "tier_preference": "auto"
}
```
- `attachments`: optional list of local file paths.
- `headless`: boolean (`true` for `bizagent run --headless`; in headless mode, Tier 1/2 mutating tools fail/deny automatically unless pre-authorized by policy).
- `tier_preference`: `"auto" | "tier_fast" | "tier_reasoning"`.

**Response (`202 Accepted`):**
```json
{
  "run_id": "run_01JFM2C3D4E5F6G7H8J9K0L1M2",
  "session_id": "ses_01JFM2A8W9Q0R2T4V6X8Z0A1B2",
  "status": "running",
  "events_url": "/v1/runs/run_01JFM2C3D4E5F6G7H8J9K0L1M2/events"
}
```

---

### 3.7 Run Event Stream (SSE)
`GET /v1/runs/{run_id}/events?after_seq=0`

- Response header: `Content-Type: text/event-stream; charset=utf-8`, `Cache-Control: no-cache`, `Connection: keep-alive`.
- Supports resumption via query parameter `after_seq` or HTTP header `Last-Event-ID` (`after_seq` takes precedence if both are sent).
- Replays all buffered events for `run_id` with `seq > after_seq`, then streams live events until a terminal event (`run_completed`, `run_failed`, or `run_cancelled`) is emitted.
- Disconnecting the HTTP client MUST NOT cancel the underlying run.

---

### 3.8 Cancel Active Run
`POST /v1/runs/{run_id}/cancel`

Explicitly requests cancellation of an in-flight run (e.g., user presses `Esc`/`Ctrl+C` in TUI).

**Response (`200 OK`):**
```json
{
  "run_id": "run_01JFM2C3D4E5F6G7H8J9K0L1M2",
  "status": "cancelling"
}
```

---

### 3.9 HITL Approval Response
`POST /v1/approvals/{approval_id}`

Submits a user's Tier 1 (`[y/N/edit]`) or Tier 2 (typed phrase / PIN signoff) decision to resume a paused tool call. The daemon records an immutable `audit_log` entry before resuming or aborting the tool call.

**Request:**
```json
{
  "run_id": "run_01JFM2C3D4E5F6G7H8J9K0L1M2",
  "decision": "approve",
  "edited_arguments": null,
  "signoff": {
    "mode": "phrase",
    "value": "CONFIRM WIRE TRANSFER"
  },
  "reason": "Verified invoice #1042 against bank statement"
}
```
- `decision`: `"approve" | "edit" | "deny"`
- `edited_arguments`: JSON object required when `decision == "edit"`, otherwise `null`.
- `signoff`: required when tool `tier == 2` and `decision != "deny"`; `mode` is `"phrase" | "pin"`, `value` is the user's typed phrase or PIN.

**Response (`200 OK`):**
```json
{
  "approval_id": "apr_01JFM2D5E6F7G8H9J0K1L2M3N4",
  "status": "approved",
  "audit_log_id": "aud_01JFM2E7F8G9H0J1K2L3M4N5P6",
  "resumed": true
}
```
- `status`: `"approved" | "edited" | "denied"`
- Error cases:
  - `403 Forbidden` (`APPROVAL_SIGNOFF_INVALID`) if Tier 2 phrase/PIN verification fails (run stays paused so the user can retry or deny).
  - `404 Not Found` (`APPROVAL_NOT_FOUND`) if `approval_id` does not exist.
  - `409 Conflict` (`APPROVAL_ALREADY_RESOLVED`) if already resolved.
  - `410 Gone` (`APPROVAL_EXPIRED`) if the approval request expired.

---

## 4. SSE Wire Format & Shared Event Schema

### 4.1 Wire Framing
Each SSE frame uses standard `id`, `event`, and single-line JSON `data` fields terminated by a blank line (`\n\n`):

```text
id: 12
event: text_delta
data: {"schema_version":"1.0","seq":12,"timestamp":"2026-12-20T02:10:01Z","session_id":"ses_01J...","run_id":"run_01J...","type":"text_delta","payload":{"delta":"### Summary\n","role":"assistant"}}

```

### 4.2 Shared Event Envelope
Every SSE `data` payload conforms to this envelope:

```json
{
  "schema_version": "1.0",
  "seq": 12,
  "timestamp": "2026-12-20T02:10:01Z",
  "session_id": "ses_01J...",
  "run_id": "run_01J...",
  "type": "<event_type>",
  "payload": {}
}
```
- `seq`: strictly increasing positive integer scoped to `run_id`, matching the SSE `id:` field.
- `type`: MUST equal the SSE `event:` field.

---

### 4.3 Event Types & Payload Schemas

#### A. Run Lifecycle Events

**`run_started`**
```json
{
  "provider": "openai",
  "model": "gpt-4o-mini",
  "tier": "tier_fast"
}
```

**`run_completed`** *(terminal)*
```json
{
  "status": "completed",
  "final_text": "### Bank Statement Summary\n...",
  "usage_summary": {
    "input_tokens": 1420,
    "output_tokens": 285,
    "total_tokens": 1705,
    "run_cost_usd": 0.00038
  }
}
```

**`run_failed`** *(terminal)*
```json
{
  "code": "SPEND_CAP_EXCEEDED",
  "message": "Daily BYOK spend cap ($5.00) reached.",
  "recoverable": false
}
```

**`run_cancelled`** *(terminal)*
```json
{
  "reason": "user_cancelled"
}
```

---

#### B. Stream Chunk Events

**`text_delta`** — Assistant Markdown token chunk for live Glamour viewport rendering.
```json
{
  "delta": "| Vendor | Total |\n",
  "role": "assistant"
}
```

**`thinking_delta`** — Optional reasoning chunk emitted when a `tier_reasoning` model produces thinking output.
```json
{
  "delta": "Comparing invoice dates against bank posting dates..."
}
```

---

#### C. Tool Status Events

**`tool_status`** — Lifecycle updates for local tools, MCP SaaS tools, skill lookups, and sandbox scripts.
```json
{
  "tool_call_id": "tc_01JFM2F...",
  "tool_name": "csv_extract",
  "source": "local",
  "mcp_server": null,
  "tier": 0,
  "status": "running",
  "summary": "Reading bank_december.csv (1,240 rows)",
  "duration_ms": null,
  "error": null
}
```
- `source`: `"local" | "mcp" | "skill" | "sandbox"`
- `tier`: `0 | 1 | 2` (0 = auto-allow, 1 = confirm-once, 2 = explicit signoff)
- `status`: `"pending" | "awaiting_approval" | "running" | "succeeded" | "denied" | "failed"`
- `duration_ms`: integer milliseconds populated on terminal tool states (`succeeded`, `failed`), otherwise `null`.

---

#### D. HITL Approval Events

**`approval_required`** — Emitted when `policy.py` pauses execution before a Tier 1 or Tier 2 mutating tool call.
```json
{
  "approval_id": "apr_01JFM2D5E6F7G8H9J0K1L2M3N4",
  "tool_call_id": "tc_01JFM2F...",
  "tool_name": "gmail.send_email",
  "mcp_server": "gmail",
  "tier": 1,
  "title": "Send invoice reminder email",
  "risk_reason": "External email mutation (Tier 1)",
  "arguments": {
    "to": "billing@acme.example",
    "subject": "Reminder: Invoice #1042",
    "body": "Hello, Invoice #1042 is due on Friday."
  },
  "preview": {
    "format": "diff",
    "content": "+ To: billing@acme.example\n+ Subject: Reminder: Invoice #1042\n+ Body: Hello, Invoice #1042 is due on Friday.",
    "editable_fields": ["subject", "body"]
  },
  "tier2_challenge": null,
  "estimated_cost_usd": 0.0012,
  "expires_at": "2026-12-20T02:25:00Z"
}
```
For **Tier 2** actions (`tier: 2`), `tier2_challenge` is populated:
```json
{
  "mode": "phrase",
  "expected_phrase": "CONFIRM WIRE TRANSFER"
}
```
- `tier2_challenge.mode`: `"phrase" | "pin"` (`expected_phrase` is non-null when `mode == "phrase"`, and `null` when `mode == "pin"` since the PIN is validated server-side).
- `preview.format`: `"diff" | "markdown" | "json" | "table"`.

**`approval_resolved`** — Emitted once the daemon records the HITL decision in `audit_log` and transitions the tool call.
```json
{
  "approval_id": "apr_01JFM2D5E6F7G8H9J0K1L2M3N4",
  "tool_call_id": "tc_01JFM2F...",
  "status": "approved",
  "audit_log_id": "aud_01JFM2E7F8G9H0J1K2L3M4N5P6"
}
```

---

#### E. Token Usage, Spend & Context Events

**`token_usage`** — Emitted after each model call to drive the Go TUI live token/cost status bar.
```json
{
  "provider": "openai",
  "model": "gpt-4o-mini",
  "tier": "tier_fast",
  "input_tokens": 1420,
  "output_tokens": 285,
  "cached_input_tokens": 0,
  "total_tokens": 1705,
  "call_cost_usd": 0.00038,
  "run_cost_usd": 0.00038,
  "session_cost_usd": 0.00412,
  "daily_spend_usd": 0.142,
  "daily_cap_usd": 5.0,
  "monthly_spend_usd": 3.85,
  "monthly_cap_usd": 50.0,
  "context_used_tokens": 14200,
  "context_window_tokens": 128000,
  "context_utilization_pct": 11.09
}
```

**`spend_warning`** — Emitted before expensive calls or when daily/monthly BYOK spend caps approach or block execution.
```json
{
  "severity": "warning",
  "period": "daily",
  "estimated_call_cost_usd": 0.18,
  "current_spend_usd": 4.9,
  "cap_usd": 5.0,
  "message": "Daily BYOK spend is at 98% ($4.90 / $5.00)."
}
```
- `severity`: `"warning" | "cutoff_blocked"`
- `period`: `"call" | "daily" | "monthly"`

**`context_compacted`** — Emitted when automatic 70% context compaction runs.
```json
{
  "before_tokens": 92000,
  "after_tokens": 24500,
  "context_window_tokens": 128000,
  "trigger_pct": 71.88
}
```

**`heartbeat`** — Keepalive emitted every 15 seconds while a stream is open with no other events.
```json
{
  "status": "alive"
}
```

---

## 5. Standard Error Envelope & Codes

All non-2xx REST responses MUST return `Content-Type: application/json` with this shape:

```json
{
  "error": {
    "code": "SPEND_CAP_EXCEEDED",
    "message": "Daily BYOK spend cap ($5.00) reached.",
    "details": {
      "daily_spend_usd": 5.0,
      "daily_cap_usd": 5.0
    }
  }
}
```

| HTTP Status | Error Code | Meaning |
| :--- | :--- | :--- |
| `400` | `INVALID_REQUEST` | Malformed JSON or failed request validation |
| `401` | `UNAUTHORIZED` | Missing or invalid local bearer token |
| `403` | `APPROVAL_SIGNOFF_INVALID` | Tier 2 confirmation phrase or PIN failed verification |
| `404` | `SESSION_NOT_FOUND` | Requested `session_id` does not exist |
| `404` | `RUN_NOT_FOUND` | Requested `run_id` does not exist |
| `404` | `APPROVAL_NOT_FOUND` | Requested `approval_id` does not exist |
| `409` | `APPROVAL_ALREADY_RESOLVED` | HITL decision was already submitted |
| `409` | `DAEMON_BUSY` | Shutdown requested while active runs exist (`force=false`) |
| `410` | `APPROVAL_EXPIRED` | HITL approval request timed out before response |
| `422` | `PROVIDER_NOT_CONFIGURED` | No BYOK credentials loaded into daemon memory |
| `422` | `PROVIDER_AUTH_FAILED` | Upstream LLM provider rejected credentials |
| `429` | `SPEND_CAP_EXCEEDED` | Daily or monthly BYOK spend cutoff blocked execution |
| `500` | `INTERNAL_ERROR` | Unhandled daemon error |

---

## 6. Compatibility, Contract Lock & Change Control

- **Contract Lock (`P0.3`):** Locked as `v1.0.0` on `2026-12-20`. No breaking or structural changes are permitted without coordinated Track A and Track B owner approval and a schema version bump.
- **Additive Evolution Only within `1.0`:** Clients MUST ignore unknown JSON fields and unknown SSE event types.
- **Breaking Changes:** Renaming/removing fields, altering enum meanings, or changing endpoint paths requires a schema version bump (`2.0`) and explicit sign-off from both Track A and Track B owners.

| Track | Scope | Contract Version | Lock Status | Date |
| :--- | :--- | :--- | :--- | :--- |
| Track A | Go CLI & Bubble Tea TUI (`cli/`) | `v1.0.0` | Locked | 2026-12-20 |
| Track B | Python PydanticAI Daemon (`agent/`) | `v1.0.0` | Locked | 2026-12-20 |
