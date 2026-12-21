# Milestones & Execution Plan

> **Execution Rules:** Work strictly in milestone order (`Milestone 1 → Milestone 5`). Complete Milestone 1 (`docs/api_contract.md`) before starting Track A or Track B tasks. End each step with verification and a commit; flag unmet acceptance criteria as blockers rather than guessing.

## Milestone 1: Phase 0 — Repo Scaffold & API Contract (Shared / Track C)
**Goal:** Establish the monorepo layout at the workspace root (`.`) and lock the JSON/SSE API contract between the Go CLI/TUI and Python PydanticAI daemon.
**Acceptance Criteria:** Both Track A and Track B can implement against `docs/api_contract.md` without merge conflicts.

1. [x] **Step 1.1 (P0.1):** Initialize git repository at the workspace root and create `docs/`, `cli/`, `agent/`, and `skills/` directories (`.` / `docs/`, `cli/`, `agent/`, `skills/`)
2. [x] **Step 1.2 (P0.2):** Write shared JSON/SSE schema covering stream chunks, tool status events, HITL approval request/response payloads, and token usage events (`docs/api_contract.md`)
3. [x] **Step 1.3 (P0.3):** Review and lock the API contract between Track A and Track B so no further changes occur without both owners (`docs/api_contract.md`)

## Milestone 2: Phase 1 — MVP Loop, BYOK Core & Go TUI
**Goal:** Deliver an end-to-end local MVP connecting the Go onboarding/chat TUI to the BYOK PydanticAI daemon with Tier 0 local data tools.
**Acceptance Criteria:** Depends on Milestone 1. `bizagent init` stores a BYOK key in the OS keyring; launching the Go TUI and summarizing a local bank CSV streams Markdown responses and displays live token cost in the status bar (`B1.7`).

1. [x] **Step 2.1 (A1.1):** Initialize Go module and install Charm & keyring dependencies: `bubbletea`, `lipgloss`, `bubbles`, `glamour`, `huh`, `zalando/go-keyring` (`cli/go.mod`)
2. [x] **Step 2.2 (A1.2):** Scaffold Cobra CLI entrypoint with `init`, `tui`, `run`, and `daemon` subcommands (`cli/cmd/bizagent/`)
3. [x] **Step 2.3 (A1.3):** Build SSE / Unix-socket (`127.0.0.1`) client to connect to the PydanticAI daemon per the Phase 0 contract (`cli/internal/client/`)
4. [x] **Step 2.4 (A1.4):** Build first-run `Huh?` onboarding wizard for provider selection, BYOK key entry, OS keyring storage, and connection test (`cli/`)
5. [x] **Step 2.5 (A1.5):** Build Bubble Tea TUI app featuring collapsible ASCII banner (`<80` cols), scrollable Glamour chat viewport, input box, and token/cost status bar (`cli/`)
6. [x] **Step 2.6 (A1.6):** Add `--no-icons` ASCII fallback and light/dark terminal `AdaptiveColor` theming (`cli/`)
7. [x] **Step 2.7 (B1.1):** Initialize Python `uv` project with `pydantic-ai`, `fastapi`, `uvicorn`, `pdfplumber`, and `polars` (`agent/pyproject.toml`)
8. [x] **Step 2.8 (B1.2):** Implement BYOK multi-provider factory (OpenAI, Anthropic, Gemini, Ollama) with `tier_fast` / `tier_reasoning` routing (`agent/bizagent/router.py`)
9. [x] **Step 2.9 (B1.3):** Implement FastAPI/Uvicorn local daemon on Unix socket / `127.0.0.1` with SSE streaming endpoint (`agent/bizagent/server.py`)
10. [x] **Step 2.10 (B1.4):** Implement SQLite `state.db` persistence covering `sessions`, `messages`, FTS5 index, `approval_queue`, and `audit_log` (`agent/bizagent/memory.py`)
11. [x] **Step 2.11 (B1.5):** Implement Tier 0 read-only local tools for CSV extraction (`polars`), PDF extraction (`pdfplumber`), and SQLite queries (`agent/bizagent/`)
12. [x] **Step 2.12 (B1.6):** Implement PydanticAI Agent wired with `RunContext` dependencies: BYOK creds, memory handle, `profile.md`, and policy gate (`agent/bizagent/`)
13. [x] **Step 2.13 (A1.7 & B1.7):** Wire Go TUI to daemon for token streaming and Markdown rendering, and run Phase 1 end-to-end acceptance verification (`cli/`, `agent/`)

## Milestone 3: Phase 2 — MCP SaaS Bus & 3-Tier HITL Gates
**Goal:** Add external MCP business tool integrations protected by a 3-Tier HITL permission engine, PII redaction, spend tracking, and immutable auditing.
**Acceptance Criteria:** Depends on Milestone 2. No Tier 1 or Tier 2 tool executes without explicit Go TUI approval and an immutable `audit_log` entry (`B2.7`).

1. [x] **Step 3.1 (B2.1):** Implement 3-Tier Permission Engine: Tier 0 auto-allow, Tier 1 confirm-once, Tier 2 explicit signoff (`agent/bizagent/policy.py`)
2. [x] **Step 3.2 (B2.2):** Implement HITL pause/resume workflow emitting `approval_required` SSE events and awaiting Go TUI decisions (`agent/bizagent/server.py`, `agent/bizagent/policy.py`)
3. [x] **Step 3.3 (A2.1):** Build Bubble Tea Tier 1 diff/preview modal (`[y/N/edit]`) sending approval responses back to the daemon (`cli/`)
4. [x] **Step 3.4 (A2.2):** Build Bubble Tea Tier 2 explicit signoff modal requiring a typed confirmation phrase or PIN (`cli/`)
5. [x] **Step 3.5 (A2.3):** Wire Go TUI HITL modals to incoming SSE approval events from the daemon (`cli/`)
6. [x] **Step 3.6 (B2.3):** Implement PydanticAI MCP client manager (stdio + Streamable HTTP) and connect 2–3 core business MCP servers (`agent/bizagent/mcp_bus.py`)
7. [x] **Step 3.7 (B2.4):** Enforce `policy.py` gate before every mutating tool call, pausing execution until approval is received (`agent/bizagent/policy.py`, `agent/bizagent/mcp_bus.py`)
8. [x] **Step 3.8 (B2.5):** Implement append-only `audit_log` writer and PydanticAI `RunUsage` cost tracker with daily/monthly spend caps (`agent/bizagent/audit.py`)
9. [x] **Step 3.9 (B2.6):** Implement regex/Presidio PII scrubber to redact sensitive fields before external LLM calls (`agent/bizagent/`)
10. [x] **Step 3.10 (B2.7):** Verify Phase 2 acceptance across Tier 1 and Tier 2 tool invocations and `audit_log` persistence (`cli/`, `agent/`)

## Milestone 4: Phase 3 — Memory, Skills & Persistent Daemon Mode
**Goal:** Decouple daemon lifecycle from TUI sessions, support headless cron execution, and enable dynamic `profile.md`, FTS5 `SKILL.md` playbooks, context compaction, and automatic tier routing.
**Acceptance Criteria:** Depends on Milestone 3. Closing the Go TUI does not terminate active jobs; PydanticAI dynamically loads relevant `SKILL.md` playbooks; extraction tasks automatically route to `tier_fast` (`B3.5`).

1. [x] **Step 4.1 (A3.1):** Implement `bizagent daemon start/stop/status` lifecycle management subcommands (`cli/cmd/bizagent/`)
2. [x] **Step 4.2 (A3.2):** Implement `bizagent run --headless` mode for non-interactive/cron scripts (`cli/cmd/bizagent/`)
3. [x] **Step 4.3 (A3.3):** Decouple daemon process lifecycle so background reconciliation jobs survive Go TUI exit (`cli/`, `agent/`)
4. [x] **Step 4.4 (B3.1):** Implement dynamic `profile.md` injection via `@agent.system_prompt` (`agent/bizagent/`)
5. [x] **Step 4.5 (B3.2):** Implement on-demand `SKILL.md` playbook retrieval backed by SQLite FTS5 (`agent/bizagent/memory.py`, `skills/`)
6. [x] **Step 4.6 (B3.3):** Implement automatic context compaction triggered at 70% of the model context window (`agent/bizagent/`)
7. [x] **Step 4.7 (B3.4):** Implement automatic `tier_fast` vs `tier_reasoning` BYOK model selection by task type (`agent/bizagent/router.py`)
8. [x] **Step 4.8 (B3.5):** Run Phase 3 acceptance verification for daemon persistence, FTS5 skill loading, and `tier_fast` routing (`cli/`, `agent/`, `skills/`)

## Milestone 5: Phase 4 — Hardening & Production Ops
**Goal:** Harden script execution and spend enforcement, package distributable Go/Python artifacts, and record onboarding/workflow demos.
**Acceptance Criteria:** Depends on Milestone 4. Dynamic Python scripts execute inside Docker isolation, strict spend cutoffs warn and block over-budget calls, release builds succeed via GoReleaser/installer, and VHS `.tape` demos render cleanly.

1. [x] **Step 5.1 (P4.1):** Implement Docker sandbox execution for dynamic Python data scripts (`agent/bizagent/`)
2. [x] **Step 5.2 (P4.2):** Enforce strict daily/monthly BYOK spend cutoffs with pre-call TUI warnings before expensive requests (`agent/bizagent/audit.py`, `cli/`)
3. [x] **Step 5.3 (P4.3):** Configure GoReleaser builds for the Go CLI and an installer/launcher for the local Python daemon (`.`)
4. [x] **Step 5.4 (P4.4):** Record VHS demo scripts (`.tape`) covering onboarding and core small-business workflows (`.`)

## Milestone 6: Universal BYOK Provider Support & Live Model Discovery
**Goal:** Replace the 4-provider hardcoded enum with a universal `models.dev` registry, live `/models` discovery, `active_provider` + `providers` config/keyring schema, TUI `/connect` hot-switcher, and PydanticAI `OpenAICompatibleProvider` runtime (`agy_implementation_spec_universal_byok_provider_support.md`).
**Acceptance Criteria:** Go unit tests mock `models.dev` caching/offline fallback and `/models` discovery (`200`, `401`, `404`); Python tests verify `build_model` (`AnthropicModel`, `GoogleModel`, `OpenAIChatModel` + `OpenAICompatibleProvider`) and in-memory `POST /v1/config/credentials`; `go test -v -count=1 ./...` and `uv run pytest -v` pass; end-to-end smoke test configures a non-hardcoded provider (`groq` / `openrouter`) and streams a TUI response.

1. [x] **Step 6.1:** Update Python PydanticAI daemon (`router.py`, `schemas.py`, `server.py`, `agent_core.py`, `audit.py`) with universal `build_model` (`OpenAICompatibleProvider`) and dynamic `POST /v1/config/credentials` (`agent/`)
2. [x] **Step 6.2:** Migrate Go `config.json` to `active_provider` + `providers` map and OS keyring accounts to `provider:<provider_id>` (`cli/internal/config/`)
3. [x] **Step 6.3:** Implement `cli/internal/providers` (`registry.go` `models.dev` 24h cache + offline fallback, `discover.go` live `/models` discovery across OpenAI-compatible/Anthropic/Google) (`cli/internal/providers/`)
4. [x] **Step 6.4:** Upgrade `bizagent init` wizard (`cli/internal/tui/init.go`, `cli/internal/onboard/`) with live discovery spinner and add TUI `/connect` provider/model hot-switcher (`cli/internal/tui/connect_modal.go`, `cli/internal/tui/model.go`)
5. [x] **Step 6.5:** Verify full Go & Python test suites, run universal provider CLI/TUI smoke test, and finalize `.workspace/` sync (`cli/`, `agent/`, `docs/api_contract.md`)

## Milestone 7: Internal TUI/CLI Commands & Automatic Self-Updater
**Goal:** Add rich internal TUI slash commands (`/help`, `/model`, `/tier`, `/usage`, `/settings`, `/status`, `/new`, `/sessions`, `/clear`, `/update`, `/quit`), matching Cobra CLI subcommands (`update`, `--update`, `model`, `usage`, `settings`), and SHA-256-verified GitHub Releases self-updating with 24h background update checks.
**Acceptance Criteria:** `cli/internal/updater` verifies SemVer comparison, SHA-256 checksums, tampered-archive rejection, and atomic binary swap (`.zip` & `.tar.gz`); TUI slash commands and modals hot-swap daemon credentials without restart; `go test -v -count=1 ./...` and `uv run pytest -v` pass.

1. [x] **Step 7.1:** Add persistent `default_tier`, `auto_update`, and `no_icons` config preferences (`cli/internal/config/`)
2. [x] **Step 7.2:** Implement GitHub Releases SHA-256-verified self-updater & 24h cached update check (`cli/internal/updater/`)
3. [x] **Step 7.3:** Implement internal TUI slash commands, live `/` autocomplete, `/model` modal, and `/settings` modal (`cli/internal/tui/`)
4. [x] **Step 7.4:** Add `bizagent update` / `--update`, `bizagent model`, `bizagent usage`, and `bizagent settings` CLI commands, update `README.md`, and verify full test suites (`cli/`, `README.md`)
