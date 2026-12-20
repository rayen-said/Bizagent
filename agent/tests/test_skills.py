"""Tests for SQLite FTS5 on-demand SKILL.md playbook retrieval (B3.2)."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from bizagent.memory import SQLiteMemoryStore
from bizagent.server import DaemonState, create_app
from bizagent.skills import SkillManager, default_skill_dirs, sanitize_fts5_query


def test_sanitize_fts5_query_handles_punctuation_and_operators() -> None:
    q = sanitize_fts5_query("How do I reconcile ./bank-dec.csv? (AND/OR NOT NEAR!)")
    assert "AND" not in q
    assert "NOT" not in q
    assert "NEAR" not in q
    assert '"reconcile"*' in q
    assert '"bank"*' in q
    assert sanitize_fts5_query("? ! . / and or") == ""


def test_skill_manager_indexes_repo_playbooks_and_retrieves_via_fts5(tmp_path: Path) -> None:
    store = SQLiteMemoryStore(tmp_path / "state.db")
    try:
        mgr = SkillManager(store, default_skill_dirs(tmp_path, tmp_path))
        names = mgr.list_skill_names()
        assert {"bank-reconciliation", "invoice-followup", "expense-categorization", "inventory-reorder"}.issubset(
            set(names)
        )

        rec_hits = mgr.retrieve_for_prompt("Reconcile our December bank CSV statement duplicates")
        assert rec_hits
        assert rec_hits[0].name == "bank-reconciliation"

        ar_hits = mgr.retrieve_for_prompt("Follow up on overdue accounts receivable invoices via Gmail")
        assert ar_hits
        assert ar_hits[0].name == "invoice-followup"

        inv_hits = mgr.retrieve_for_prompt("Check Odoo warehouse stock levels for inventory reorder")
        assert inv_hits
        assert inv_hits[0].name == "inventory-reorder"

        # Unrelated prompt should not spuriously inject financial playbooks
        none_hits = mgr.retrieve_for_prompt("Tell me a knock-knock joke about penguins")
        assert none_hits == []
    finally:
        store.close()


async def test_agent_auto_injects_fts5_skill_and_supports_tool_load_skill(tmp_path: Path) -> None:
    seen_system_prompts: list[str] = []

    async def skill_model(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str | DeltaToolCalls]:
        for msg in messages:
            if isinstance(msg, ModelRequest):
                for part in msg.parts:
                    if part.part_kind == "system-prompt":
                        seen_system_prompts.append(str(part.content))
                    elif isinstance(part, ToolReturnPart):
                        skills = part.content.get("skills", [])
                        yield f"Explicitly loaded {skills[0]['name']}"
                        return
        yield {
            0: DeltaToolCall(
                name="tool_load_skill",
                json_args=json.dumps({"query": "expense-categorization"}),
            )
        }

    state = DaemonState(
        home_dir=tmp_path / "home",
        workspace_root=tmp_path,
        auth_token="tok",
        test_model=FunctionModel(stream_function=skill_model),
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
            r = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={"prompt": "Reconcile bank statement CSV against QuickBooks ledger"},
                )
            ).json()
            run = state.runs[r["run_id"]]
            await asyncio.wait_for(run.task, timeout=5.0)

            assert any("Bank Statement & Ledger Reconciliation Playbook" in p for p in seen_system_prompts)
            skill_events = [
                ev.payload
                for ev in run.events
                if ev.type == "tool_status" and ev.payload.get("source") == "skill"
            ]
            assert any(e["tool_name"] == "skill_fts_lookup" for e in skill_events)
            assert any(e["tool_name"] == "load_skill" and e["status"] == "succeeded" for e in skill_events)
