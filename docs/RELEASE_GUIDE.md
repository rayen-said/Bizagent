# bizagent Release Engineering Guide

This guide walks maintainers step-by-step through packaging, verifying, publishing, and smoke-testing releases of **bizagent** (`https://github.com/rayen-said/Bizagent`).

---

## 1. End-User Single-Binary Experience & Startup Lifecycle

The release architecture is designed so end users never have to manually manage Python virtual environments, start backend servers, or edit plain-text credential files:

1. **User installs only the Go binary (`bizagent`):**
   - Distributed as a single static `CGO_ENABLED=0` binary for `linux`, `darwin`, and `windows` (`amd64` / `arm64`) via Homebrew, Scoop, WinGet, or [GitHub Releases](https://github.com/rayen-said/Bizagent/releases).
2. **User runs `bizagent init` to enter their BYOK API key:**
   - The interactive `Huh?` onboarding wizard prompts for the BYOK provider (`openai`, `anthropic`, `gemini`, or local `ollama`), model tiers, and daily/monthly USD spend caps.
   - Cloud API keys are saved **exclusively to the native OS keyring** (`zalando/go-keyring`: macOS Keychain, Windows Credential Manager, or Linux Secret Service)—never in `~/.bizagent/config.json`, SQLite, or logs.
3. **On startup, the Go CLI pings `localhost:<port>/v1/health` (or the POSIX Unix socket `/v1/health`):**
   - When the user runs `bizagent tui` or `bizagent run`, the Go CLI reads `~/.bizagent/daemon.json` and sends a health probe to `http://127.0.0.1:<port>/v1/health` (or `~/.bizagent/run/daemon.sock` on Linux/macOS).
   - **If the PydanticAI daemon isn't running**, the Go CLI automatically starts it detached in the background (**via `uvx`, Docker, or a bundled `bizagent-daemon` binary**), polls `/v1/health` until ready, pushes the OS keyring API key into daemon RAM over authenticated local IPC (`POST /v1/config/credentials`), and then opens the Bubble Tea TUI.

```mermaid
sequenceDiagram
    participant U as User
    participant CLI as Go CLI (bizagent)
    participant KR as OS Keyring
    participant D as Python PydanticAI Daemon

    U->>CLI: Install single Go binary (brew / scoop / winget)
    U->>CLI: bizagent init
    CLI->>KR: Save BYOK API key securely
    CLI-->>U: Saved ~/.bizagent/config.json (no secrets)

    U->>CLI: bizagent tui
    CLI->>D: GET localhost:<port>/v1/health (via daemon.json)
    alt Daemon not running
        CLI->>D: Auto-start detached in background (uvx / docker / bundled binary)
        loop Until healthy
            CLI->>D: GET /v1/health
        end
        D-->>CLI: 200 OK (healthy)
    end
    CLI->>KR: Read BYOK API key
    CLI->>D: POST /v1/config/credentials (in-memory only)
    CLI-->>U: Open Bubble Tea TUI
```

---

## 2. Daemon Distribution Modes (`uvx`, Docker, or Bundled Binary)

Because end users install only the Go `bizagent` binary, choose (or ship all three of) these companion daemon packaging strategies so background auto-start works across every user environment:

| Mode | Best For | User Requirement | How Go CLI Starts Daemon |
| :--- | :--- | :--- | :--- |
| **`uvx` (PyPI / Git)** | Developers & macOS/Linux/Windows power users | [`uv`](https://docs.astral.sh/uv/) on `PATH` | `uvx --from bizagent-daemon==<ver> bizagent-daemon --home <dir> --workspace <cwd>` |
| **Docker (GHCR)** | Teams standardizing on containers & sandboxed execution | Running Docker Engine | `docker run -d --rm -p 127.0.0.1:<port>:8765 -v <home>:/home/bizagent/.bizagent -v <cwd>:/workspace ghcr.io/rayen-said/bizagent-daemon:<ver>` |
| **Bundled Binary** | Offline / air-gapped machines & zero-prerequisite installs | None (self-contained) | Executes sibling `bizagent-daemon` / `bizagent-daemon.exe` packaged in the GoReleaser archive alongside `bizagent` |

> **Current repo launcher (`cli/internal/daemon/manager.go`):** Today `EnsureRunning` probes `~/.bizagent/daemon.json` -> `GET /v1/health`, propagates `--workspace <cwd>`, and launches either `agent/.venv/.../bizagent-daemon` or `uv run --directory <agentDir> bizagent-daemon` as an OS-detached background process (`DETACHED_PROCESS` on Windows, `Setsid` on POSIX). When distributing standalone binaries via Homebrew/Scoop/WinGet without a cloned repo, publish the companion daemon via **Step 4** below so `uvx`, Docker, or a frozen `bizagent-daemon` binary is immediately available.

---

## 3. Step-by-Step Release Checklist

### Step 1: Pre-Release Quality & Verification Gate

Ensure `main` is clean and every Python test, Go test (including live Phase 1–3 E2E acceptance suites), and VHS tape passes before cutting a tag.

**Windows (PowerShell):**
```powershell
# 1. Run full Python daemon & contract suite (50+ tests)
Push-Location agent
uv sync
uv run pytest -v
Pop-Location

# 2. Run full Go CLI, TUI & cross-track E2E acceptance suite
Push-Location cli
go mod tidy
go test -v -count=1 ./...
Pop-Location

# 3. Validate Charm VHS demo scripts (re-render GIFs if TUI changed)
vhs validate demos/01_onboarding.tape demos/02_bank_csv_summary.tape demos/03_hitl_and_headless.tape

# 4. Verify clean git tree
git status -s
```

**macOS / Linux:**
```bash
(cd agent && uv sync && uv run pytest -v)
(cd cli && go mod tidy && go test -v -count=1 ./...)
vhs validate demos/01_onboarding.tape demos/02_bank_csv_summary.tape demos/03_hitl_and_headless.tape
git status -s
```

Confirm:
- `cli/internal/version/version.go` declares `var Version = "0.1.0-dev"` (so GoReleaser `-ldflags -X github.com/hermes/bizagent/cli/internal/version.Version={{.Version}}` injects the exact release tag).
- `agent/pyproject.toml` `version` matches the upcoming SemVer tag (e.g., `0.1.0`).

---

### Step 2: One-Time Package-Manager & Secret Setup

To publish directly to **Homebrew**, **Scoop**, **WinGet**, **PyPI**, and **GHCR**, perform this one-time setup on GitHub:

1. **Create companion distribution repositories** under `https://github.com/rayen-said`:
   - `rayen-said/homebrew-tap` (public repo with an initial `README.md`) — enables `brew tap rayen-said/tap && brew install bizagent`.
   - `rayen-said/scoop-bucket` (public repo with an initial `README.md`) — enables `scoop bucket add rayen-said https://github.com/rayen-said/scoop-bucket && scoop install bizagent`.
   - Fork `microsoft/winget-pkgs` into `rayen-said/winget-pkgs` — enables automated WinGet PRs for `winget install --id RayenSaid.BizAgent -e`.

2. **Add repository secrets** in `https://github.com/rayen-said/Bizagent/settings/secrets/actions`:
   - `PACKAGE_MANAGER_TOKEN`: GitHub Fine-Grained PAT with **Contents: Read and Write** on `rayen-said/homebrew-tap`, `rayen-said/scoop-bucket`, and **Pull Requests + Contents: Read and Write** on `rayen-said/winget-pkgs`.
   - `PYPI_API_TOKEN`: PyPI token (or configure PyPI Trusted Publishing OIDC for `rayen-said/Bizagent`).
   - `GITHUB_TOKEN`: Provided automatically by GitHub Actions (used for GitHub Releases and GHCR).

3. **Enable Homebrew, Scoop, and WinGet publishers in `.goreleaser.yaml`:**
   Append the following publishers to `.goreleaser.yaml` once the tap/bucket repos exist:

```yaml
brews:
  - name: bizagent
    ids:
      - bizagent-release
    homepage: https://github.com/rayen-said/Bizagent
    description: Terminal-native Small-Business Operations CLI AI Agent
    license: MIT
    repository:
      owner: rayen-said
      name: homebrew-tap
      token: "{{ .Env.PACKAGE_MANAGER_TOKEN }}"
    install: |
      bin.install "bizagent"
    test: |
      system "#{bin}/bizagent", "--version"

scoops:
  - name: bizagent
    ids:
      - bizagent-release
    homepage: https://github.com/rayen-said/Bizagent
    description: Terminal-native Small-Business Operations CLI AI Agent
    license: MIT
    repository:
      owner: rayen-said
      name: scoop-bucket
      token: "{{ .Env.PACKAGE_MANAGER_TOKEN }}"

winget:
  - name: bizagent
    publisher: RayenSaid
    package_identifier: RayenSaid.BizAgent
    short_description: Terminal-native Small-Business Operations CLI AI Agent
    homepage: https://github.com/rayen-said/Bizagent
    license: MIT
    ids:
      - bizagent-release
    repository:
      owner: rayen-said
      name: winget-pkgs
      branch: "bizagent-{{.Version}}"
      token: "{{ .Env.PACKAGE_MANAGER_TOKEN }}"
      pull_request:
        enabled: true
        base:
          owner: microsoft
          name: winget-pkgs
          branch: master
```

---

### Step 3: Local Dry-Run Snapshot Build

Always run a snapshot release locally before pushing a tag to confirm all 6 OS/arch binaries and archives compile cleanly:

```bash
goreleaser release --snapshot --clean
```

Inspect `dist/`:
- 6 platform archives (`linux`, `darwin`, `windows` × `amd64`, `arm64`)
- `dist/checksums.txt` (SHA-256)
- Verify the native binary prints the snapshot version:
  ```powershell
  .\dist\bizagent-cli_windows_amd64_v1\bizagent.exe --version
  ```

---

### Step 4: Publish Companion PydanticAI Daemon Artifacts

Publish the daemon backend matching the release version `v0.1.0` so the standalone Go CLI can auto-start it on demand:

#### Option A — Publish to PyPI for `uvx` Auto-Start (Recommended)
```bash
cd agent
uv build
uv publish --token "$PYPI_API_TOKEN"
```
Verify zero-install launch:
```bash
uvx --from bizagent-daemon==0.1.0 bizagent-daemon --help
```

#### Option B — Publish Container Images to GHCR for Docker Auto-Start & Sandbox
```bash
# Login to GitHub Container Registry
echo "$GITHUB_TOKEN" | docker login ghcr.io -u rayen-said --password-stdin

# Build & push the hardened Python sandbox image (used by run_python_sandbox)
docker buildx build \
  --platform linux/amd64,linux/arm64 \
  -f agent/Dockerfile.sandbox \
  -t ghcr.io/rayen-said/bizagent-sandbox:0.1.0 \
  -t ghcr.io/rayen-said/bizagent-sandbox:latest \
  --push agent/
```
*(If offering Docker-hosted daemon startup, build and push a companion `ghcr.io/rayen-said/bizagent-daemon:0.1.0` image exposing `bizagent-daemon`.)*

#### Option C — Freeze Standalone Bundled Daemon Binary (Air-Gapped Releases)
```bash
cd agent
uv run --with pyinstaller pyinstaller \
  --onefile \
  --name bizagent-daemon \
  bizagent/server.py
```
Include `dist/bizagent-daemon` (or `bizagent-daemon.exe`) alongside the Go `bizagent` binary in the release archive so the CLI can start the sibling executable without Python or Docker installed.

---

### Step 5: Tag & Cut the Official GitHub Release

Ensure your git remote points to `https://github.com/rayen-said/Bizagent.git`:

```bash
# Configure origin if not already set
git remote -v
# If missing:
git remote add origin https://github.com/rayen-said/Bizagent.git

# Push latest main
git push -u origin main

# Create and push an annotated SemVer tag
git tag -a v0.1.0 -m "Release v0.1.0"
git push origin v0.1.0
```

If releasing **manually from your workstation** (instead of GitHub Actions in Step 6):
```bash
export GITHUB_TOKEN="<your-github-token>"
export PACKAGE_MANAGER_TOKEN="<your-tap-and-bucket-token>"
goreleaser release --clean
```

---

### Step 6: Automated GitHub Actions Pipeline (`.github/workflows/release.yml`)

To automate Steps 4 and 5 whenever you push a `v*` tag, add `.github/workflows/release.yml`:

```yaml
name: Release

on:
  push:
    tags:
      - "v*"

permissions:
  contents: write
  packages: write

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: cli/go.mod
      - uses: astral-sh/setup-uv@v5
      - name: Run Python tests
        working-directory: agent
        run: uv sync && uv run pytest -v
      - name: Run Go tests
        working-directory: cli
        run: go test -count=1 ./...

  publish-daemon-pypi:
    needs: test
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: astral-sh/setup-uv@v5
      - name: Build and publish agent wheel to PyPI
        working-directory: agent
        env:
          UV_PUBLISH_TOKEN: ${{ secrets.PYPI_API_TOKEN }}
        run: |
          uv build
          uv publish

  publish-sandbox-image:
    needs: test
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: docker/setup-qemu-action@v3
      - uses: docker/setup-buildx-action@v3
      - uses: docker/login-action@v3
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ secrets.GITHUB_TOKEN }}
      - uses: docker/build-push-action@v6
        with:
          context: agent
          file: agent/Dockerfile.sandbox
          platforms: linux/amd64,linux/arm64
          push: true
          tags: |
            ghcr.io/rayen-said/bizagent-sandbox:${{ github.ref_name }}
            ghcr.io/rayen-said/bizagent-sandbox:latest

  goreleaser:
    needs: [publish-daemon-pypi, publish-sandbox-image]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v5
        with:
          go-version-file: cli/go.mod
      - uses: goreleaser/goreleaser-action@v6
        with:
          distribution: goreleaser
          version: "~> v2"
          args: release --clean
        env:
          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}
          PACKAGE_MANAGER_TOKEN: ${{ secrets.PACKAGE_MANAGER_TOKEN }}
```

---

### Step 7: Post-Release End-User Smoke Test

Verify the published release on a clean machine (or temporary `BIZAGENT_HOME`) following the exact end-user flow:

1. **Install only the Go binary (`bizagent`)** via Homebrew (`brew install rayen-said/tap/bizagent`), Scoop (`scoop install bizagent`), WinGet (`winget install --id RayenSaid.BizAgent -e`), or by downloading the release binary and verifying SHA-256 against `checksums.txt`.
2. **Verify version:**
   ```bash
   bizagent --version
   ```
3. **Run BYOK onboarding (OS keyring storage):**
   ```bash
   bizagent init
   ```
   Confirm `~/.bizagent/config.json` contains **zero** API key fields and the key is stored in the OS keyring.
4. **Verify automatic `/v1/health` check & background daemon startup:**
   ```bash
   bizagent tui
   ```
   Confirm the Go CLI detects no running daemon, automatically starts the PydanticAI daemon in the background (via `uvx`, Docker, or bundled binary), passes `/v1/health`, and opens the Bubble Tea TUI.
5. **Verify headless cron mode & daemon status:**
   ```bash
   bizagent daemon status --json
   bizagent run --headless --json "Summarize ./demos/fixtures/sample_bank_december.csv"
   bizagent daemon stop
   ```

---

## 4. Hotfixes, Rollbacks & Release Troubleshooting

- **Shipping a fix after public announcement:** Never overwrite a published tag that Homebrew/Scoop/WinGet checksums already reference. Fix on `main` and cut the next patch version (`v0.1.1`).
- **Aborting a broken unpublished tag:**
  ```bash
  git tag -d v0.1.0
  git push origin :refs/tags/v0.1.0
  ```
  Delete the draft/broken release in GitHub Releases, fix the issue, and re-tag.
- **Daemon failed to become healthy on startup:** Inspect `~/.bizagent/daemon.log` for Python/`uvx`/Docker startup errors and remove any stale `~/.bizagent/daemon.json` via `bizagent daemon stop --force`.
- **OS Keyring access errors on headless Linux:** Ensure `gnome-keyring` / `libsecret` is unlocked, or configure local `ollama` (`bizagent init --provider ollama`) which requires no API key.
