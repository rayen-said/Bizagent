# Project Status & Brief
> Last Updated: 2026-12-20

## Current Phase
- **Active Milestone:** Milestone 3: Phase 2 — MCP SaaS Bus & 3-Tier HITL Gates
- **Health:** On Track (Milestone 2 / Phase 1 100% complete)

## Done
- [x] **Milestone 1 (Phase 0, `P0.1`–`P0.3`):** Root monorepo scaffold, `.workspace/` tracking, and locked `v1.0.0` `docs/api_contract.md`
- [x] **Milestone 2 Track B (`B1.1`–`B1.6`):** Python `uv` PydanticAI daemon (`router.py`, `schemas.py`, `server.py`, SQLite `state.db` `memory.py`, Tier 0 `tools.py`, `deps.py`, `agent_core.py`) — 19/19 `pytest` passing
- [x] **Milestone 2 Track A (`A1.1`–`A1.7`):** Go CLI/TUI (`cli/go.mod`, Cobra subcommands, `config.json` + OS keyring store, Unix-socket/TCP SSE `client/`, `daemon/` launcher, `Huh?` onboarding wizard, `AdaptiveColor` + `--no-icons` `theme/`, Bubble Tea + Glamour `tui/`) — 17/17 `go test` passing
- [x] **Phase 1 Acceptance (`B1.7`):** Verified live end-to-end flow: `bizagent init` stores BYOK key in real Windows OS keyring -> Python FastAPI/Uvicorn daemon runs `polars` CSV extraction on `bank_december.csv` -> Go Bubble Tea TUI renders streamed Glamour Markdown + live token/cost status bar

## In Progress / Next Up
- [ ] **Step 3.1 (B2.1):** Implement 3-Tier Permission Engine (`agent/bizagent/policy.py`)
- [ ] **Step 3.2 (B2.2):** Implement HITL pause/resume workflow emitting `approval_required` SSE events and awaiting Go TUI decisions
- [ ] **Step 3.3–3.5 (A2.1–A2.3):** Build Bubble Tea Tier 1 diff/preview modal (`[y/N/edit]`), Tier 2 phrase/PIN signoff modal, and wire HITL modals to SSE `approval_required` events
- [ ] **Step 3.6–3.9 (B2.3–B2.6):** Implement MCP client bus (`mcp_bus.py`), enforce `policy.py` before every mutating tool, build `audit.py` + `RunUsage` spend caps, and add regex/Presidio PII scrubber

## Blockers & Open Questions
- **Phase 2 MCP Server Selection (`B2.3`):** Needs user preference on which 2–3 core business MCP servers (e.g., Gmail, accounting, CRM, or local mock/reference MCP servers for dev) to wire in `agent/bizagent/mcp_bus.py`.
- **Referenced Master Plan Absent:** `bizagent_task_plan.md` cites `hermes_master_plan_small_business_operations_cli_agent_go_tui_pydanticai_byok.md` as its upstream source, which is not present in the workspace.

## Change Log (Later Changes & Pivots)
| Date | Change | Reason / Impact |
| :--- | :--- | :--- |
| 2026-12-20 | Initial workspace bootstrapped from `bizagent_task_plan.md` | Baseline setup; confirmed workspace contains only `bizagent_task_plan.md` with no existing code or git repository |
| 2026-12-20 | Treat current workspace directory (`.`) as monorepo and git root instead of a nested `bizagent/` folder | User decision; top-level `docs/`, `cli/`, `agent/`, `skills/`, and `.git` live directly at `.` |
| 2026-12-20 | Completed Phase 0 (`P0.1`–`P0.3`) and locked `docs/api_contract.md` v1.0.0 | Defined Unix socket (POSIX) + `127.0.0.1` loopback HTTP/SSE with local bearer token (`~/.bizagent/daemon.json`), decoupled background runs, replayable SSE streams, and Tier 1/2 HITL payloads |
| 2026-12-20 | Completed Phase 1 Track B (`B1.1`–`B1.6`) using `uv 0.14.0` + Python 3.14.9 | Resolved `uv` prerequisite; built and verified full Python PydanticAI daemon + SQLite `state.db` + Tier 0 local tools (19/19 tests passing) |
| 2026-12-20 | Completed Phase 1 Track A (`A1.1`–`A1.7`) and Phase 1 E2E acceptance (`B1.7`) | Built full Go CLI/TUI, verified real OS keyring + live Python daemon + `polars` CSV summary + Glamour Markdown + live cost status bar (17/17 Go tests, 19/19 Python tests) |
