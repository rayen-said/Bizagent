<#
.SYNOPSIS
    Installs the bizagent Go CLI binary and configures the local Python PydanticAI daemon launcher on Windows.
.PARAMETER Prefix
    Installation prefix directory (default: $env:USERPROFILE\.bizagent).
.PARAMETER SkipPythonSync
    Skip running `uv sync` in agent/ (useful for dry-run / CI validation).
#>
[CmdletBinding()]
param(
    [string]$Prefix = (Join-Path $env:USERPROFILE ".bizagent"),
    [switch]$SkipPythonSync
)

$ErrorActionPreference = "Stop"

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$CliDir   = Join-Path $RepoRoot "cli"
$AgentDir = Join-Path $RepoRoot "agent"
$BinDir   = Join-Path $Prefix "bin"

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

# 1) Build Go CLI binary with CGO_ENABLED=0
$BizExe = Join-Path $BinDir "bizagent.exe"
Write-Host "Building bizagent CLI -> $BizExe"
Push-Location $CliDir
try {
    $env:CGO_ENABLED = "0"
    go build -ldflags "-s -w" -o $BizExe ./cmd/bizagent
    if ($LASTEXITCODE -ne 0) {
        throw "go build failed with exit code $LASTEXITCODE"
    }
} finally {
    Pop-Location
}

# 2) Sync local Python PydanticAI daemon environment with uv
if (-not $SkipPythonSync) {
    $uvExe = Get-Command uv -ErrorAction SilentlyContinue
    if (-not $uvExe) {
        $candidate = Join-Path $env:USERPROFILE ".local\bin\uv.exe"
        if (Test-Path $candidate) {
            $uvExe = Get-Item $candidate
        }
    }
    if (-not $uvExe) {
        throw "uv is required to install the local Python daemon. Install via: irm https://astral.sh/uv/install.ps1 | iex"
    }

    Write-Host "Syncing local Python daemon environment in $AgentDir..."
    Push-Location $AgentDir
    try {
        & $uvExe.FullName sync --frozen --no-dev
        if ($LASTEXITCODE -ne 0) {
            throw "uv sync failed with exit code $LASTEXITCODE"
        }
    } finally {
        Pop-Location
    }
}

# 3) Write launcher wrappers binding BIZAGENT_AGENT_DIR to the installed agent directory
$DaemonLauncher = Join-Path $BinDir "bizagent-daemon.cmd"
$VenvDaemon = Join-Path $AgentDir ".venv\Scripts\bizagent-daemon.exe"
@"
@echo off
setlocal
set "BIZAGENT_AGENT_DIR=$AgentDir"
if exist "$VenvDaemon" (
    "$VenvDaemon" %*
) else (
    uv run --directory "$AgentDir" bizagent-daemon %*
)
"@ | Set-Content -Encoding ASCII -Path $DaemonLauncher

$CliLauncher = Join-Path $BinDir "bizagent.cmd"
@"
@echo off
setlocal
set "BIZAGENT_AGENT_DIR=$AgentDir"
"$BizExe" %*
"@ | Set-Content -Encoding ASCII -Path $CliLauncher

Write-Host ""
Write-Host "Installation complete!"
Write-Host "  CLI binary:      $BizExe"
Write-Host "  CLI wrapper:     $CliLauncher"
Write-Host "  Daemon launcher: $DaemonLauncher"
Write-Host ""
Write-Host "Add '$BinDir' to your User PATH, then run:"
Write-Host "  bizagent init"
Write-Host "  bizagent tui"
