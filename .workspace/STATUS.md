# Project Status & Brief
> Last Updated: 2026-12-20

## Current Phase
- **Active Milestone:** Milestone 4: Phase 3 — Memory, Skills & Persistent Daemon Mode
- **Health:** On Track (Milestone 3 / Phase 2 100% complete)

## Done
- [x] **Milestone 1 (Phase 0, `P0.1`–`P0.3`):** Root monorepo scaffold, `.workspace/` tracking, and locked `v1.0.0` `docs/api_contract.md`
- [x] **Milestone 2 (Phase 1, `A1.1`–`A1.7`, `B1.1`–`B1.7`):** BYOK Python PydanticAI daemon (`state.db` + Tier 0 tools) + Go Cobra/Bubble Tea/Glamour TUI (`Huh?` OS keyring wizard + `--no-icons` / `AdaptiveColor`) + Phase 1 E2E acceptance
- [x] **Milestone 3 Track B (`B2.1`–`B2.6`):** 3-Tier Permission Engine + HITL SSE pause/resume (`policy.py`), MCP client bus + reference servers for Gmail, HubSpot CRM, QuickBooks Accounting, and Odoo ERP (`mcp_bus.py`, `mcp_servers.py`), append-only `AuditLogger` & `RunUsage` `SpendTracker` (`audit.py`), and regex/Presidio PII scrubber (`pii.py`) — 33/33 `pytest` passing
- [x] **Milestone 3 Track A & Acceptance (`A2.1`–`A2.3`, `B2.7`):** Bubble Tea Tier 1 diff/edit modal (`hitl_tier1.go`), Tier 2 phrase/PIN signoff modal (`hitl_tier2.go`), SSE modal wiring (`model.go`), and live cross-track Phase 2 acceptance (`phase2_acceptance_test.go`: Tier 1 deny/edit, Tier 2 403->approved, immutable `audit_log`) — 21/21 `go test` passing

## In Progress / Next Up
- [ ] **Step 4.1–4.3 (A3.1–A3.3):** Harden `bizagent daemon start/stop/status`, `bizagent run --headless` for cron scripts, and detached daemon persistence surviving Go TUI close
- [ ] **Step 4.4 (B3.1):** Enhance `profile.md` dynamic prompt injection via `@agent.system_prompt`
- [ ] **Step 4.5 (B3.2):** Implement on-demand `SKILL.md` playbook indexing and retrieval with SQLite FTS5 (`skills/`)
- [ ] **Step 4.6–4.8 (B3.3–B3.5):** Implement 70% context window auto-compaction, automatic `tier_fast` vs `tier_reasoning` BYOK routing, and Phase 3 acceptance verification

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
