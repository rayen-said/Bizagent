"""Tests for automatic tier_fast vs tier_reasoning BYOK routing (B3.4)."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
from pydantic_ai.messages import ModelMessage
from pydantic_ai.models.function import AgentInfo, FunctionModel

from bizagent.router import classify_task_tier
from bizagent.server import DaemonState, create_app


def test_classify_task_tier_extraction_vs_reasoning() -> None:
    d_csv = classify_task_tier("auto", "Extract and summarize bank_december.csv", ["bank_december.csv"])
    assert d_csv.tier == "tier_fast"
    assert d_csv.task_category == "extraction"

    d_pdf = classify_task_tier("auto", "Parse line items from invoice_1042.pdf")
    assert d_pdf.tier == "tier_fast"
    assert d_pdf.task_category == "extraction"

    d_rec = classify_task_tier(
        "auto", "Reconcile bank_december.csv against QuickBooks and investigate discrepancies"
    )
    assert d_rec.tier == "tier_reasoning"
    assert d_rec.task_category == "reasoning"

    d_multi = classify_task_tier("auto", "Compare these two reports", ["a.csv", "b.csv"])
    assert d_multi.tier == "tier_reasoning"

    d_exp = classify_task_tier("tier_fast", "Audit fraud anomalies across Q4")
    assert d_exp.tier == "tier_fast"
    assert d_exp.task_category == "explicit"


async def test_daemon_routes_extraction_to_tier_fast_and_reconciliation_to_tier_reasoning(
    tmp_path: Path,
) -> None:
    async def simple_model(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str]:
        yield "ok"

    state = DaemonState(
        home_dir=tmp_path / "home",
        workspace_root=tmp_path,
        auth_token="tok",
        test_model=FunctionModel(stream_function=simple_model),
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
                    "api_key": "sk-route-test-key",
                    "tier_fast_model": "gpt-4o-mini",
                    "tier_reasoning_model": "gpt-4o",
                },
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()

            # Extraction prompt -> tier_fast (gpt-4o-mini)
            r_fast = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Extract totals from bank.csv", "tier_preference": "auto"},
                )
            ).json()
            run_fast = state.runs[r_fast["run_id"]]
            await asyncio.wait_for(run_fast.task, timeout=5.0)
            started_fast = [e.payload for e in run_fast.events if e.type == "run_started"][0]
            assert started_fast["tier"] == "tier_fast"
            assert started_fast["model"] == "gpt-4o-mini"

            # Reconciliation discrepancy prompt -> tier_reasoning (gpt-4o)
            r_deep = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={
                        "prompt": "Reconcile Q4 ledger discrepancies and forecast Q1 cashflow",
                        "tier_preference": "auto",
                    },
                )
            ).json()
            run_deep = state.runs[r_deep["run_id"]]
            await asyncio.wait_for(run_deep.task, timeout=5.0)
            started_deep = [e.payload for e in run_deep.events if e.type == "run_started"][0]
            assert started_deep["tier"] == "tier_reasoning"
            assert started_deep["model"] == "gpt-4o"
