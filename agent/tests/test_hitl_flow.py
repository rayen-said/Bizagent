"""Tests for HITL SSE approval_required pause/resume workflow (B2.2)."""

from __future__ import annotations

import asyncio
from pathlib import Path
from typing import Any

import httpx

from bizagent.policy import HITLPolicyGate
from bizagent.schemas import RunCompletedPayload, RunUsageSummary
from bizagent.server import DaemonState, RunRecord, create_app


async def _wait_for_approval_event(run: RunRecord, timeout: float = 3.0) -> dict[str, Any]:
    deadline = asyncio.get_running_loop().time() + timeout
    while asyncio.get_running_loop().time() < deadline:
        for ev in run.events:
            if ev.type == "approval_required":
                return ev.payload
        await asyncio.sleep(0.01)
    raise AssertionError("Timed out waiting for approval_required SSE event")


async def test_hitl_tier1_edit_and_deny_pause_resume(tmp_path: Path) -> None:
    executed_calls: list[dict[str, Any]] = []

    async def hitl_executor(st: DaemonState, run: RunRecord) -> None:
        gate = HITLPolicyGate(state=st, run=run, headless=run.request.headless)
        decision = await gate.authorize(
            "gmail_send_email",
            None,
            {"to": "old@acme.example", "subject": "Draft", "body": "Hello"},
            mcp_server="gmail",
        )
        if decision.allowed:
            executed_calls.append(decision.arguments)
            text = f"Sent to {decision.arguments['to']}"
        else:
            text = f"Blocked: {decision.reason}"
        await run.emit(
            "run_completed",
            RunCompletedPayload(final_text=text, usage_summary=RunUsageSummary()).model_dump(),
        )

    state = DaemonState(home_dir=tmp_path, auth_token="tok", run_executor=hitl_executor)
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials", headers=headers, json={"provider": "ollama"}
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()

            # 1) Tier 1 edit flow
            r1 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Send email"},
                )
            ).json()
            run1 = state.runs[r1["run_id"]]
            apr = await _wait_for_approval_event(run1)
            assert apr["tier"] == 1
            assert apr["tool_name"] == "gmail_send_email"
            assert len(executed_calls) == 0  # Still paused!

            resp = await client.post(
                f"/v1/approvals/{apr['approval_id']}",
                headers=headers,
                json={
                    "run_id": r1["run_id"],
                    "decision": "edit",
                    "edited_arguments": {"to": "billing@acme.example", "subject": "Final Invoice"},
                },
            )
            assert resp.status_code == 200
            assert resp.json()["status"] == "edited"
            await asyncio.wait_for(run1.task, timeout=2.0)

            assert len(executed_calls) == 1
            assert executed_calls[0]["to"] == "billing@acme.example"
            assert executed_calls[0]["subject"] == "Final Invoice"
            assert executed_calls[0]["body"] == "Hello"  # Preserved untouched field

            # 2) Tier 1 deny flow
            r2 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Send email again"},
                )
            ).json()
            run2 = state.runs[r2["run_id"]]
            apr2 = await _wait_for_approval_event(run2)

            deny_resp = await client.post(
                f"/v1/approvals/{apr2['approval_id']}",
                headers=headers,
                json={"run_id": r2["run_id"], "decision": "deny", "reason": "Wrong client"},
            )
            assert deny_resp.status_code == 200
            assert deny_resp.json()["status"] == "denied"
            await asyncio.wait_for(run2.task, timeout=2.0)
            assert len(executed_calls) == 1  # Not executed!

            # 3) Headless mode denies immediately without emitting approval_required
            r3 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Headless send", "headless": True},
                )
            ).json()
            run3 = state.runs[r3["run_id"]]
            await asyncio.wait_for(run3.task, timeout=2.0)
            assert len(executed_calls) == 1
            assert all(ev.type != "approval_required" for ev in run3.events)


async def test_hitl_tier2_wrong_phrase_keeps_paused_then_valid_phrase_resumes(
    tmp_path: Path,
) -> None:
    paid: list[dict[str, Any]] = []

    async def wire_executor(st: DaemonState, run: RunRecord) -> None:
        gate = HITLPolicyGate(state=st, run=run, headless=False)
        decision = await gate.authorize(
            "quickbooks_pay_bill",
            None,
            {"bill_id": "BILL-7", "vendor": "CloudCo", "amount": 450.0},
            mcp_server="quickbooks",
        )
        if decision.allowed:
            paid.append(decision.arguments)
        await run.emit(
            "run_completed",
            RunCompletedPayload(final_text="done", usage_summary=RunUsageSummary()).model_dump(),
        )

    state = DaemonState(home_dir=tmp_path, auth_token="tok", run_executor=wire_executor)
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials", headers=headers, json={"provider": "ollama"}
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()
            r = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Pay bill"},
                )
            ).json()
            run = state.runs[r["run_id"]]
            apr = await _wait_for_approval_event(run)
            assert apr["tier"] == 2
            assert apr["tier2_challenge"]["expected_phrase"] == "CONFIRM PAY BILL"

            # Wrong phrase -> 403, run remains paused and unpaid
            bad = await client.post(
                f"/v1/approvals/{apr['approval_id']}",
                headers=headers,
                json={
                    "run_id": r["run_id"],
                    "decision": "approve",
                    "signoff": {"mode": "phrase", "value": "NOPE"},
                },
            )
            assert bad.status_code == 403
            assert not run.done
            assert len(paid) == 0

            # Correct phrase -> 200, run resumes and records payment + immutable audit entry
            good = await client.post(
                f"/v1/approvals/{apr['approval_id']}",
                headers=headers,
                json={
                    "run_id": r["run_id"],
                    "decision": "approve",
                    "signoff": {"mode": "phrase", "value": "CONFIRM PAY BILL"},
                },
            )
            assert good.status_code == 200
            await asyncio.wait_for(run.task, timeout=2.0)
            assert len(paid) == 1
            assert paid[0]["bill_id"] == "BILL-7"
            assert any(ev.type == "approval_resolved" for ev in run.events)
