"""Tests for 70% context window auto-compaction and tool-pair atomicity (B3.3)."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
from pydantic_ai.messages import (
    ModelMessage,
    ModelRequest,
    ModelResponse,
    TextPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)
from pydantic_ai.models.function import AgentInfo, FunctionModel

from bizagent.compaction import group_atomic_turns, maybe_compact_history
from bizagent.server import DaemonState, create_app


def _make_turn(i: int, filler_chars: int = 800) -> list[ModelMessage]:
    return [
        ModelRequest(parts=[UserPromptPart(content=f"Turn {i}: analyze bank_{i}.csv")]),
        ModelResponse(
            parts=[
                ToolCallPart(
                    tool_name="tool_csv_extract",
                    args={"file_path": f"bank_{i}.csv"},
                    tool_call_id=f"tc_{i}",
                )
            ]
        ),
        ModelRequest(
            parts=[
                ToolReturnPart(
                    tool_name="tool_csv_extract",
                    content={"summary": "x" * filler_chars},
                    tool_call_id=f"tc_{i}",
                )
            ]
        ),
        ModelResponse(
            parts=[TextPart(content=f"Turn {i} total is ${100 * i}.00. " + ("detail " * 40))]
        ),
    ]


def test_compaction_triggers_at_70_pct_and_keeps_tool_pairs_atomic() -> None:
    history: list[ModelMessage] = []
    for i in range(1, 6):
        history.extend(_make_turn(i, filler_chars=800))

    # Below 70% -> untouched
    no_op = maybe_compact_history(history, context_window_tokens=50_000)
    assert no_op.compacted is False
    assert len(no_op.messages) == len(history)

    # Above 70% -> compacts older turns while preserving tool_call/tool_return integrity
    outcome = maybe_compact_history(history, context_window_tokens=1600)
    assert outcome.compacted is True
    assert outcome.trigger_pct >= 70.0
    assert outcome.after_tokens < outcome.before_tokens

    # Every ToolCallPart in kept messages must have its matching ToolReturnPart immediately after
    msgs = outcome.messages
    for idx, msg in enumerate(msgs):
        if isinstance(msg, ModelResponse):
            call_ids = [p.tool_call_id for p in msg.parts if isinstance(p, ToolCallPart)]
            if call_ids:
                assert idx + 1 < len(msgs)
                next_msg = msgs[idx + 1]
                assert isinstance(next_msg, ModelRequest)
                ret_ids = [p.tool_call_id for p in next_msg.parts if isinstance(p, ToolReturnPart)]
                assert set(call_ids) == set(ret_ids)

    # Summary checkpoint preserves key file/figure context from evicted turns
    first_prompt = str(msgs[0].parts[0].content)
    assert "Compacted Session Memory" in first_prompt
    assert "bank_1.csv" in first_prompt
    assert "$100.00" in first_prompt
    assert len(group_atomic_turns(msgs)) >= 2


async def test_daemon_emits_context_compacted_sse_event_at_70_pct(tmp_path: Path) -> None:
    async def verbose_model(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str]:
        yield "Detailed analysis: " + ("financial line item $250.00; " * 25)

    state = DaemonState(
        home_dir=tmp_path / "home",
        workspace_root=tmp_path,
        auth_token="tok",
        test_model=FunctionModel(stream_function=verbose_model),
    )
    # Small window override so 3 turns deterministically exceed 70% capacity
    state.context_window_override = 600
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials", headers=headers, json={"provider": "ollama"}
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()

            compacted_events = []
            for turn in range(4):
                r = (
                    await client.post(
                        f"/v1/sessions/{ses['session_id']}/runs",
                        headers=headers,
                        json={"prompt": f"Analyze monthly batch #{turn} " + ("notes " * 15)},
                    )
                ).json()
                run = state.runs[r["run_id"]]
                await asyncio.wait_for(run.task, timeout=5.0)
                for ev in run.events:
                    if ev.type == "context_compacted":
                        compacted_events.append(ev.payload)

            assert len(compacted_events) >= 1
            ev0 = compacted_events[0]
            assert ev0["trigger_pct"] >= 70.0
            assert ev0["after_tokens"] < ev0["before_tokens"]
            assert ev0["context_window_tokens"] == 600
