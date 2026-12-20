"""Hardened Docker sandbox execution for dynamic Python data scripts (P4.1)."""

from __future__ import annotations

import asyncio
import os
import shutil
import tempfile
import time
import uuid
from collections.abc import Awaitable, Callable, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

DEFAULT_SANDBOX_IMAGE = "python:3.14-slim"
DEFAULT_TIMEOUT_SEC = 30.0
DEFAULT_MAX_OUTPUT_BYTES = 32_768

_FORBIDDEN_FILENAMES: frozenset[str] = frozenset(
    {
        "daemon.json",
        "config.json",
        "state.db",
        "state.db-wal",
        "state.db-shm",
        "mcp_servers.json",
        "policy.json",
    }
)


class SandboxUnavailableError(RuntimeError):
    """Raised when Docker daemon is unavailable; dynamic scripts fail closed and never run on host."""


class SandboxSecurityError(PermissionError):
    """Raised when a script requests forbidden or out-of-workspace input files."""


@dataclass
class SandboxExecutionResult:
    """Captured output and telemetry from an ephemeral Docker sandbox run."""

    exit_code: int
    stdout: str
    stderr: str
    timed_out: bool
    duration_ms: int
    image: str
    truncated: bool = False

    def to_tool_dict(self) -> dict[str, Any]:
        return {
            "exit_code": self.exit_code,
            "stdout": self.stdout,
            "stderr": self.stderr,
            "timed_out": self.timed_out,
            "duration_ms": self.duration_ms,
            "image": self.image,
            "truncated": self.truncated,
        }


@dataclass
class CommandOutput:
    """Normalized subprocess result for injectable Docker command execution."""

    returncode: int
    stdout: bytes
    stderr: bytes


CommandRunner = Callable[[list[str], float], Awaitable[CommandOutput]]


async def _default_command_runner(cmd: list[str], timeout_sec: float) -> CommandOutput:
    proc = await asyncio.create_subprocess_exec(
        *cmd,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    try:
        stdout_b, stderr_b = await asyncio.wait_for(proc.communicate(), timeout=timeout_sec)
        return CommandOutput(
            returncode=int(proc.returncode or 0),
            stdout=stdout_b,
            stderr=stderr_b,
        )
    except asyncio.TimeoutError:
        proc.kill()
        await proc.wait()
        raise


def validate_sandbox_inputs(
    input_files: Sequence[str], workspace_root: Path
) -> list[Path]:
    """Validate that all requested data files stay strictly inside workspace_root and are non-sensitive."""
    resolved_root = workspace_root.resolve()
    validated: list[Path] = []
    seen: set[Path] = set()

    for raw in input_files:
        cleaned = str(raw).strip()
        if not cleaned:
            continue
        candidate = Path(cleaned)
        if not candidate.is_absolute():
            candidate = resolved_root / candidate
        resolved = candidate.resolve()

        # Block traversal outside workspace_root
        try:
            resolved.relative_to(resolved_root)
        except ValueError as exc:
            raise SandboxSecurityError(
                f"Sandbox input '{raw}' escapes workspace root '{resolved_root}'."
            ) from exc

        lower_name = resolved.name.lower()
        if lower_name in _FORBIDDEN_FILENAMES or lower_name.startswith(".env"):
            raise SandboxSecurityError(
                f"Access to sensitive file '{resolved.name}' is forbidden inside sandbox."
            )
        if not resolved.exists() or not resolved.is_file():
            raise FileNotFoundError(f"Sandbox input file not found: {raw}")

        if resolved not in seen:
            seen.add(resolved)
            validated.append(resolved)

    return validated


def _truncate_bytes(raw: bytes, max_bytes: int) -> tuple[str, bool]:
    if len(raw) <= max_bytes:
        return raw.decode("utf-8", errors="replace"), False
    text = raw[:max_bytes].decode("utf-8", errors="replace") + "\n...[truncated]"
    return text, True


class DockerSandboxRunner:
    """Executes dynamic Python data scripts inside an isolated, network-disabled Docker container."""

    def __init__(
        self,
        *,
        image: str | None = None,
        memory_limit: str = "256m",
        cpus: str = "1.0",
        pids_limit: int = 64,
        timeout_sec: float = DEFAULT_TIMEOUT_SEC,
        max_output_bytes: int = DEFAULT_MAX_OUTPUT_BYTES,
        docker_bin: str = "docker",
        command_runner: CommandRunner | None = None,
    ) -> None:
        self.image = image or os.environ.get("BIZAGENT_SANDBOX_IMAGE", DEFAULT_SANDBOX_IMAGE)
        self.memory_limit = memory_limit
        self.cpus = cpus
        self.pids_limit = pids_limit
        self.timeout_sec = float(timeout_sec)
        self.max_output_bytes = int(max_output_bytes)
        self.docker_bin = docker_bin
        self._runner = command_runner or _default_command_runner

    async def check_available(self) -> bool:
        """Return True iff the local Docker daemon responds to `docker info`."""
        try:
            res = await self._runner(
                [self.docker_bin, "info", "--format", "{{.ServerVersion}}"], 5.0
            )
            return res.returncode == 0 and bool(res.stdout.strip())
        except (FileNotFoundError, OSError, asyncio.TimeoutError):
            return False

    def build_docker_run_command(
        self, container_name: str, stage_dir: Path
    ) -> list[str]:
        """Build hardened `docker run` CLI flags enforcing zero network, read-only root, and non-root execution."""
        mount_src = str(stage_dir.resolve())
        return [
            self.docker_bin,
            "run",
            "--rm",
            "--name",
            container_name,
            "--network",
            "none",
            "--read-only",
            "--tmpfs",
            "/tmp:rw,noexec,nosuid,size=64m",
            "--memory",
            self.memory_limit,
            "--cpus",
            self.cpus,
            "--pids-limit",
            str(self.pids_limit),
            "--cap-drop",
            "ALL",
            "--security-opt",
            "no-new-privileges",
            "--user",
            "65534:65534",
            "--workdir",
            "/workspace",
            "-v",
            f"{mount_src}:/workspace:ro",
            self.image,
            "python",
            "-I",
            "-B",
            "/workspace/_script.py",
        ]

    async def run_script(
        self,
        code: str,
        *,
        workspace_root: Path,
        input_files: Sequence[str] = (),
        timeout_sec: float | None = None,
    ) -> SandboxExecutionResult:
        """Stage script + validated inputs read-only and run inside an ephemeral Docker container."""
        if not code or not code.strip():
            raise ValueError("Python script code must not be empty.")

        validated_files = validate_sandbox_inputs(input_files, workspace_root)

        if not await self.check_available():
            raise SandboxUnavailableError(
                "Docker daemon is not running or unavailable. Dynamic Python scripts require Docker sandbox isolation and will never execute unsandboxed on the host."
            )

        effective_timeout = float(timeout_sec if timeout_sec is not None else self.timeout_sec)
        container_name = f"bizagent-sbx-{uuid.uuid4().hex[:12]}"
        started = time.perf_counter()

        with tempfile.TemporaryDirectory(prefix="bizagent-sbx-") as tmp_dir:
            stage = Path(tmp_dir)
            (stage / "_script.py").write_text(code, encoding="utf-8")
            for src in validated_files:
                shutil.copy2(src, stage / src.name)

            cmd = self.build_docker_run_command(container_name, stage)
            try:
                out = await self._runner(cmd, effective_timeout)
                duration_ms = int((time.perf_counter() - started) * 1000)
                stdout_str, trunc_out = _truncate_bytes(out.stdout, self.max_output_bytes)
                stderr_str, trunc_err = _truncate_bytes(out.stderr, self.max_output_bytes)
                return SandboxExecutionResult(
                    exit_code=out.returncode,
                    stdout=stdout_str,
                    stderr=stderr_str,
                    timed_out=False,
                    duration_ms=duration_ms,
                    image=self.image,
                    truncated=trunc_out or trunc_err,
                )
            except asyncio.TimeoutError:
                # Best-effort kill of timed-out container
                try:
                    await self._runner([self.docker_bin, "kill", container_name], 5.0)
                except Exception:
                    pass
                duration_ms = int((time.perf_counter() - started) * 1000)
                return SandboxExecutionResult(
                    exit_code=124,
                    stdout="",
                    stderr=f"Sandbox execution timed out after {effective_timeout:.1f}s.",
                    timed_out=True,
                    duration_ms=duration_ms,
                    image=self.image,
                    truncated=False,
                )
