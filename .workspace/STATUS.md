# Project Status & Brief
> Last Updated: 2026-12-20

## Current Phase
- **Active Milestone:** Milestone 2: Phase 1 — MVP Loop, BYOK Core & Go TUI
- **Health:** On Track (Track A ready; Track B needs `uv` installed)

## Done
- [x] Bootstrapped `.workspace/` tracking system (`CONTEXT.md`, `STATUS.md`, `MILESTONES.md`) from `bizagent_task_plan.md`
- [x] **Step 1.1 (P0.1):** Initialized git repository on `main` at workspace root (`.`) with `.gitignore` and `docs/`, `cli/`, `agent/`, `skills/` directories
- [x] **Step 1.2 (P0.2):** Authored shared JSON/SSE daemon contract in `docs/api_contract.md`
- [x] **Step 1.3 (P0.3):** Locked `docs/api_contract.md` (`v1.0.0`) between Track A and Track B, completing Milestone 1 (Phase 0)

## In Progress / Next Up
- [ ] **Step 2.1 (A1.1):** Initialize `cli/go.mod` and install Charm & keyring dependencies (`bubbletea`, `lipgloss`, `bubbles`, `glamour`, `huh`, `zalando/go-keyring`)
- [ ] **Step 2.2 (A1.2):** Scaffold Cobra CLI `cli/cmd/bizagent/` with `init`, `tui`, `run`, `daemon` subcommands
- [ ] **Step 2.3 (A1.3):** Build SSE / Unix-socket (`127.0.0.1`) client in `cli/internal/client/`
- [ ] **Step 2.7 (B1.1):** Initialize `agent/pyproject.toml` with `uv` (`pydantic-ai`, `fastapi`, `uvicorn`, `pdfplumber`, `polars`)

## Blockers & Open Questions
- **`uv` Missing from PATH (Track B Prerequisite):** `Step 2.7 (B1.1)` requires `uv` to initialize `agent/pyproject.toml`, but `uv` is not currently installed on `PATH` (Go `1.27.1` and Python `3.14.7` are available).
- **Referenced Master Plan Absent:** `bizagent_task_plan.md` cites `hermes_master_plan_small_business_operations_cli_agent_go_tui_pydanticai_byok.md` as its upstream source, which is not present in the workspace.
- **Phase 2 MCP Server Selection:** `B2.3` specifies connecting "2–3 core business MCP servers (e.g., Gmail, accounting, CRM)" without naming exact packages/endpoints yet.

## Change Log (Later Changes & Pivots)
| Date | Change | Reason / Impact |
| :--- | :--- | :--- |
| 2026-12-20 | Initial workspace bootstrapped from `bizagent_task_plan.md` | Baseline setup; confirmed workspace contains only `bizagent_task_plan.md` with no existing code or git repository |
| 2026-12-20 | Treat current workspace directory (`.`) as monorepo and git root instead of a nested `bizagent/` folder | User decision; top-level `docs/`, `cli/`, `agent/`, `skills/`, and `.git` live directly at `.` |
| 2026-12-20 | Completed Phase 0 (`P0.1`–`P0.3`) and locked `docs/api_contract.md` v1.0.0 | Defined Unix socket (POSIX) + `127.0.0.1` loopback HTTP/SSE with local bearer token (`~/.bizagent/daemon.json`), decoupled background runs, replayable SSE streams, and Tier 1/2 HITL payloads |
