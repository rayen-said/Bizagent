<#
.SYNOPSIS
    Downloads the latest bizagent Windows binary from GitHub Releases and configures the uvx daemon launcher.
#>
$ErrorActionPreference = "Stop"

$Repo   = "rayen-said/Bizagent"
$Prefix = Join-Path $env:USERPROFILE ".bizagent"
$BinDir = Join-Path $Prefix "bin"

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

# 1) Detect Windows architecture
$Arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    "AMD64" { "amd64" }
    "ARM64" { "arm64" }
    default { throw "Unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
}

# 2) Fetch latest release from GitHub
Write-Host "Fetching latest release for $Repo..."
$Release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ "User-Agent" = "bizagent-installer" }
$Tag     = $Release.tag_name
$Version = $Tag.TrimStart("v")

$Asset = $Release.assets | Where-Object {
    $_.name -match "(?i)windows" -and $_.name -match "(?i)($Arch|x86_64)" -and $_.name -match "\.zip$"
} | Select-Object -First 1

if (-not $Asset) {
    throw "No Windows ($Arch) .zip asset found in release $Tag."
}

# 3) Download and extract bizagent.exe
$TmpDir  = Join-Path $env:TEMP ("bizagent-install-" + [guid]::NewGuid().ToString("N"))
$ZipPath = Join-Path $TmpDir $Asset.name
$BizExe  = Join-Path $BinDir "bizagent.exe"

New-Item -ItemType Directory -Force -Path $TmpDir | Out-Null
try {
    Write-Host "Downloading $($Asset.name) ($Tag)..."
    Invoke-WebRequest -Uri $Asset.browser_download_url -OutFile $ZipPath
    Expand-Archive -Path $ZipPath -DestinationPath $TmpDir -Force

    $Exe = Get-ChildItem -Path $TmpDir -Filter "bizagent.exe" -Recurse | Select-Object -First 1
    if (-not $Exe) {
        throw "bizagent.exe not found inside $($Asset.name)."
    }
    Copy-Item -Path $Exe.FullName -Destination $BizExe -Force
} finally {
    Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
}

# 4) Verify uv / uvx is available for the PydanticAI daemon
$uvxExe = Get-Command uvx -ErrorAction SilentlyContinue
if (-not $uvxExe) {
    $candidate = Join-Path $env:USERPROFILE ".local\bin\uvx.exe"
    if (Test-Path $candidate) { $uvxExe = Get-Item $candidate }
}
if (-not $uvxExe) {
    Write-Warning "uv is not installed yet. Install it to run the Python daemon:"
    Write-Host "  irm https://astral.sh/uv/install.ps1 | iex"
}

# 5) Write uvx-backed daemon wrapper
$DaemonLauncher = Join-Path $BinDir "bizagent-daemon.cmd"
@"
@echo off
setlocal
uvx --from bizagent-daemon==$Version bizagent-daemon %*
"@ | Set-Content -Encoding ASCII -Path $DaemonLauncher

# 6) Add BinDir to User PATH automatically
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($UserPath -notlike "*$BinDir*") {
    [Environment]::SetEnvironmentVariable("Path", "$UserPath;$BinDir", "User")
    $env:Path = "$env:Path;$BinDir"
    Write-Host "Added $BinDir to your User PATH."
}

Write-Host ""
Write-Host "Installation complete ($Tag)!"
Write-Host "  CLI binary:      $BizExe"
Write-Host "  Daemon launcher: $DaemonLauncher"
Write-Host ""
Write-Host "Restart your terminal (or run now):"
Write-Host "  bizagent --version"
Write-Host "  bizagent init"
Write-Host "  bizagent tui"