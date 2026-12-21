"""Tests for FastAPI local daemon endpoints, auth, daemon.json, and replayable SSE."""

from __future__ import annotations

import asyncio
import json
from pathlib import Path

import httpx
import pytest

from bizagent.schemas import (
    RunCompletedPayload,
    RunStartedPayload,
    RunUsageSummary,
    TextDeltaPayload,
)
from bizagent.server import DaemonState, RunRecord, create_app, validate_bind_host


def _parse_sse_frames(raw_text: str) -> list[dict[str, object]]:
    frames: list[dict[str, object]] = []
    for block in raw_text.strip().split("\n\n"):
        if not block.strip():
            continue
        frame: dict[str, object] = {}
        for line in block.splitlines():
            if line.startswith("id: "):
                frame["id"] = int(line[4:])
            elif line.startswith("event: "):
                frame["event"] = line[7:]
            elif line.startswith("data: "):
                frame["data"] = json.loads(line[6:])
        frames.append(frame)
    return frames


def test_validate_bind_host_rejects_external_interfaces() -> None:
    assert validate_bind_host("127.0.0.1") == "127.0.0.1"
    assert validate_bind_host("localhost") == "localhost"
    with pytest.raises(ValueError):
        validate_bind_host("0.0.0.0")
    with pytest.raises(ValueError):
        validate_bind_host("192.168.1.10")


async def test_auth_health_credentials_and_descriptor_lifecycle(tmp_path: Path) -> None:
    state = DaemonState(home_dir=tmp_path, auth_token="test-token-123")
    app = create_app(state)
    descriptor_path = tmp_path / "daemon.json"

    async with app.router.lifespan_context(app):
        assert descriptor_path.exists()
        descriptor = json.loads(descriptor_path.read_text(encoding="utf-8"))
        assert descriptor["auth_token"] == "test-token-123"
        assert descriptor["version"] == "1.0"

        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # Unauthorized rejected with standard ErrorEnvelope
            r_unauth = await client.get("/v1/health")
            assert r_unauth.status_code == 401
            assert r_unauth.json()["error"]["code"] == "UNAUTHORIZED"

            headers = {"Authorization": "Bearer test-token-123"}
            r_health = await client.get("/v1/health", headers=headers)
            assert r_health.status_code == 200
            body = r_health.json()
            assert body["status"] == "ok"
            assert body["provider_configured"] is False

            # Starting run before configuring credentials returns 422
            s_resp = await client.post("/v1/sessions", headers=headers, json={"title": "Q4"})
            assert s_resp.status_code == 201
            session_id = s_resp.json()["session_id"]

            r_no_creds = await client.post(
                f"/v1/sessions/{session_id}/runs",
                headers=headers,
                json={"prompt": "Hello"},
            )
            assert r_no_creds.status_code == 422
            assert r_no_creds.json()["error"]["code"] == "PROVIDER_NOT_CONFIGURED"

            # Configure credentials in memory only
            c_resp = await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={
                    "provider": "openai",
                    "api_key": "sk-memory-only-secret",
                    "daily_cap_usd": 7.5,
                    "monthly_cap_usd": 75.0,
                },
            )
            assert c_resp.status_code == 200
            assert c_resp.json()["tier_fast_model"] == "gpt-4o-mini"

            # Verify API key is never written to daemon.json or any file in home_dir
            for p in tmp_path.rglob("*"):
                if p.is_file():
                    assert "sk-memory-only-secret" not in p.read_text(encoding="utf-8", errors="ignore")

    # Descriptor removed cleanly on shutdown
    assert not descriptor_path.exists()


async def test_sse_streaming_replay_and_disconnect_survival(tmp_path: Path) -> None:
    release_run = asyncio.Event()

    async def controlled_executor(st: DaemonState, run: RunRecord) -> None:
        await run.emit(
            "run_started",
            RunStartedPayload(provider="openai", model="gpt-4o-mini", tier="tier_fast").model_dump(),
        )
        await run.emit("text_delta", TextDeltaPayload(delta="Part 1. ").model_dump())
        await release_run.wait()
        await run.emit("text_delta", TextDeltaPayload(delta="Part 2.").model_dump())
        await run.emit(
            "run_completed",
            RunCompletedPayload(
                final_text="Part 1. Part 2.",
                usage_summary=RunUsageSummary(input_tokens=10, output_tokens=5, total_tokens=15),
            ).model_dump(),
        )

    state = DaemonState(
        home_dir=tmp_path,
        auth_token="tok",
        run_executor=controlled_executor,
        heartbeat_interval_sec=0.2,
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={"provider": "openai", "api_key": "sk-test"},
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()
            run_resp = await client.post(
                f"/v1/sessions/{ses['session_id']}/runs",
                headers=headers,
                json={"prompt": "Run background reconciliation"},
            )
            assert run_resp.status_code == 202
            run_id = run_resp.json()["run_id"]

            # Wait until first 2 events are buffered
            for _ in range(50):
                if len(state.runs[run_id].events) >= 2:
                    break
                await asyncio.sleep(0.01)

            # Daemon refuses non-forced shutdown while run is active
            busy_resp = await client.post(
                "/v1/daemon/shutdown", headers=headers, json={"force": False}
            )
            assert busy_resp.status_code == 409
            assert busy_resp.json()["error"]["code"] == "DAEMON_BUSY"

            # Release run so it finishes independently in background
            release_run.set()
            await asyncio.wait_for(state.runs[run_id].task, timeout=2.0)

            # Full replay from after_seq=0
            sse_full = await client.get(
                f"/v1/runs/{run_id}/events?after_seq=0", headers=headers
            )
            assert sse_full.status_code == 200
            assert "text/event-stream" in sse_full.headers["content-type"]
            frames = _parse_sse_frames(sse_full.text)
            assert [f["event"] for f in frames] == [
                "run_started",
                "text_delta",
                "text_delta",
                "run_completed",
            ]
            assert [f["id"] for f in frames] == [1, 2, 3, 4]

            # Partial replay via Last-Event-ID header
            sse_partial = await client.get(
                f"/v1/runs/{run_id}/events",
                headers={**headers, "Last-Event-ID": "2"},
            )
            partial_frames = _parse_sse_frames(sse_partial.text)
            assert [f["id"] for f in partial_frames] == [3, 4]


async def test_run_cancellation_and_forced_shutdown(tmp_path: Path) -> None:
    shutdown_called = False
    midflight_started = asyncio.Event()

    def _on_shutdown() -> None:
        nonlocal shutdown_called
        shutdown_called = True

    async def slow_executor(_st: DaemonState, run: RunRecord) -> None:
        await run.emit(
            "run_started",
            RunStartedPayload(provider="ollama", model="llama3.2", tier="tier_fast").model_dump(),
        )
        midflight_started.set()
        await asyncio.sleep(30)

    state = DaemonState(
        home_dir=tmp_path,
        auth_token="tok",
        run_executor=slow_executor,
        shutdown_callback=_on_shutdown,
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={"provider": "ollama"},
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()

            # 1) Immediate pre-start cancellation race
            run_id_fast = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Cancel immediately"},
                )
            ).json()["run_id"]
            cancel_fast = await client.post(f"/v1/runs/{run_id_fast}/cancel", headers=headers)
            assert cancel_fast.status_code == 200
            assert cancel_fast.json()["status"] == "cancelling"

            events_fast = await asyncio.wait_for(
                client.get(f"/v1/runs/{run_id_fast}/events?after_seq=0", headers=headers),
                timeout=3.0,
            )
            frames_fast = _parse_sse_frames(events_fast.text)
            assert frames_fast[-1]["event"] == "run_cancelled"

            # 2) Mid-flight cancellation
            midflight_started.clear()
            run_id = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Long job"},
                )
            ).json()["run_id"]
            await asyncio.wait_for(midflight_started.wait(), timeout=2.0)

            cancel_resp = await client.post(f"/v1/runs/{run_id}/cancel", headers=headers)
            assert cancel_resp.status_code == 200
            assert cancel_resp.json()["status"] == "cancelling"

            events_resp = await asyncio.wait_for(
                client.get(f"/v1/runs/{run_id}/events?after_seq=0", headers=headers),
                timeout=3.0,
            )
            frames = _parse_sse_frames(events_resp.text)
            assert [f["event"] for f in frames] == ["run_started", "run_cancelled"]

            shut_resp = await client.post(
                "/v1/daemon/shutdown", headers=headers, json={"force": False}
            )
            assert shut_resp.status_code == 200
            await asyncio.sleep(0.01)
            assert shutdown_called is True


async def test_universal_credentials_hot_switch_in_memory_without_disk_leak(tmp_path: Path) -> None:
    state = DaemonState(home_dir=tmp_path, auth_token="universal-tok")
    app = create_app(state)
    headers = {"Authorization": "Bearer universal-tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1) Configure Groq using new provider_id + adapter + base_url schema
            r1 = await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={
                    "provider_id": "groq",
                    "adapter": "openai_compatible",
                    "base_url": "https://api.groq.com/openai/v1",
                    "api_key": "gsk_super_secret_groq_key",
                    "tier_fast_model": "llama-3.1-8b-instant",
                    "tier_reasoning_model": "llama-3.3-70b-versatile",
                },
            )
            assert r1.status_code == 200
            b1 = r1.json()
            assert b1["provider_id"] == "groq"
            assert b1["provider"] == "groq"
            assert b1["adapter"] == "openai_compatible"
            assert b1["tier_fast_model"] == "llama-3.1-8b-instant"
            assert b1["tier_reasoning_model"] == "llama-3.3-70b-versatile"
            assert state.credentials is not None
            assert state.credentials.get_api_key() == "gsk_super_secret_groq_key"

            # 2) Hot-switch to OpenRouter without restarting daemon
            r2 = await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={
                    "provider_id": "openrouter",
                    "adapter": "openai_compatible",
                    "base_url": "https://openrouter.ai/api/v1",
                    "api_key": "sk-or-super-secret-router-key",
                    "tier_fast_model": "google/gemini-2.5-flash",
                    "tier_reasoning_model": "anthropic/claude-3.7-sonnet",
                },
            )
            assert r2.status_code == 200
            assert r2.json()["provider_id"] == "openrouter"

            health = (await client.get("/v1/health", headers=headers)).json()
            assert health["provider"] == "openrouter"
            assert health["adapter"] == "openai_compatible"
            assert health["models"]["tier_fast"] == "google/gemini-2.5-flash"
            assert health["models"]["tier_reasoning"] == "anthropic/claude-3.7-sonnet"

            # 3) Verify neither secret was ever written to disk
            for p in tmp_path.rglob("*"):
                if p.is_file():
                    content = p.read_text(encoding="utf-8", errors="ignore")
                    assert "gsk_super_secret_groq_key" not in content
                    assert "sk-or-super-secret-router-key" not in content
