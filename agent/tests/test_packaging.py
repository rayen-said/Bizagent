"""Packaging and installer verification tests for GoReleaser, Docker sandbox, and scripts/install.ps1 (P4.3)."""

from __future__ import annotations

import os
import subprocess
from pathlib import Path

import yaml

REPO_ROOT = Path(__file__).resolve().parents[2]


def test_goreleaser_config_is_valid_v2_with_all_targets() -> None:
    cfg_path = REPO_ROOT / ".goreleaser.yaml"
    assert cfg_path.exists()
    data = yaml.safe_load(cfg_path.read_text(encoding="utf-8"))
    assert data["version"] == 2
    assert data["project_name"] == "bizagent"

    builds = data["builds"]
    assert len(builds) == 1
    cli_build = builds[0]
    assert cli_build["dir"] == "cli"
    assert cli_build["main"] == "./cmd/bizagent"
    assert "CGO_ENABLED=0" in cli_build["env"]
    assert set(cli_build["goos"]) == {"linux", "darwin", "windows"}
    assert set(cli_build["goarch"]) == {"amd64", "arm64"}
    assert any("version.Version=" in flag for flag in cli_build["ldflags"])

    assert (REPO_ROOT / "agent" / "Dockerfile.sandbox").exists()
    assert (REPO_ROOT / "scripts" / "install.sh").exists()
    install_ps1 = REPO_ROOT / "scripts" / "install-dev.ps1"
    if not install_ps1.exists():
        install_ps1 = REPO_ROOT / "scripts" / "install.ps1"
    assert install_ps1.exists()
    assert (REPO_ROOT / "README.md").exists()


def test_windows_installer_script_builds_cli_and_wrappers(tmp_path: Path) -> None:
    if os.name != "nt":
        return
    install_ps1 = REPO_ROOT / "scripts" / "install-dev.ps1"
    if not install_ps1.exists():
        install_ps1 = REPO_ROOT / "scripts" / "install.ps1"
    prefix = tmp_path / "bizagent-prefix"

    res = subprocess.run(
        [
            "powershell",
            "-NoProfile",
            "-ExecutionPolicy",
            "Bypass",
            "-File",
            str(install_ps1),
            "-Prefix",
            str(prefix),
            "-SkipPythonSync",
        ],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert res.returncode == 0, f"install.ps1 failed:\nSTDOUT:\n{res.stdout}\nSTDERR:\n{res.stderr}"

    biz_exe = prefix / "bin" / "bizagent.exe"
    cli_cmd = prefix / "bin" / "bizagent.cmd"
    daemon_cmd = prefix / "bin" / "bizagent-daemon.cmd"
    assert biz_exe.exists()
    assert cli_cmd.exists()
    assert daemon_cmd.exists()

    ver = subprocess.run(
        [str(biz_exe), "--version"],
        capture_output=True,
        text=True,
        timeout=10,
        check=False,
    )
    assert ver.returncode == 0
    assert any(v in ver.stdout for v in ("0.3.1", "0.3.0", "0.2.0", "0.1.0"))
