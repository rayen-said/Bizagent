# bizagent

Terminal-native **Small-Business Operations CLI AI Agent** combining a fast Go CLI/TUI (`cli/`) with a persistent local Python PydanticAI daemon (`agent/`), Bring-Your-Own-Key (BYOK) multi-provider routing, SQLite FTS5 memory & skills, MCP SaaS integrations, 3-Tier Human-in-the-Loop (HITL) safety gates, and Docker sandbox isolation.

## Architecture

- **Track A (`cli/`):** Go (`CGO_ENABLED=0`) Cobra CLI + Charm Bubble Tea TUI (`lipgloss`, `bubbles`, `glamour`, `huh`, `zalando/go-keyring`).
- **Track B (`agent/`):** Python (`uv`) FastAPI/Uvicorn local daemon + PydanticAI agent runtime, SQLite `state.db` (WAL + FTS5 + immutable `audit_log`), Tier 0 read-only local data tools (`polars`, `pdfplumber`, read-only `sqlite3`), MCP client bus (`stdio` + Streamable HTTP for Gmail, HubSpot CRM, QuickBooks Accounting, and Odoo ERP), PII scrubber, and Docker Python sandbox.
- **Shared Contract (`docs/api_contract.md`):** Locked `v1.0.0` JSON/SSE schema over POSIX Unix sockets (`~/.bizagent/run/daemon.sock`) or Windows `127.0.0.1` loopback HTTP/SSE with per-boot local bearer auth (`~/.bizagent/daemon.json`).

## Installation

### Windows (PowerShell)
```powershell
.\scripts\install.ps1
```

### Linux / macOS
```sh
./scripts/install.sh
```

Add `~/.bizagent/bin` to your `PATH`.

## Quickstart

```bash
# 1. Configure BYOK provider (OpenAI, Anthropic, Gemini, or Ollama) & store API key in OS keyring
bizagent init

# 2. Launch the interactive Bubble Tea TUI (auto-starts detached local daemon)
bizagent tui

# 3. Resume your last session (re-attaches to surviving background reconciliation runs)
bizagent tui --resume

# 4. Run non-interactively in cron scripts (auto-denies Tier 1/2 mutating tools)
bizagent run --headless --json "Summarize ./bank_december.csv"

# 5. Manage the persistent local daemon
bizagent daemon start
bizagent daemon status --json
bizagent daemon stop
```

## Security & Hardening

- **OS Keyring BYOK:** Cloud API keys live only in the native OS keyring (`zalando/go-keyring`) and daemon RAM—never written to `config.json` or `state.db`.
- **3-Tier HITL Gates:** Tier 0 read-only tools auto-allow; Tier 1 mutations open a `[y/N/edit]` diff modal; Tier 2 irreversible financial/destructive tools (and `$1,000+` mutations) require typed confirmation phrase or PIN signoff + immutable SQLite `audit_log` entries.
- **PII Scrubber:** Redacts Luhn-verified cards, SSNs, IBANs, bank account numbers, emails, phones, and secret tokens before external cloud LLM calls.
- **Strict Spend Caps:** Estimates call cost before dispatch, warns before expensive calls (`spend_warning`), and enforces hard daily/monthly BYOK cutoffs (`SPEND_CAP_EXCEEDED`).
- **Docker Sandbox (`agent/Dockerfile.sandbox`):** Dynamic Python scripts run only in ephemeral `--network none --read-only --cap-drop ALL --user 65534:65534` containers (failing closed if Docker is stopped).

```bash
docker build -f agent/Dockerfile.sandbox -t bizagent-sandbox:latest agent/
```

## Release Builds & Demos

```bash
# Cross-platform GoReleaser snapshot build
goreleaser release --snapshot --clean

# Record terminal demos with Charm VHS
vhs demos/01_onboarding.tape
vhs demos/02_bank_csv_summary.tape
vhs demos/03_hitl_and_headless.tape
```

### Demo Previews

#### 1. Onboarding & Local Daemon Setup
![Onboarding & Daemon Setup](demos/01_onboarding.gif)

#### 2. Interactive Bubble Tea TUI & Bank CSV Summary
![Interactive TUI & Bank CSV Summary](demos/02_bank_csv_summary.gif)

#### 3. 3-Tier HITL Approval Gates & Headless JSON Mode
![3-Tier HITL Gates & Headless JSON Mode](demos/03_hitl_and_headless.gif)
