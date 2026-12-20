"""Tests for pre-call expensive-call warnings and strict projected daily/monthly spend cutoffs (P4.2)."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
from pydantic_ai.messages import ModelMessage
from pydantic_ai.models.function import AgentInfo, FunctionModel

from bizagent.server import DaemonState, create_app


async def test_pre_call_expensive_call_warning_emitted_before_run_started(tmp_path: Path) -> None:
    async def ok_model(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str]:
        yield "Reconciliation done."

    state = DaemonState(
        home_dir=tmp_path / "home",
        workspace_root=tmp_path,
        auth_token="tok",
        test_model=FunctionModel(stream_function=ok_model),
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # Configure gpt-4o (reasoning: $2.50/1M in, $10/1M out) with a low $0.05 daily cap ->
            # a large reconciliation prompt triggers a pre-call expensive warning (>25% of $0.05 = $0.0125)
            await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={
                    "provider": "openai",
                    "api_key": "sk-spend-warn-test",
                    "tier_fast_model": "gpt-4o-mini",
                    "tier_reasoning_model": "gpt-4o",
                    "daily_cap_usd": 0.50,
                    "monthly_cap_usd": 10.0,
                },
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()
            # ~32k input tokens + 4k expected output tokens on gpt-4o => ~$0.12 estimated (> $0.10 warning threshold)
            huge_prompt = "Reconcile ledger discrepancies: " + ("invoice line item detail " * 5000)

            r = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": huge_prompt, "tier_preference": "tier_reasoning"},
                )
            ).json()
            run = state.runs[r["run_id"]]
            await asyncio.wait_for(run.task, timeout=5.0)

            ev_types = [e.type for e in run.events]
            assert "spend_warning" in ev_types
            assert ev_types.index("spend_warning") < ev_types.index("run_started")
            warn = [e.payload for e in run.events if e.type == "spend_warning"][0]
            assert warn["severity"] == "warning"
            assert warn["period"] == "call"
            assert warn["estimated_call_cost_usd"] > 0


async def test_projected_over_cap_blocks_expensive_call_before_llm_invoked(tmp_path: Path) -> None:
    llm_invoked = False

    async def should_not_call(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str]:
        nonlocal llm_invoked
        llm_invoked = True
        yield "nope"

    state = DaemonState(
        home_dir=tmp_path / "home",
        workspace_root=tmp_path,
        auth_token="tok",
        test_model=FunctionModel(stream_function=should_not_call),
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={
                    "provider": "openai",
                    "api_key": "sk-cutoff-test",
                    "tier_reasoning_model": "gpt-4o",
                    "daily_cap_usd": 0.05,
                    "monthly_cap_usd": 10.0,
                },
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()
            # Pre-seed $0.04 of $0.05 daily cap -> remaining budget is only $0.01
            state.store.add_message(ses["session_id"], "assistant", "prior", cost_usd=0.04)

            r = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={
                        "prompt": "Audit discrepancies " + ("ledger row " * 2000),
                        "tier_preference": "tier_reasoning",
                    },
                )
            ).json()
            run = state.runs[r["run_id"]]
            await asyncio.wait_for(run.task, timeout=5.0)

            assert llm_invoked is False
            assert [e.type for e in run.events] == ["spend_warning", "run_failed"]
            assert run.events[0].payload["severity"] == "cutoff_blocked"
            assert run.events[1].payload["code"] == "SPEND_CAP_EXCEEDED"
