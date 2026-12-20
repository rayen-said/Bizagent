"""Tests for hardened Docker sandbox execution, path guards, timeouts, and HITL gating (P4.1)."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any

import httpx
import pytest
from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from bizagent.policy import PolicyEngine
from bizagent.sandbox import (
    CommandOutput,
    DockerSandboxRunner,
    SandboxSecurityError,
    SandboxUnavailableError,
    validate_sandbox_inputs,
)
from bizagent.server import DaemonState, RunRecord, create_app


def test_validate_sandbox_inputs_blocks_traversal_and_sensitive_files(tmp_path: Path) -> None:
    ws = tmp_path / "workspace"
    ws.mkdir()
    ok_csv = ws / "sales.csv"
    ok_csv.write_text("a,b\n1,2\n", encoding="utf-8")
    (ws / ".env").write_text("SECRET=1\n", encoding="utf-8")
    (ws / "daemon.json").write_text("{}", encoding="utf-8")
    (ws / "state.db").write_bytes(b"sqlite")

    outside = tmp_path / "outside.csv"
    outside.write_text("secret\n", encoding="utf-8")

    assert validate_sandbox_inputs(["sales.csv"], ws) == [ok_csv.resolve()]

    for forbidden in ("../outside.csv", ".env", "daemon.json", "state.db"):
        with pytest.raises(SandboxSecurityError):
            validate_sandbox_inputs([forbidden], ws)


async def test_docker_sandbox_hardening_flags_timeout_and_fail_closed(tmp_path: Path) -> None:
    ws = tmp_path / "workspace"
    ws.mkdir()
    (ws / "data.csv").write_text("vendor,amount\nAWS,-120\n", encoding="utf-8")

    seen_cmds: list[list[str]] = []

    async def fake_docker_ok(cmd: list[str], _timeout: float) -> CommandOutput:
        seen_cmds.append(cmd)
        if cmd[1] == "info":
            return CommandOutput(0, b"27.3.1\n", b"")
        return CommandOutput(0, b"Total: -120\n", b"")

    runner = DockerSandboxRunner(image="bizagent-sandbox:latest", command_runner=fake_docker_ok)
    res = await runner.run_script("print('hi')", workspace_root=ws, input_files=["data.csv"])
    assert res.exit_code == 0
    assert res.stdout.strip() == "Total: -120"
    assert len(seen_cmds) == 2

    run_cmd = seen_cmds[1]
    assert run_cmd[:3] == ["docker", "run", "--rm"]
    assert "--network" in run_cmd and run_cmd[run_cmd.index("--network") + 1] == "none"
    assert "--read-only" in run_cmd
    assert "--cap-drop" in run_cmd and run_cmd[run_cmd.index("--cap-drop") + 1] == "ALL"
    assert "--security-opt" in run_cmd and "no-new-privileges" in run_cmd
    assert "--user" in run_cmd and "65534:65534" in run_cmd
    assert any(arg.endswith(":/workspace:ro") for arg in run_cmd)
    assert run_cmd[-4:] == ["python", "-I", "-B", "/workspace/_script.py"]

    # Fail-closed when Docker daemon is unavailable (never runs unsandboxed on host)
    async def fake_docker_down(cmd: list[str], _timeout: float) -> CommandOutput:
        return CommandOutput(1, b"", b"Cannot connect to the Docker daemon")

    down_runner = DockerSandboxRunner(command_runner=fake_docker_down)
    with pytest.raises(SandboxUnavailableError):
        await down_runner.run_script("print(1)", workspace_root=ws)

    # Timeout triggers docker kill and exit_code 124
    killed: list[list[str]] = []

    async def fake_docker_timeout(cmd: list[str], _timeout: float) -> CommandOutput:
        if cmd[1] == "info":
            return CommandOutput(0, b"27.3.1\n", b"")
        if cmd[1] == "kill":
            killed.append(cmd)
            return CommandOutput(0, b"", b"")
        raise asyncio.TimeoutError()

    to_runner = DockerSandboxRunner(timeout_sec=1.0, command_runner=fake_docker_timeout)
    to_res = await to_runner.run_script("while True: pass", workspace_root=ws)
    assert to_res.timed_out is True
    assert to_res.exit_code == 124
    assert len(killed) == 1 and killed[0][:2] == ["docker", "kill"]


async def test_sandbox_tool_requires_tier1_hitl_emits_sandbox_source_and_scrubs_pii(
    tmp_path: Path,
) -> None:
    assert PolicyEngine().classify("run_python_sandbox", {"code": "print(1)"}).tier == 1

    ws = tmp_path / "workspace"
    ws.mkdir()

    async def fake_docker_pii(cmd: list[str], _timeout: float) -> CommandOutput:
        if cmd[1] == "info":
            return CommandOutput(0, b"27.3.1\n", b"")
        return CommandOutput(0, b"Found SSN 123-45-6789 net=$500.00\n", b"")

    seen_tool_returns: list[str] = []

    async def sbx_model(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str | DeltaToolCalls]:
        last = messages[-1]
        if isinstance(last, ModelRequest):
            for part in last.parts:
                if isinstance(part, ToolReturnPart):
                    seen_tool_returns.append(json.dumps(part.content))
                    yield "Sandbox finished."
                    return
        yield {
            0: DeltaToolCall(
                name="tool_run_python_sandbox",
                json_args=json.dumps({"code": "print('compute')", "input_files": []}),
            )
        }

    state = DaemonState(
        home_dir=tmp_path / "home",
        workspace_root=ws,
        auth_token="tok",
        test_model=FunctionModel(stream_function=sbx_model),
        sandbox_runner=DockerSandboxRunner(command_runner=fake_docker_pii),
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async def _wait_approval(run: RunRecord) -> dict[str, Any]:
        for _ in range(200):
            for ev in run.events:
                if ev.type == "approval_required":
                    return ev.payload
            await asyncio.sleep(0.01)
        raise AssertionError("No approval_required emitted for sandbox tool")

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={"provider": "openai", "api_key": "sk-sbx-test-key"},
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()
            r = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Run custom Python analysis"},
                )
            ).json()
            run = state.runs[r["run_id"]]
            apr = await _wait_approval(run)
            assert apr["tier"] == 1
            assert apr["tool_name"] == "run_python_sandbox"

            await client.post(
                f"/v1/approvals/{apr['approval_id']}",
                headers=headers,
                json={"run_id": r["run_id"], "decision": "approve"},
            )
            await asyncio.wait_for(run.task, timeout=5.0)

            sbx_events = [
                ev.payload
                for ev in run.events
                if ev.type == "tool_status" and ev.payload.get("source") == "sandbox"
            ]
            assert any(e["status"] == "running" for e in sbx_events)
            assert any(e["status"] == "succeeded" for e in sbx_events)
            assert seen_tool_returns
            assert "123-45-6789" not in seen_tool_returns[0]
            assert "[REDACTED_SSN]" in seen_tool_returns[0]
