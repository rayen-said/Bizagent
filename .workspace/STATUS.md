# Project Status & Brief
> Last Updated: 2026-12-20

## Current Phase
- **Active Milestone:** Milestone 5: Phase 4 — Hardening & Production Ops
- **Health:** On Track (Milestone 4 / Phase 3 100% complete)

## Done
- [x] **Milestone 1 (Phase 0, `P0.1`–`P0.3`):** Root monorepo scaffold, `.workspace/` tracking, and locked `v1.0.0` `docs/api_contract.md`
- [x] **Milestone 2 (Phase 1, `A1.1`–`A1.7`, `B1.1`–`B1.7`):** BYOK Python PydanticAI daemon (`state.db` + Tier 0 tools) + Go Cobra/Bubble Tea/Glamour TUI (`Huh?` OS keyring wizard + `--no-icons` / `AdaptiveColor`) + Phase 1 E2E acceptance
- [x] **Milestone 3 (Phase 2, `B2.1`–`B2.7`, `A2.1`–`A2.3`):** 3-Tier Permission Engine + HITL SSE pause/resume, MCP client bus + Gmail/HubSpot/QuickBooks/Odoo servers, `AuditLogger` & `SpendTracker`, PII scrubber, Tier 1/2 Go TUI modals + Phase 2 E2E acceptance
- [x] **Milestone 4 (Phase 3, `A3.1`–`A3.3`, `B3.1`–`B3.5`):** Layered hot-reloading `profile.md` (`profile.py`), SQLite FTS5 `SKILL.md` retrieval + 4 business playbooks (`skills.py`, `skills/`), 70% atomic-turn context compaction (`compaction.py`), automatic `tier_fast`/`tier_reasoning` routing (`router.py`), OS-detached daemon lifecycle (`start/stop/status`), headless cron `--json`/stdin mode, TUI `--resume` run re-attach, and live Phase 3 E2E acceptance — 42/42 `pytest` & 24/24 `go test` passing

## In Progress / Next Up
- [ ] **Step 5.1 (P4.1):** Implement Docker sandbox execution for dynamic Python data scripts (`agent/bizagent/`)
- [ ] **Step 5.2 (P4.2):** Enforce strict daily/monthly BYOK spend cutoffs with pre-call TUI warnings before expensive requests (`agent/bizagent/audit.py`, `cli/`)
- [ ] **Step 5.3 (P4.3):** Configure GoReleaser builds for the Go CLI and an installer/launcher for the local Python daemon (`.`)
- [ ] **Step 5.4 (P4.4):** Record/author VHS demo scripts (`.tape`) covering onboarding and core small-business workflows (`.`)

## Blockers & Open Questions
- **Referenced Master Plan Absent:** `bizagent_task_plan.md` cites `hermes_master_plan_small_business_operations_cli_agent_go_tui_pydanticai_byok.md` as its upstream source, which is not present in the workspace.

## Change Log (Later Changes & Pivots)
| Date | Change | Reason / Impact |
| :--- | :--- | :--- |
| 2026-12-20 | Initial workspace bootstrapped from `bizagent_task_plan.md` | Baseline setup; confirmed workspace contains only `bizagent_task_plan.md` with no existing code or git repository |
| 2026-12-20 | Treat current workspace directory (`.`) as monorepo and git root instead of a nested `bizagent/` folder | User decision; top-level `docs/`, `cli/`, `agent/`, `skills/`, and `.git` live directly at `.` |
| 2026-12-20 | Completed Phase 0 (`P0.1`–`P0.3`) and locked `docs/api_contract.md` v1.0.0 | Defined Unix socket (POSIX) + `127.0.0.1` loopback HTTP/SSE with local bearer token (`~/.bizagent/daemon.json`), decoupled background runs, replayable SSE streams, and Tier 1/2 HITL payloads |
| 2026-12-20 | Completed Phase 1 (`A1.1`–`A1.7`, `B1.1`–`B1.7`) | Built Python PydanticAI daemon + Go CLI/TUI with OS keyring onboarding, `polars` bank CSV summary, Glamour Markdown, and live cost status bar |
| 2026-12-20 | Completed Phase 2 (`B2.1`–`B2.7`, `A2.1`–`A2.3`) with Gmail, HubSpot CRM, QuickBooks Accounting, and Odoo ERP MCP servers | User selected Gmail + known CRM/ERP/accounting servers; implemented stdio + Streamable HTTP MCP bus, 3-Tier HITL gates, Tier 1/2 Go TUI modals, `AuditLogger`/`SpendTracker`, and PII scrubber (33 Python + 21 Go tests passing) |
| 2026-12-20 | Completed Phase 3 (`A3.1`–`A3.3`, `B3.1`–`B3.5`) | Added dynamic `profile.md`, FTS5 `SKILL.md` playbooks, 70% context compaction, automatic `tier_fast`/`tier_reasoning` routing, detached daemon lifecycle, headless cron mode, and Phase 3 E2E acceptance (42 Python + 24 Go tests passing) |
