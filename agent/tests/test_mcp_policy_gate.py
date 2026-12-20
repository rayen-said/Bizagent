"""Tests proving policy.py blocks/gates every Tier 1 and Tier 2 MCP tool call (B2.4)."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any

import httpx
from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from bizagent.mcp_bus import MCPBus, builtin_stdio_server_configs
from bizagent.server import DaemonState, RunRecord, create_app


async def _wait_for_approval(run: RunRecord, timeout: float = 8.0) -> dict[str, Any]:
    deadline = asyncio.get_running_loop().time() + timeout
    while asyncio.get_running_loop().time() < deadline:
        for ev in run.events:
            if ev.type == "approval_required":
                return ev.payload
        if run.done:
            raise AssertionError(f"Run ended before approval_required: {[e.type for e in run.events]}")
        await asyncio.sleep(0.02)
    raise AssertionError("Timed out waiting for approval_required")


def _make_mcp_tool_model(tool_name: str, tool_args: dict[str, Any]) -> FunctionModel:
    async def _stream_fn(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str | DeltaToolCalls]:
        last = messages[-1]
        if isinstance(last, ModelRequest):
            for part in last.parts:
                if isinstance(part, ToolReturnPart):
                    yield f"Tool result: {json.dumps(part.content)}"
                    return
        yield {0: DeltaToolCall(name=tool_name, json_args=json.dumps(tool_args))}

    return FunctionModel(stream_function=_stream_fn)


async def test_tier0_auto_executes_and_tier1_deny_and_edit_enforced_on_real_mcp(
    tmp_path: Path,
) -> None:
    ledger = tmp_path / "mcp_ledger.json"
    bus = MCPBus(builtin_stdio_server_configs(state_file=ledger, servers=("gmail", "quickbooks")))
    state = DaemonState(
        home_dir=tmp_path / "home",
        auth_token="tok",
        mcp_bus=bus,
        test_model=_make_mcp_tool_model("gmail_list_messages", {"max_results": 2}),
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

            # 1) Tier 0 read tool auto-executes without approval_required
            r0 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Read Gmail"},
                )
            ).json()
            run0 = state.runs[r0["run_id"]]
            await asyncio.wait_for(run0.task, timeout=10.0)
            assert all(ev.type != "approval_required" for ev in run0.events)
            assert any(ev.type == "run_completed" for ev in run0.events)

            # 2) Tier 1 gmail_send_email DENIED -> MCP server MUST NOT send email
            state.test_model = _make_mcp_tool_model(
                "gmail_send_email",
                {"to": "client@acme.example", "subject": "Unapproved", "body": "Do not send"},
            )
            r1 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Send email"},
                )
            ).json()
            run1 = state.runs[r1["run_id"]]
            apr1 = await _wait_for_approval(run1)
            assert apr1["tier"] == 1
            assert apr1["mcp_server"] == "gmail"
            assert not ledger.exists()

            await client.post(
                f"/v1/approvals/{apr1['approval_id']}",
                headers=headers,
                json={"run_id": r1["run_id"], "decision": "deny", "reason": "No"},
            )
            await asyncio.wait_for(run1.task, timeout=10.0)
            assert not ledger.exists()  # 0 emails sent!

            # 3) Tier 1 gmail_send_email EDITED -> MCP server sends edited subject
            r2 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Send edited email"},
                )
            ).json()
            run2 = state.runs[r2["run_id"]]
            apr2 = await _wait_for_approval(run2)
            await client.post(
                f"/v1/approvals/{apr2['approval_id']}",
                headers=headers,
                json={
                    "run_id": r2["run_id"],
                    "decision": "edit",
                    "edited_arguments": {"subject": "Approved Subject"},
                },
            )
            await asyncio.wait_for(run2.task, timeout=10.0)
            ledger_data = json.loads(ledger.read_text(encoding="utf-8"))
            assert len(ledger_data["sent_emails"]) == 1
            assert ledger_data["sent_emails"][0]["subject"] == "Approved Subject"

            # 4) Tier 2 quickbooks_pay_bill requires exact confirmation phrase
            state.test_model = _make_mcp_tool_model(
                "quickbooks_pay_bill",
                {"bill_id": "BILL-404", "vendor": "CloudCo", "amount": 320.0},
            )
            r3 = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Pay vendor bill"},
                )
            ).json()
            run3 = state.runs[r3["run_id"]]
            apr3 = await _wait_for_approval(run3)
            assert apr3["tier"] == 2
            assert apr3["tier2_challenge"]["expected_phrase"] == "CONFIRM PAY BILL"

            bad = await client.post(
                f"/v1/approvals/{apr3['approval_id']}",
                headers=headers,
                json={
                    "run_id": r3["run_id"],
                    "decision": "approve",
                    "signoff": {"mode": "phrase", "value": "BAD"},
                },
            )
            assert bad.status_code == 403
            ledger_data = json.loads(ledger.read_text(encoding="utf-8"))
            assert "paid_bills" not in ledger_data

            good = await client.post(
                f"/v1/approvals/{apr3['approval_id']}",
                headers=headers,
                json={
                    "run_id": r3["run_id"],
                    "decision": "approve",
                    "signoff": {"mode": "phrase", "value": "CONFIRM PAY BILL"},
                },
            )
            assert good.status_code == 200
            await asyncio.wait_for(run3.task, timeout=10.0)

            ledger_data = json.loads(ledger.read_text(encoding="utf-8"))
            assert len(ledger_data["paid_bills"]) == 1
            assert ledger_data["paid_bills"][0]["bill_id"] == "BILL-404"
