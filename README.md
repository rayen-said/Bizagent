# bizagent

Terminal-native **Small-Business Operations CLI AI Agent** combining a fast Go CLI/TUI (`cli/`) with a persistent local Python PydanticAI daemon (`agent/`), Bring-Your-Own-Key (BYOK) multi-provider routing, SQLite FTS5 memory & operational playbooks, MCP SaaS integrations, 3-Tier Human-in-the-Loop (HITL) safety gates, and Docker sandbox isolation.

---

## Why bizagent? (Utility & Use Cases)

Small businesses handle high-stakes operational tasks—bank reconciliations, invoice follow-ups, expense categorization, vendor bill payments, and inventory reorders—using sensitive financial files that shouldn't be uploaded to third-party SaaS wrappers or locked behind expensive per-seat AI markups.

`bizagent` brings an auditable, local-first AI operations co-pilot directly to your terminal:

- **Zero-Hallucination Local Data Analysis (Tier 0):** Inspect bank statement CSVs (`polars`), extract PDF invoices/receipts (`pdfplumber`), and run read-only SQL queries against local SQLite databases (`sqlite3`) so financial figures come directly from real tool outputs.
- **Connected Back-Office Apps via MCP:** Integrates with **Gmail** (drafting/sending overdue invoice reminders), **HubSpot CRM** (contacts and deals), **QuickBooks Accounting** (invoices and vendor bills), and **Odoo ERP** (inventory and purchase orders), plus any custom `stdio` or Streamable HTTP MCP server configured in `~/.bizagent/mcp_servers.json`.
- **Hot-Reloaded Business Context & Operational Playbooks:** Automatically injects your `profile.md` business context on every turn (without restarting the daemon) and retrieves relevant `SKILL.md` playbooks via SQLite FTS5 (`bank-reconciliation`, `expense-categorization`, `invoice-followup`, `inventory-reorder`).
- **BYOK Multi-Provider Routing & Cost Control:** Bring your own key for **OpenAI**, **Anthropic**, or **Google Gemini**, or run 100% locally with **Ollama**. Simple extractions route automatically to `tier_fast` while multi-file reconciliations and anomaly audits route to `tier_reasoning`, backed by real-time token/USD telemetry and strict daily/monthly spend caps.
- **3-Tier Human-in-the-Loop (HITL) Safety & PII Scrubbing:** Read-only tools auto-allow (Tier 0); external/mutating actions pause on an inline `[y/N/edit]` diff modal (Tier 1); irreversible financial/destructive actions and `$1,000+` mutations require an explicit typed confirmation phrase (e.g., `CONFIRM PAY BILL`) or PIN signoff (Tier 2). Sensitive PII is automatically scrubbed before external LLM calls and every decision is recorded in an immutable SQLite `audit_log`.
- **Resumable Background Runs & Headless Cron Automation:** The detached local daemon keeps long reconciliations alive even if you close the terminal (`bizagent tui --resume`), while `bizagent run --headless --json` powers scheduled reports and CI/cron workflows safely (automatically denying Tier 1/2 mutations).

---

## Demo Previews

### 1. Onboarding & Local Daemon Setup
![Onboarding & Daemon Setup](demos/01_onboarding.gif)

### 2. Interactive Bubble Tea TUI & Bank CSV Summary
![Interactive TUI & Bank CSV Summary](demos/02_bank_csv_summary.gif)

### 3. 3-Tier HITL Approval Gates & Headless JSON Mode
![3-Tier HITL Gates & Headless JSON Mode](demos/03_hitl_and_headless.gif)

---

## Installation

### Prerequisites
- **Go CLI (`bizagent`):** Distributed as a single static (`CGO_ENABLED=0`) binary with no external runtime dependencies.
- **Companion Local Daemon (`agent/`):** Requires Python `3.11+` managed via [`uv`](https://docs.astral.sh/uv/) (automatically provisioned by the install scripts).
- **Optional Docker Sandbox:** Only required if you want the agent to run dynamic Python scripts inside the hardened `run_python_sandbox` container.

### macOS & Linux — Install Script (`curl`)

```sh
curl -fsSL https://raw.githubusercontent.com/rayen-said/Bizagent/main/scripts/install.sh | sh
```

### Windows — PowerShell (`irm`)

```powershell
irm https://raw.githubusercontent.com/rayen-said/Bizagent/main/scripts/script.ps1 | iex
```

### Prebuilt Release Archives (macOS / Linux / Windows)

Download the matching release archive (`bizagent_<version>_<os>_<arch>.tar.gz` or `.zip`) and `checksums.txt` from [https://github.com/rayen-said/Bizagent/releases](https://github.com/rayen-said/Bizagent/releases). Each archive bundles the `bizagent` binary, the `agent/` Python daemon package, built-in `skills/`, and the installer scripts:

**macOS / Linux:**
```sh
sha256sum -c checksums.txt --ignore-missing
tar -xzf bizagent_*_$(uname -s | tr '[:upper:]' '[:lower:]')_*.tar.gz
./scripts/install.sh
```

**Windows (PowerShell):**
```powershell
Get-FileHash .\bizagent_*_windows_amd64.zip -Algorithm SHA256
Expand-Archive .\bizagent_*_windows_amd64.zip -DestinationPath .\bizagent-release
cd .\bizagent-release
.\scripts\install.ps1
```

### From Source (Repository Clone)

**Windows (PowerShell):**
```powershell
git clone https://github.com/rayen-said/Bizagent.git
cd Bizagent
.\scripts\install.ps1
```

**Linux / macOS:**
```sh
git clone https://github.com/rayen-said/Bizagent.git
cd Bizagent
./scripts/install.sh
```

Add `~/.bizagent/bin` to your `PATH`, then verify with `bizagent --version`.

---

## Basic Commands

### Global Flags & Environment Variables

| Flag | Environment Variable | Description |
| :--- | :--- | :--- |
| `--home <dir>` | `BIZAGENT_HOME` | Override data/config directory (default `~/.bizagent`) |
| `--no-icons` | `BIZAGENT_NO_ICONS=1` | Use strict 7-bit ASCII icons, borders, and Markdown rendering |
| `--update` | `BIZAGENT_UPDATE_REPO` | Automatically download, SHA-256-verify, and install the latest release |
| `--check-update` | `BIZAGENT_NO_UPDATE_CHECK=1` | Check whether a newer GitHub Release is available |
| `--version` | — | Print `bizagent` CLI version |
| `--help` | — | Show help for any command or subcommand |

### 1. First-Time Onboarding (`bizagent init`)

Launch the interactive `Huh?` wizard to pick a BYOK provider, store your API key securely in the OS keyring, set daily/monthly spend caps, and verify connectivity:

```bash
# Interactive setup wizard
bizagent init

# Non-interactive cloud BYOK setup (OpenAI, Anthropic, or Gemini)
bizagent init \
  --provider openai \
  --api-key "$OPENAI_API_KEY" \
  --daily-cap 5.00 \
  --monthly-cap 50.00

# 100% local / offline setup with Ollama (no API key required)
bizagent init \
  --provider ollama \
  --base-url http://127.0.0.1:11434/v1 \
  --fast-model llama3.2 \
  --reasoning-model qwen2.5
```

Available flags: `--provider`, `--api-key`, `--base-url`, `--fast-model`, `--reasoning-model`, `--daily-cap`, `--monthly-cap`, `--skip-test`.

### 2. Interactive Terminal UI (`bizagent tui`)

```bash
# Start a new interactive session (auto-starts detached local daemon)
bizagent tui

# Resume the most recent session (re-attaches to surviving background runs)
bizagent tui --resume

# Resume a specific session ID
bizagent tui --session ses_0123456789abcdef

# Run in pure 7-bit ASCII mode for minimal SSH terminals
bizagent tui --no-icons
```

**Internal TUI Slash Commands** (type `/` for live autocomplete, press `Tab` to complete):

| Command | Description |
| :--- | :--- |
| `/help` | Show all internal TUI commands and shortcuts |
| `/model [fast\|reasoning] [<id>]` | Open live model picker or switch fast/reasoning model immediately |
| `/tier [auto\|fast\|reasoning]` | View or set default model tier routing |
| `/connect [provider_id]` | Open universal `models.dev` provider switcher or quick-switch providers |
| `/usage` | Show token usage, context %, session cost, and daily/monthly spend vs caps |
| `/settings [show\|daily-cap\|monthly-cap\|tier\|icons\|auto-update]` | Open interactive settings editor or update spend caps & preferences live |
| `/status` | Show CLI version and live local daemon health |
| `/new [title]`, `/sessions`, `/session <id>` | Create, list, and switch chat sessions |
| `/clear` | Clear visible chat history |
| `/update [--check]` | Check for or install the latest GitHub Release |
| `/quit` | Exit the TUI cleanly (daemon keeps running) |

**TUI Keybindings:**

| Key | Action |
| :--- | :--- |
| `Enter` | Send prompt / submit Tier 2 confirmation phrase or PIN |
| `Ctrl+B` | Collapse or expand the top ASCII banner (auto-collapses below 80 cols) |
| `PageUp` / `PageDown` | Scroll conversation and Markdown tables |
| `Esc` | Cancel an active run or deny an open HITL modal |
| `y` / `n` / `e` | Approve, deny, or edit arguments inline in a Tier 1 diff modal |
| `Tab` / `Ctrl+S` | Cycle fields and save+approve edited arguments in Tier 1 edit mode |
| `Ctrl+C` | Exit the TUI cleanly (local daemon and active background runs keep running) |

### 3. One-Shot & Headless Cron Execution (`bizagent run`)

```bash
# Run a single prompt with live streaming output
bizagent run "Summarize ./bank_december.csv grouped by vendor"

# Attach multiple files and force reasoning tier for reconciliation
bizagent run \
  -f ./bank_december.csv \
  -f ./ledger_december.csv \
  --tier tier_reasoning \
  "Reconcile variances and flag duplicate charges"

# Pipe input from stdin
cat invoice_notes.txt | bizagent run "Categorize these vendor expenses"

# Headless JSON mode for cron jobs & scripts (auto-denies Tier 1/2 mutations)
bizagent run --headless --json --timeout 2m "Extract totals from ./bank_december.csv"
```

Available flags: `--headless`, `--json`, `--tier` (`auto|tier_fast|tier_reasoning`), `--session`, `-f`/`--file` (repeatable), `--timeout`.

### 4. Local Daemon Lifecycle (`bizagent daemon`)

```bash
# Start the detached local Python PydanticAI daemon
bizagent daemon start

# Start on a custom loopback port (TCP) or inspect JSON output
bizagent daemon start --port 8765 --json

# Check daemon health, active runs, provider, and daily/monthly spend
bizagent daemon status
bizagent daemon status --json

# Gracefully stop the local daemon (add --force to interrupt active runs)
bizagent daemon stop
bizagent daemon stop --force --timeout 5s
```

### 5. Models, Usage, Settings & Automatic Updates

```bash
# Check for or install the latest GitHub Release (SHA-256 verified)
bizagent --update
bizagent update --check
bizagent update --version v0.3.0

# Inspect or switch active models without re-running onboarding
bizagent model
bizagent model list
bizagent model set --fast llama-3.1-8b-instant --reasoning llama-3.3-70b-versatile

# Check BYOK spend & caps from the terminal
bizagent usage
bizagent usage --json

# View or modify local settings (never exposes API keys)
bizagent settings show
bizagent settings set daily-cap 10.00
bizagent settings set tier reasoning
bizagent settings set auto-update on
```

---

## Architecture

- **Track A (`cli/`):** Go (`CGO_ENABLED=0`) Cobra CLI + Charm Bubble Tea TUI (`lipgloss`, `bubbles`, `glamour`, `huh`, `zalando/go-keyring`).
- **Track B (`agent/`):** Python (`uv`) FastAPI/Uvicorn local daemon + PydanticAI agent runtime, SQLite `state.db` (WAL + FTS5 + immutable `audit_log`), Tier 0 read-only local data tools (`polars`, `pdfplumber`, read-only `sqlite3`), MCP client bus (`stdio` + Streamable HTTP for Gmail, HubSpot CRM, QuickBooks Accounting, and Odoo ERP), PII scrubber, and Docker Python sandbox.
- **Shared Contract (`docs/api_contract.md`):** Locked `v1.0.0` JSON/SSE schema over POSIX Unix sockets (`~/.bizagent/run/daemon.sock`) or Windows `127.0.0.1` loopback HTTP/SSE with per-boot local bearer auth (`~/.bizagent/daemon.json`).

---

## Security & Hardening

- **OS Keyring BYOK:** Cloud API keys live only in the native OS keyring (`zalando/go-keyring`) and daemon RAM—never written to `config.json` or `state.db`.
- **3-Tier HITL Gates:** Tier 0 read-only tools auto-allow; Tier 1 mutations open a `[y/N/edit]` diff modal; Tier 2 irreversible financial/destructive tools (and `$1,000+` mutations) require typed confirmation phrase or PIN signoff + immutable SQLite `audit_log` entries.
- **PII Scrubber:** Redacts Luhn-verified cards, SSNs, IBANs, bank account numbers, emails, phones, and secret tokens before external cloud LLM calls.
- **Strict Spend Caps:** Estimates call cost before dispatch, warns before expensive calls (`spend_warning`), and enforces hard daily/monthly BYOK cutoffs (`SPEND_CAP_EXCEEDED`).
- **Docker Sandbox (`agent/Dockerfile.sandbox`):** Dynamic Python scripts run only in ephemeral `--network none --read-only --cap-drop ALL --user 65534:65534` containers (failing closed if Docker is stopped).

```bash
docker build -f agent/Dockerfile.sandbox -t bizagent-sandbox:latest agent/
```

---

## FAQ

### Where are my API keys stored? Are they ever written to disk?
No plain-text keys are ever written to `config.json`, `state.db`, or daemon logs. `bizagent init` stores your BYOK key exclusively in your native OS keyring (macOS Keychain, Windows Credential Manager, or Linux Secret Service via `zalando/go-keyring`) and pushes it to the local daemon's RAM over authenticated local IPC.

### Can I run `bizagent` 100% offline / air-gapped?
Yes. Choose `ollama` during `bizagent init` (e.g., `bizagent init --provider ollama --base-url http://127.0.0.1:11434/v1`). All CSV/PDF/SQLite analysis, SQLite FTS5 memory, and `SKILL.md` playbook retrieval already execute locally with zero outbound network requests.

### How is sensitive financial or customer PII protected when using cloud models?
Before sending prompts or tool outputs to external providers (`openai`, `anthropic`, `gemini`), `bizagent` runs a PII scrubber that redacts Luhn-verified card numbers, SSNs, IBANs, bank account numbers, emails, phone numbers, and secret tokens—logging redaction counts to the local `audit_log`.

### What happens if the agent tries to send an email, edit a CRM record, or pay a bill?
Every tool call passes through the 3-Tier Permission Engine:
- **Tier 0 (Read-only):** Auto-executes (CSV/PDF/SQLite reads, `list_*`/`get_*` MCP queries).
- **Tier 1 (External / mutating):** Pauses the run and opens a `[y/N/edit]` diff preview in the TUI where you can inspect, edit fields inline, approve, or deny.
- **Tier 2 (High-risk / irreversible or `$1,000+`):** Requires typing the exact confirmation phrase (such as `CONFIRM PAY BILL`) or your configured PIN (`BIZAGENT_TIER2_PIN`).
- In `--headless` cron mode, **all Tier 1 and Tier 2 actions are automatically denied**.

### How do I prevent unexpected API bills?
Set `--daily-cap` and `--monthly-cap` during `bizagent init` (defaults: `$5.00/day`, `$50.00/month`). Before dispatching an LLM request, the daemon estimates call cost, emits a `spend_warning` banner before expensive calls, and blocks runs with `SPEND_CAP_EXCEEDED` if the call would breach your configured cap.

### What happens if I close my terminal while a long reconciliation is running?
The Python daemon runs as a detached background process (`bizagent daemon start` / auto-start). Closing the TUI with `Ctrl+C` leaves active runs executing safely; run `bizagent tui --resume` later to replay missed SSE events and re-attach live.

### How do I customize business context, playbooks, MCP servers, or approval rules?
- **Business profile (`profile.md`):** Place `profile.md` in your workspace directory or `~/.bizagent/profile.md`. Changes hot-reload automatically on the next prompt without restarting the daemon.
- **Operational playbooks (`SKILL.md`):** Add Markdown playbooks under `skills/<playbook-name>/SKILL.md` or `~/.bizagent/skills/<playbook-name>/SKILL.md`.
- **MCP servers:** Configure stdio or Streamable HTTP servers in `~/.bizagent/mcp_servers.json`.
- **Permission overrides:** Customize per-tool tiers or the high-value escalation threshold in `~/.bizagent/policy.json`.

### Do I need Docker installed to use `bizagent`?
No. Core CSV/PDF/SQLite analysis, the Bubble Tea TUI, SQLite memory/playbooks, and MCP integrations all work without Docker. Docker is only required if you want the agent to run ad-hoc Python scripts in the isolated `run_python_sandbox` tool (which fails closed if the Docker engine is unavailable).

### My terminal or SSH session shows garbled icons or borders—how do I fix it?
Pass `--no-icons` (or export `BIZAGENT_NO_ICONS=1`) to render pure 7-bit ASCII borders, status indicators, and Markdown output.

---

## Release Builds & Demos

For the complete step-by-step maintainer release playbook—including single-binary Go distribution, automatic background daemon startup (`uvx`, Docker, or bundled binary), Homebrew/Scoop/WinGet publishing, and GitHub Actions CI/CD—see [docs/RELEASE_GUIDE.md](docs/RELEASE_GUIDE.md).

```bash
# Cross-platform GoReleaser snapshot build
goreleaser release --snapshot --clean

# Record terminal demos with Charm VHS
vhs demos/01_onboarding.tape
vhs demos/02_bank_csv_summary.tape
vhs demos/03_hitl_and_headless.tape
```
