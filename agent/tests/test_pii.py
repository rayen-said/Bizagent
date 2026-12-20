"""Tests for PII scrubber (Luhn cards, SSN, IBAN, accounts, phone, email) before external LLM calls (B2.6)."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from bizagent.pii import PIIScrubber
from bizagent.server import DaemonState, create_app


def test_pii_scrubber_redacts_sensitive_fields_and_preserves_non_luhn_ids() -> None:
    scrubber = PIIScrubber(use_presidio=False)
    sample = (
        "Customer SSN 123-45-6789, card 4532-0151-1283-0366, "
        "order ID 1234567890123450, IBAN DE89370400440532013000, "
        "Account #: 987654321, email owner@northwind.example, phone (415) 555-0199, "
        "token sk-liveSecretToken12345678"
    )
    redacted, counts = scrubber.scrub_text(sample)

    assert "123-45-6789" not in redacted and "[REDACTED_SSN]" in redacted
    assert "4532-0151-1283-0366" not in redacted and "[REDACTED_CARD]" in redacted
    # 1234567890123450 fails Luhn check, so regular order ID is preserved
    assert "1234567890123450" in redacted
    assert "DE89370400440532013000" not in redacted and "[REDACTED_IBAN]" in redacted
    assert "987654321" not in redacted and "[REDACTED_BANK_ACCOUNT]" in redacted
    assert "owner@northwind.example" not in redacted and "[REDACTED_EMAIL]" in redacted
    assert "(415) 555-0199" not in redacted and "[REDACTED_PHONE]" in redacted
    assert "sk-liveSecretToken12345678" not in redacted and "[REDACTED_SECRET]" in redacted
    assert counts["ssn"] == 1
    assert counts["card"] == 1
    assert counts["iban"] == 1
    assert counts["bank_account"] == 1
    assert counts["email"] == 1
    assert counts["phone"] == 1
    assert counts["secret"] == 1


async def test_external_llm_receives_scrubbed_prompt_and_csv_output(tmp_path: Path) -> None:
    workspace = tmp_path / "biz"
    workspace.mkdir()
    csv_path = workspace / "payroll.csv"
    csv_path.write_text(
        "employee,ssn,email,amount\n"
        "Alice Smith,123-45-6789,alice@northwind.example,3200.00\n",
        encoding="utf-8",
    )

    seen_prompts: list[str] = []
    seen_tool_returns: list[str] = []

    async def inspect_llm(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str | DeltaToolCalls]:
        last = messages[-1]
        if isinstance(last, ModelRequest):
            for part in last.parts:
                if part.part_kind == "user-prompt":
                    seen_prompts.append(str(part.content))
                elif isinstance(part, ToolReturnPart):
                    seen_tool_returns.append(json.dumps(part.content))
                    yield "Payroll summarized safely."
                    return
        yield {
            0: DeltaToolCall(
                name="tool_csv_extract",
                json_args=json.dumps({"file_path": "payroll.csv"}),
            )
        }

    state = DaemonState(
        home_dir=tmp_path / "home",
        workspace_root=workspace,
        auth_token="tok",
        test_model=FunctionModel(stream_function=inspect_llm),
    )
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}

    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            await client.post(
                "/v1/config/credentials",
                headers=headers,
                json={"provider": "openai", "api_key": "sk-cloud-provider-test"},
            )
            ses = (await client.post("/v1/sessions", headers=headers, json={})).json()
            r = (
                await client.post(
                    f"/v1/sessions/{ses['session_id']}/runs",
                    headers=headers,
                    json={
                        "prompt": "Check payroll.csv for SSN 123-45-6789 (call 415-555-0199)"
                    },
                )
            ).json()
            await asyncio.wait_for(state.runs[r["run_id"]].task, timeout=5.0)

        assert seen_prompts
        assert "123-45-6789" not in seen_prompts[0]
        assert "415-555-0199" not in seen_prompts[0]
        assert "[REDACTED_SSN]" in seen_prompts[0]
        assert "[REDACTED_PHONE]" in seen_prompts[0]

        assert seen_tool_returns
        assert "123-45-6789" not in seen_tool_returns[0]
        assert "alice@northwind.example" not in seen_tool_returns[0]
        assert "[REDACTED_SSN]" in seen_tool_returns[0]
        assert "[REDACTED_EMAIL]" in seen_tool_returns[0]
        assert "3200.0" in seen_tool_returns[0]  # Numeric amount preserved!

        audit_types = [e["event_type"] for e in state.store.list_audit_logs()]
        assert "pii_scrubbed" in audit_types
