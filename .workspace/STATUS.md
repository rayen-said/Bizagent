# Project Status & Brief
> Last Updated: 2026-12-24

## Current Phase
- **Active Milestone:** All Milestones Complete (Phases 0–4 + Milestones 6–7 Delivered)
- **Health:** Complete (Ready for Production / Release)

## Done
- [x] **Milestone 1 (Phase 0, `P0.1`–`P0.3`):** Root monorepo scaffold, `.workspace/` tracking, and locked `v1.0.0` `docs/api_contract.md`
- [x] **Milestone 2 (Phase 1, `A1.1`–`A1.7`, `B1.1`–`B1.7`):** BYOK Python PydanticAI daemon (`state.db` + Tier 0 tools) + Go Cobra/Bubble Tea/Glamour TUI (`Huh?` OS keyring wizard + `--no-icons` / `AdaptiveColor`) + Phase 1 E2E acceptance
- [x] **Milestone 3 (Phase 2, `B2.1`–`B2.7`, `A2.1`–`A2.3`):** 3-Tier Permission Engine + HITL SSE pause/resume, MCP client bus + Gmail/HubSpot/QuickBooks/Odoo servers, `AuditLogger` & `SpendTracker`, PII scrubber, Tier 1/2 Go TUI modals + Phase 2 E2E acceptance
- [x] **Milestone 4 (Phase 3, `A3.1`–`A3.3`, `B3.1`–`B3.5`):** Dynamic hot-reloading `profile.md`, SQLite FTS5 `SKILL.md` playbooks (`skills/`), 70% context compaction, automatic `tier_fast`/`tier_reasoning` routing, OS-detached daemon lifecycle, headless cron JSON/stdin mode, TUI `--resume` run re-attach + Phase 3 E2E acceptance
- [x] **Milestone 5 (Phase 4, `P4.1`–`P4.4`):** Hardened fail-closed Docker Python sandbox (`sandbox.py`, `Dockerfile.sandbox`), pre-call expensive-call estimation + strict projected BYOK spend cutoffs + pinned Go TUI warning/cutoff banners, GoReleaser v2 (`.goreleaser.yaml`, packaged across all 6 OS/arch targets in `dist/` with `checksums.txt`) + `scripts/install.ps1` / `scripts/install.sh` + `README.md`, and Charm VHS `.tape` + rendered `.gif` demos (`demos/`) — **50/50 `pytest` & 25/25 `go test` passing**
- [x] **Milestone 6 (Universal BYOK & Live Model Discovery, `6.1`–`6.5`):** `models.dev` 24h-cached provider registry + offline fallback (`cli/internal/providers/registry.go`), live `/models` discovery (`discover.go`), universal `active_provider` + `providers` `config.json` & `provider:<id>` OS keyring schema (`cli/internal/config/`), upgraded `bizagent init` wizard (`cli/internal/tui/init.go`, `cli/internal/onboard/`) & TUI `/connect` hot-switcher (`cli/internal/tui/connect_modal.go`), and PydanticAI `OpenAICompatibleProvider` runtime (`agent/bizagent/router.py`, `server.py`) — **52/52 `pytest` & 31/31 `go test` passing**
- [x] **Milestone 7 (Internal TUI/CLI Commands & Automatic Self-Updater, `7.1`–`7.4`):** SHA-256-verified GitHub Releases self-updater (`cli/internal/updater/`, `bizagent update`, `bizagent --update`, `--check-update`, 24h background TUI check), internal TUI slash commands (`/help`, `/model`, `/tier`, `/connect`, `/usage`, `/settings`, `/status`, `/new`, `/sessions`, `/session`, `/clear`, `/update`, `/quit`) with live `/` autocomplete & interactive `/model` + `/settings` modals, and matching CLI subcommands (`model`, `usage`, `settings`) — **52/52 `pytest` & 38/38 `go test` passing**

## In Progress / Next Up
- None — Milestones 1–7 are complete and verified.

## Blockers & Open Questions
- **Optional External Host Binaries (Local Environment Only):** Docker Desktop engine is currently stopped on this host (live container runs require starting Docker Desktop; sandbox unit/HITL tests pass with mocked runner and fail-closed verification). GoReleaser (`v2.20.6`) and Charm VHS (`v2.0.1`) are installed and verified locally (`dist/` cross-platform release archives + `checksums.txt` and `demos/*.gif` generated).
- **Referenced Master Plan Absent:** `bizagent_task_plan.md` cites `hermes_master_plan_small_business_operations_cli_agent_go_tui_pydanticai_byok.md` as its upstream source, which is not present in the workspace.

## Change Log (Later Changes & Pivots)
| Date | Change | Reason / Impact |
| :--- | :--- | :--- |
| 2026-12-20 | Initial workspace bootstrapped from `bizagent_task_plan.md` | Baseline setup; confirmed workspace contains only `bizagent_task_plan.md` with no existing code or git repository |
| 2026-12-20 | Treat current workspace directory (`.`) as monorepo and git root instead of a nested `bizagent/` folder | User decision; top-level `docs/`, `cli/`, `agent/`, `skills/`, and `.git` live directly at `.` |
| 2026-12-20 | Completed Phase 0 (`P0.1`–`P0.3`) and locked `docs/api_contract.md` v1.0.0 | Defined Unix socket (POSIX) + `127.0.0.1` loopback HTTP/SSE with local bearer token (`~/.bizagent/daemon.json`), decoupled background runs, replayable SSE streams, and Tier 1/2 HITL payloads |
| 2026-12-20 | Completed Phase 1 (`A1.1`–`A1.7`, `B1.1`–`B1.7`) | Built Python PydanticAI daemon + Go CLI/TUI with OS keyring onboarding, `polars` bank CSV summary, Glamour Markdown, and live cost status bar |
| 2026-12-20 | Completed Phase 2 (`B2.1`–`B2.7`, `A2.1`–`A2.3`) with Gmail, HubSpot CRM, QuickBooks Accounting, and Odoo ERP MCP servers | User selected Gmail + known CRM/ERP/accounting servers; implemented stdio + Streamable HTTP MCP bus, 3-Tier HITL gates, Tier 1/2 Go TUI modals, `AuditLogger`/`SpendTracker`, and PII scrubber |
| 2026-12-20 | Completed Phase 3 (`A3.1`–`A3.3`, `B3.1`–`B3.5`) | Added dynamic `profile.md`, FTS5 `SKILL.md` playbooks, 70% context compaction, automatic `tier_fast`/`tier_reasoning` routing, detached daemon lifecycle, headless cron mode, and Phase 3 E2E acceptance |
| 2026-12-20 | Completed Phase 4 (`P4.1`–`P4.4`) | Added fail-closed Docker sandbox, pre-call expensive-call warnings & strict BYOK cutoffs + TUI banners, GoReleaser v2 + Windows/POSIX installers + `README.md`, and VHS `.tape` demo suite (50 Python + 25 Go tests passing) |
| 2026-12-20 | Executed local GoReleaser (`v2.20.6`) package release & Charm VHS (`v2.0.1`) GIF rendering | Fixed `before.hooks` string syntax in `.goreleaser.yaml`, propagated `--workspace` from Go daemon launcher to Python daemon, built all 6 cross-platform release bundles + `checksums.txt` in `dist/`, and rendered/verified `demos/01_onboarding.gif`, `demos/02_bank_csv_summary.gif`, and `demos/03_hitl_and_headless.gif` |
| 2026-12-20 | Expanded `README.md` user documentation | Added agent utility/use cases, Homebrew/Scoop/WinGet + archive/source installation guides, full CLI/TUI basic commands reference, and a 9-question FAQ |
| 2026-12-20 | Updated `README.md` with GitHub repository URL (`rayen-said/Bizagent`) | Updated Homebrew tap, Scoop bucket, WinGet ID, GitHub Releases link, and `git clone` commands to point to `https://github.com/rayen-said/Bizagent` |
| 2026-12-20 | Authored step-by-step release guide (`docs/RELEASE_GUIDE.md`) | Documented single-binary Go install, OS keyring `init`, `/v1/health` background daemon auto-start (`uvx`/Docker/bundled binary), PyPI/GHCR/GoReleaser + Homebrew/Scoop/WinGet publishing, and CI workflow |
| 2026-12-21 | Added Milestone 6 from `agy_implementation_spec_universal_byok_provider_support.md` | Expanding BYOK support beyond 4 hardcoded providers to universal `models.dev` registry, live `/models` discovery, `provider:<id>` keyring, `/connect` TUI command, and `OpenAICompatibleProvider` runtime |
| 2026-12-21 | Added standalone `uvx` daemon launch fallback (`cli/internal/daemon/manager.go`) | Fixed standalone `bizagent init` / `tui` / `daemon` failing outside the repo when `agent/` is absent; falls back to `uvx --from bizagent-daemon>=0.2.0 bizagent-daemon` with a 90s cold-start timeout and aligned CLI version to `0.2.0` |
| 2026-12-21 | Completed Milestone 7: internal TUI/CLI commands & automatic self-updater | Added `/help`, `/model`, `/tier`, `/usage`, `/settings`, `/status`, `/new`, `/sessions`, `/clear`, `/update`, `/quit` in TUI with live `/` autocomplete & modals, plus `bizagent update` / `--update` (SHA-256 verified), `model`, `usage`, and `settings` CLI commands |
| 2026-12-24 | Fixed blank Google connection test failure & added Google model filtering (`v0.3.1`) | Switched `test_provider_connection` to single-attempt direct `model_request` (`max_retries=0`, 25s timeout) with non-empty `TimeoutError` diagnostics, added Google `/v1beta/models` `pageSize=1000` pagination + `generateContent` filter, hardened CLI empty-error output, and added `uvx --upgrade-package` refresh on `bizagent update` |
