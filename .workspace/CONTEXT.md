# Project Context: bizagent
> Source Spec: `bizagent_task_plan.md`

## Overview & Goal
- Terminal-native Small-Business Operations CLI AI Agent for local document/data workflows and connected business SaaS operations.
- Built for small-business operators using a local-first, Bring-Your-Own-Key (BYOK) model with live token/cost visibility and strict spend caps.
- Separates user interaction and agent execution across two tracks: Track A (Go CLI & Bubble Tea TUI) and Track B (Python PydanticAI local daemon), coordinated through a shared, locked JSON/SSE API contract (Track C).

## Architecture & Tech Stack
- **Components:** Go CLI/TUI client (`cmd/bizagent`), local Python FastAPI/Uvicorn daemon, PydanticAI agent runtime with `RunContext` dependencies, SQLite `state.db` (sessions, messages, FTS5 index, `approval_queue`, `audit_log`), MCP client bus (stdio + Streamable HTTP), OS keyring credential store, and Docker sandbox (Phase 4).
- **Stack:**
  - **Track A (Go CLI & TUI):** Go (`cli/go.mod`), Cobra, Charm libraries (`bubbletea`, `lipgloss`, `bubbles`, `glamour`, `huh`), `zalando/go-keyring`, GoReleaser, VHS (`.tape` demos).
  - **Track B (Python Daemon & Tools):** Python managed via `uv` (`agent/pyproject.toml`), `pydantic-ai`, `fastapi`, `uvicorn`, `polars` (CSV extraction), `pdfplumber` (PDF extraction), SQLite + FTS5, regex/Presidio PII scrubber.
- **Key Patterns:** Client/daemon split over Unix socket / `127.0.0.1` SSE streaming; Universal BYOK multi-provider runtime (`models.dev` provider registry + live `/models` discovery + native `anthropic`/`google` & universal `OpenAICompatibleProvider` adapters) with `tier_fast` / `tier_reasoning` routing and `/connect` TUI hot-switching; 3-Tier HITL Permission Engine (Tier 0 auto-allow, Tier 1 confirm-once `[y/N/edit]`, Tier 2 explicit phrase/PIN signoff); dynamic `profile.md` system prompt injection, FTS5 `SKILL.md` playbook retrieval, and 70% context window auto-compaction.

## Repository Structure
- Current workspace directory (`.`) is the monorepo root (where `.git` is initialized):
  - `.workspace/` — Persistent project context (`CONTEXT.md`), active working brief (`STATUS.md`), and execution roadmap (`MILESTONES.md`).
  - `bizagent_task_plan.md` — Original task plan specification (read-only).
  - `docs/` — Shared documentation, including locked `docs/api_contract.md` JSON/SSE schema.
  - `cli/` — Go CLI/TUI module (`cli/cmd/bizagent`, `cli/internal/client/`, `cli/internal/providers/` registry & live discovery, onboarding wizard, chat viewport, `/connect` provider switcher, HITL modals).
  - `agent/` — Python `uv` project (`agent/bizagent/` containing `router.py`, `server.py`, `memory.py`, `policy.py`, `mcp_bus.py`, `audit.py`).
  - `skills/` — `SKILL.md` playbooks indexed and retrieved on demand via SQLite FTS5.

## Constraints & Non-Negotiables
- **Strict Phase Ordering & Contract Lock:** Execute sequentially (`Phase 0 → Phase 1 → Phase 2 → Phase 3 → Phase 4`). `docs/api_contract.md` must be finished and locked before Track A and Track B begin implementation, with no further contract changes without both track owners.
- **3-Tier HITL & Immutable Auditing:** Enforce `policy.py` before every mutating tool call; no Tier 1 or Tier 2 tool may execute without Go TUI approval and an append-only `audit_log` entry.
- **Security & Privacy:** Store BYOK credentials in the OS keyring, redact PII (regex/Presidio) prior to external LLM calls, and execute dynamic Python data scripts inside a Docker sandbox (Phase 4).
- **Spend & Context Controls:** Track `RunUsage` costs with strict daily/monthly BYOK spend caps and TUI warnings; auto-compact context at 70% window usage; route extraction workloads to `tier_fast`.
- **Resilience & Terminal Compatibility:** Daemon jobs must survive Go TUI exit; TUI must support `<80` column collapsible banner, `--no-icons` ASCII fallback, and light/dark `AdaptiveColor` theming.
- **Commit & Verification Discipline:** Every task ends with a commit and verification before starting the next; if any acceptance criterion cannot be met, flag it as a blocker instead of guessing.
