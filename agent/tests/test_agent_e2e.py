"""End-to-end integration tests wiring PydanticAI Agent, Tier 0 CSV tool, SQLite, and FastAPI SSE."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from bizagent.server import DaemonState, create_app


def _parse_sse(raw: str) -> list[dict[str, object]]:
    events: list[dict[str, object]] = []
    for block in raw.strip().split("\n\n"):
        if not block.strip():
            continue
        item: dict[str, object] = {}
        for line in block.splitlines():
            if line.startswith("id: "):
                item["id"] = int(line[4:])
            elif line.startswith("event: "):
                item["event"] = line[7:]
            elif line.startswith("data: "):
                item["data"] = json.loads(line[6:])
        events.append(item)
    return events


async def test_e2e_bank_csv_summary_profile_and_multiturn_history(tmp_path: Path) -> None:
    # Prepare realistic workspace with profile.md and bank statement CSV
    workspace = tmp_path / "biz"
    workspace.mkdir()
    (workspace / "profile.md").write_text(
        "Company: Northwind Coffee Roasters LLC\nCurrency: USD\nFiscal Year: Jan-Dec\n",
        encoding="utf-8",
    )
    csv_file = workspace / "bank_december.csv"
    csv_file.write_text(
        "date,vendor,category,amount\n"
        "2026-12-01,AWS,Cloud,-120.50\n"
        "2026-12-03,Stripe,Revenue,2400.00\n"
        "2026-12-08,Gusto,Payroll,-950.00\n",
        encoding="utf-8",
    )

    seen_system_prompts: list[str] = []
    seen_history_lengths: list[int] = []

    async def bank_stream_fn(
        messages: list[ModelMessage], info: AgentInfo
    ) -> AsyncIterator[str | DeltaToolCalls]:
        seen_history_lengths.append(len(messages))
        for msg in messages:
            if isinstance(msg, ModelRequest):
                for part in msg.parts:
                    if part.part_kind == "system-prompt":
                        seen_system_prompts.append(str(part.content))

        # Check if tool_csv_extract has already returned in this turn
        last_msg = messages[-1]
        tool_return = None
        if isinstance(last_msg, ModelRequest):
            for part in last_msg.parts:
                if isinstance(part, ToolReturnPart):
                    tool_return = part.content

        if tool_return is None and len(messages) == 1:
            # First turn: invoke the real polars CSV tool
            yield {
                0: DeltaToolCall(
                    name="tool_csv_extract",
                    json_args=json.dumps(
                        {
                            "file_path": "bank_december.csv",
                            "group_by": "vendor",
                            "amount_column": "amount",
                        }
                    ),
                )
            }
            return

        if tool_return is not None:
            summary = tool_return["numeric_summary"]["amount"]
            yield "### Bank Summary\n"
            yield f"Net cashflow: **${summary['sum']:.2f}** across {tool_return['row_count']} rows."
            return

        # Second turn: verify prior conversation history is present
        yield f"Follow-up confirmed with {len(messages)} history messages."

    model = FunctionModel(stream_function=bank_stream_fn)
    home = tmp_path / "home"
    state = DaemonState(
        home_dir=home,
        workspace_root=workspace,
        auth_token="e2e-token",
        test_model=model,
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer e2e-token"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1) Configure BYOK credentials in memory
            r_cfg = await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={
                    "provider": "openai",
                    "api_key": "sk-test-e2e-key",
                    "daily_cap_usd": 5.0,
                    "monthly_cap_usd": 50.0,
                },
            )
            assert r_cfg.status_code == 200

            # 2) Create session and run bank CSV summary
            ses = (
                await client.post(
                    "/v1/sessions", headers=headers, json={"title": "Dec Bank"}
                )
            ).json()
            session_id = ses["session_id"]

            r_run = await client.post(
                f"/v1/sessions/{session_id}/runs",
                headers=headers,
                json={
                    "prompt": "Summarize ./bank_december.csv",
                    "attachments": ["bank_december.csv"],
                    "tier_preference": "auto",
                },
            )
            assert r_run.status_code == 202
            run_id = r_run.json()["run_id"]

            r_sse = await asyncio.wait_for(
                client.get(f"/v1/runs/{run_id}/events?after_seq=0", headers=headers),
                timeout=5.0,
            )
            assert r_sse.status_code == 200
            frames = _parse_sse(r_sse.text)
            event_types = [f["event"] for f in frames]

            assert event_types[0] == "run_started"
            assert "tool_status" in event_types
            assert "text_delta" in event_types
            assert "token_usage" in event_types
            assert event_types[-1] == "run_completed"

            # Verify tool_status emitted running -> succeeded for csv_extract
            tool_events = [f["data"]["payload"] for f in frames if f["event"] == "tool_status"]
            csv_events = [t for t in tool_events if t["tool_name"] == "csv_extract"]
            assert [t["status"] for t in csv_events] == ["running", "succeeded"]
            assert csv_events[0]["tier"] == 0

            # Verify streamed Markdown contains exact polars total ($1329.50)
            streamed_md = "".join(
                f["data"]["payload"]["delta"] for f in frames if f["event"] == "text_delta"
            )
            assert "$1329.50" in streamed_md
            assert "3 rows" in streamed_md

            # Verify token_usage event has non-zero tokens and cost
            usage_payload = [f["data"]["payload"] for f in frames if f["event"] == "token_usage"][0]
            assert usage_payload["tier"] == "tier_fast"
            assert usage_payload["total_tokens"] > 0
            assert usage_payload["call_cost_usd"] > 0
            assert usage_payload["daily_spend_usd"] > 0

            # Verify profile.md was injected into the system prompt
            assert any("Northwind Coffee Roasters LLC" in p for p in seen_system_prompts)

            # 3) Second turn in same session verifies persisted message_history restoration
            r_run2 = await client.post(
                f"/v1/sessions/{session_id}/runs",
                headers=headers,
                json={"prompt": "What did we just summarize?"},
            )
            assert r_run2.status_code == 202
            run2_id = r_run2.json()["run_id"]
            r_sse2 = await asyncio.wait_for(
                client.get(f"/v1/runs/{run2_id}/events?after_seq=0", headers=headers),
                timeout=5.0,
            )
            frames2 = _parse_sse(r_sse2.text)
            assert frames2[-1]["event"] == "run_completed"
            assert seen_history_lengths[-1] > 1

            # 4) Session detail and health reflect persisted messages and spend
            ses_detail = (
                await client.get(f"/v1/sessions/{session_id}", headers=headers)
            ).json()
            assert len(ses_detail["messages"]) == 4
            assert ses_detail["total_cost_usd"] > 0

            health = (await client.get("/v1/health", headers=headers)).json()
            assert health["spend"]["daily_spend_usd"] > 0
            assert health["spend"]["monthly_spend_usd"] > 0


async def test_spend_cap_cutoff_blocks_execution(tmp_path: Path) -> None:
    called = False

    async def should_not_run(
        messages: list[ModelMessage], info: AgentInfo
    ) -> AsyncIterator[str]:
        nonlocal called
        called = True
        yield "should never run"

    state = DaemonState(
        home_dir=tmp_path,
        auth_token="tok",
        test_model=FunctionModel(stream_function=should_not_run),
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
                    "api_key": "sk-cap-test",
                    "daily_cap_usd": 1.0,
                    "monthly_cap_usd": 50.0,
                },
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()
            # Pre-seed spend at daily cap ($1.00)
            state.store.add_message(
                ses["session_id"], "assistant", "prior costly call", cost_usd=1.0
            )

            run_id = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Expensive query"},
                )
            ).json()["run_id"]

            r_sse = await asyncio.wait_for(
                client.get(f"/v1/runs/{run_id}/events?after_seq=0", headers=headers),
                timeout=3.0,
            )
            frames = _parse_sse(r_sse.text)
            assert [f["event"] for f in frames] == ["spend_warning", "run_failed"]
            assert frames[0]["data"]["payload"]["severity"] == "cutoff_blocked"
            assert frames[1]["data"]["payload"]["code"] == "SPEND_CAP_EXCEEDED"
            assert called is False
