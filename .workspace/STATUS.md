# Project Status & Brief
> Last Updated: 2026-12-20

## Current Phase
- **Active Milestone:** Milestone 2: Phase 1 — MVP Loop, BYOK Core & Go TUI
- **Health:** On Track (Phase 1 Track B `B1.1`–`B1.6` complete; Track A next)

## Done
- [x] Bootstrapped `.workspace/` tracking system and completed Milestone 1 / Phase 0 (`P0.1`–`P0.3`: repo scaffold + locked `v1.0.0` `docs/api_contract.md`)
- [x] **Step 2.7 (B1.1):** Initialized `agent/pyproject.toml` and `uv.lock` (`pydantic-ai` 2.83, `fastapi`, `uvicorn`, `pdfplumber`, `polars`, `pytest`)
- [x] **Step 2.8 (B1.2):** Implemented BYOK multi-provider router, tier selection, and cost estimator (`agent/bizagent/router.py`)
- [x] **Step 2.9 (B1.3):** Implemented FastAPI/Uvicorn local daemon, `daemon.json` auth, and replayable SSE server (`agent/bizagent/schemas.py`, `agent/bizagent/server.py`)
- [x] **Step 2.10 (B1.4):** Implemented SQLite `state.db` with WAL, FTS5 indexes, `approval_queue`, and append-only `audit_log` (`agent/bizagent/memory.py`)
- [x] **Step 2.11 (B1.5):** Implemented Tier 0 read-only local tools for CSV (`polars`), PDF (`pdfplumber`), and SQLite (`agent/bizagent/tools.py`)
- [x] **Step 2.12 (B1.6):** Wired PydanticAI `Agent` with `RunContext[AgentDeps]`, `profile.md` injection, `PolicyGate`, and streaming SSE runs (`agent/bizagent/deps.py`, `agent/bizagent/agent_core.py`) — 19/19 `pytest` tests passing

## In Progress / Next Up
- [ ] **Step 2.1 (A1.1):** Initialize `cli/go.mod` and install Charm + keyring dependencies (`bubbletea`, `lipgloss`, `bubbles`, `glamour`, `huh`, `zalando/go-keyring`)
- [ ] **Step 2.2 (A1.2):** Scaffold Cobra CLI `cli/cmd/bizagent/` (`init`, `tui`, `run`, `daemon`)
- [ ] **Step 2.3 (A1.3):** Build SSE / Unix-socket (`127.0.0.1`) client in `cli/internal/client/`
- [ ] **Step 2.4–2.6 (A1.4–A1.6):** Build `Huh?` onboarding wizard, Bubble Tea TUI, `--no-icons`, and `AdaptiveColor` theming
- [ ] **Step 2.13 (A1.7 & B1.7):** Wire Go TUI to Python daemon and run Phase 1 end-to-end acceptance (BYOK keyring init + bank CSV summary + live token cost bar)

## Blockers & Open Questions
- **Referenced Master Plan Absent:** `bizagent_task_plan.md` cites `hermes_master_plan_small_business_operations_cli_agent_go_tui_pydanticai_byok.md` as its upstream source, which is not present in the workspace.
- **Phase 2 MCP Server Selection:** `B2.3` specifies connecting "2–3 core business MCP servers (e.g., Gmail, accounting, CRM)" without naming exact packages/endpoints yet.

## Change Log (Later Changes & Pivots)
| Date | Change | Reason / Impact |
| :--- | :--- | :--- |
| 2026-12-20 | Initial workspace bootstrapped from `bizagent_task_plan.md` | Baseline setup; confirmed workspace contains only `bizagent_task_plan.md` with no existing code or git repository |
| 2026-12-20 | Treat current workspace directory (`.`) as monorepo and git root instead of a nested `bizagent/` folder | User decision; top-level `docs/`, `cli/`, `agent/`, `skills/`, and `.git` live directly at `.` |
| 2026-12-20 | Completed Phase 0 (`P0.1`–`P0.3`) and locked `docs/api_contract.md` v1.0.0 | Defined Unix socket (POSIX) + `127.0.0.1` loopback HTTP/SSE with local bearer token (`~/.bizagent/daemon.json`), decoupled background runs, replayable SSE streams, and Tier 1/2 HITL payloads |
| 2026-12-20 | Completed Phase 1 Track B (`B1.1`–`B1.6`) using `uv 0.14.0` + Python 3.14.9 | Resolved `uv` prerequisite; built and verified full Python PydanticAI daemon + SQLite `state.db` + Tier 0 local tools (19/19 tests passing) |
