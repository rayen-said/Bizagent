"""Tests for layered dynamic profile.md hot-reload and secret scrubbing (B3.1)."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
from pydantic_ai.messages import ModelMessage, ModelRequest
from pydantic_ai.models.function import AgentInfo, FunctionModel

from bizagent.profile import load_dynamic_profile
from bizagent.server import DaemonState, create_app


def test_layered_profile_merging_and_secret_scrubbing(tmp_path: Path) -> None:
    home = tmp_path / "home"
    ws = tmp_path / "workspace"
    home.mkdir()
    ws.mkdir()

    (home / "profile.md").write_text(
        "Owner: Rayen Said\nAccidental key: sk-leakedProfileSecret123456\n",
        encoding="utf-8",
    )
    (ws / "profile.md").write_text(
        "Storefront: Northwind Roastery\nTax Rate: 8.25%\n",
        encoding="utf-8",
    )

    merged = load_dynamic_profile(home, ws)
    assert "Global Business Profile" in merged
    assert "Workspace Business Profile" in merged
    assert "Northwind Roastery" in merged
    assert "sk-leakedProfileSecret123456" not in merged
    assert "[REDACTED_SECRET]" in merged


async def test_profile_md_hot_reloads_without_daemon_restart(tmp_path: Path) -> None:
    home = tmp_path / "home"
    ws = tmp_path / "workspace"
    ws.mkdir()
    profile_file = ws / "profile.md"
    profile_file.write_text("Company: Version One Bakery\n", encoding="utf-8")

    captured_prompts: list[str] = []

    async def capture_fn(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str]:
        for msg in messages:
            if isinstance(msg, ModelRequest):
                for part in msg.parts:
                    if part.part_kind == "system-prompt":
                        captured_prompts.append(str(part.content))
        yield "ok"

    state = DaemonState(
        home_dir=home,
        workspace_root=ws,
        auth_token="tok",
        test_model=FunctionModel(stream_function=capture_fn),
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials", headers=headers, json={"provider": "ollama"}
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()

            r1 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Who am I?"},
                )
            ).json()
            await asyncio.wait_for(state.runs[r1["run_id"]].task, timeout=5.0)
            assert any("Version One Bakery" in p for p in captured_prompts)

            # Edit profile.md on disk without restarting daemon
            captured_prompts.clear()
            profile_file.write_text("Company: Version Two Roasters\n", encoding="utf-8")

            r2 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Who am I now?"},
                )
            ).json()
            await asyncio.wait_for(state.runs[r2["run_id"]].task, timeout=5.0)
            assert any("Version Two Roasters" in p for p in captured_prompts)
