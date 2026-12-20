# bizagent — Project Task Plan

Source: `hermes_master_plan_small_business_operations_cli_agent_go_tui_pydanticai_byok.md`
Project: terminal-native Small-Business Operations CLI AI Agent (Go CLI/TUI + Python PydanticAI daemon, BYOK).
Owner: Hermes (plan). Tracks: A = Go CLI & TUI, B = PydanticAI daemon & local tools, C = shared.

Status key: [ ] todo, [~] in progress, [x] done.

---

## Phase 0 — Repo Scaffold & API Contract (shared, first)

[ ] P0.1 Create monorepo root `bizagent/` with docs/, cli/, agent/, skills/
[ ] P0.2 Write `docs/api_contract.md`: shared JSON/SSE schema — stream chunks, tool status events, HITL approval request/response payloads, token usage events
[ ] P0.3 Lock API contract between Track A and Track B (no further changes without both owners)
Acceptance: Both tracks can implement against `docs/api_contract.md` without merge conflicts.

---

## Phase 1 — MVP Loop, BYOK Core & Go TUI

### Track A — Go CLI & TUI

[ ] A1.1 Initialize `cli/go.mod` and install Charm deps: bubbletea, lipgloss, bubbles, glamour, huh, zalando/go-keyring
[ ] A1.2 Scaffold Cobra CLI `cmd/bizagent` with subcommands: `init`, `tui`, `run`, `daemon`
[ ] A1.3 Build SSE / Unix-socket client in `cli/internal/client/` to connect to PydanticAI daemon
[ ] A1.4 Build first-run `Huh?` onboarding wizard: provider selection, BYOK key entry, OS keyring storage, connection test
[ ] A1.5 Build Bubble Tea TUI app: collapsible ASCII banner (<80 cols), scrollable Glamour chat viewport, input box, token/cost status bar
[ ] A1.6 Add `--no-icons` ASCII fallback and AdaptiveColor theming (light/dark terminal)
[ ] A1.7 Wire TUI to daemon: stream tokens, render agent responses as Markdown

### Track B — PydanticAI Daemon & Local Tools

[ ] B1.1 Initialize `agent/pyproject.toml` with uv: pydantic-ai, fastapi, uvicorn, pdfplumber, polars
[ ] B1.2 Implement `agent/bizagent/router.py`: BYOK multi-provider factory (OpenAI, Anthropic, Gemini, Ollama) + tier_fast / tier_reasoning routing
[ ] B1.3 Implement `agent/bizagent/server.py`: FastAPI/Uvicorn local daemon on Unix socket / 127.0.0.1 with SSE streaming endpoint
[ ] B1.4 Implement `agent/bizagent/memory.py`: SQLite state.db — sessions, messages, FTS5 index, approval_queue, audit_log
[ ] B1.5 Implement Tier 0 local tools: CSV extraction (polars), PDF extraction (pdfplumber), SQLite queries
[ ] B1.6 Implement PydanticAI Agent with RunContext deps (BYOK creds, memory handle, profile.md, policy gate)
[ ] B1.7 Phase 1 acceptance: `bizagent init` stores a BYOK key in OS keyring; launch Go TUI; summarize a local bank CSV; streamed Markdown + live token cost in status bar

---

## Phase 2 — MCP SaaS Bus & 3-Tier HITL Gates

### Track A — Go HITL Modals

[ ] A2.1 Build Bubble Tea Tier 1 diff/preview modal (`[y/N/edit]`) that sends approval back to daemon
[ ] A2.2 Build Bubble Tea Tier 2 explicit signoff modal (typed confirmation phrase / PIN)
[ ] A2.3 Wire HITL modals to SSE approval events from daemon

### Track B — PydanticAI MCP & Policy Gate

[ ] B2.1 Implement `agent/bizagent/policy.py`: 3-Tier Permission Engine (Tier 0 auto-allow, Tier 1 confirm-once, Tier 2 explicit signoff)
[ ] B2.2 Implement HITL pause/resume: daemon emits `approval_required` SSE event and waits for Go TUI decision
[ ] B2.3 Implement `agent/bizagent/mcp_bus.py`: PydanticAI MCP client manager (stdio + Streamable HTTP), connect 2–3 core business MCP servers (e.g., Gmail, accounting, CRM)
[ ] B2.4 Enforce `policy.py` before every mutating tool call; pause execution until approval received
[ ] B2.5 Implement `agent/bizagent/audit.py`: append-only audit_log writer + PydanticAI RunUsage cost tracker with daily/monthly spend caps
[ ] B2.6 Implement PII scrubber: regex/Presidio redaction before external LLM calls
[ ] B2.7 Phase 2 acceptance: no Tier 1 or Tier 2 tool executes without Go TUI approval + immutable audit_log entry

---

## Phase 3 — Memory, Skills & Persistent Daemon Mode

### Track A — Go Daemon Lifecycle & Headless Mode

[ ] A3.1 Add `bizagent daemon start/stop/status` management commands
[ ] A3.2 Add `bizagent run --headless` for cron scripts
[ ] A3.3 Ensure daemon survives Go TUI close (long-running reconciliation continues)

### Track B — Memory, Skills & Cost Routing

[ ] B3.1 Implement `profile.md` dynamic prompt injection via `@agent.system_prompt`
[ ] B3.2 Implement on-demand `SKILL.md` retrieval with SQLite FTS5
[ ] B3.3 Implement 70% context compaction (auto-compact at 70% context window)
[ ] B3.4 Automatic `tier_fast` vs `tier_reasoning` BYOK model routing
[ ] B3.5 Phase 3 acceptance: closing Go TUI does not kill active job; PydanticAI loads relevant SKILL.md playbooks; extraction tasks route to tier_fast

---

## Phase 4 — Hardening & Production Ops

[ ] P4.1 Docker sandbox execution for dynamic Python data scripts
[ ] P4.2 Strict daily/monthly BYOK spend cutoffs with TUI warnings before expensive calls
[ ] P4.3 GoReleaser builds for the Go CLI; installer/launcher for the local Python daemon
[ ] P4.4 VHS demo recordings (.tape) for onboarding and key workflows

---

### Execution Notes

- Work in order: Phase 0 → Phase 1 → Phase 2 → Phase 3 → Phase 4.
- Phase 0's `docs/api_contract.md` must be finished before Track A and Track B begin implementation.
- Each task ends with a commit and verification before starting the next.
- If any acceptance criterion cannot be met, flag it as a blocker instead of guessing.