"""PydanticAI Agent definition, Tier 0 tool wrappers, and streaming daemon run executor."""

from __future__ import annotations

import asyncio
import json
import os
import re
import time
import uuid
from collections.abc import AsyncIterator, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Any

from pydantic_ai import Agent, RunContext
from pydantic_ai.mcp import AbstractToolset
from pydantic_ai.messages import ModelMessage, ModelMessagesTypeAdapter, ModelRequest, ToolReturnPart
from pydantic_ai.models import Model
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from bizagent.deps import AgentDeps, load_profile_markdown
from bizagent.mcp_bus import build_policy_process_tool_call
from bizagent.policy import HITLPolicyGate
from bizagent.router import (
    build_pydantic_model,
    estimate_cost_usd,
    get_context_window,
    redact_secret,
    select_tier,
)
from bizagent.schemas import (
    RunCancelledPayload,
    RunCompletedPayload,
    RunFailedPayload,
    RunStartedPayload,
    RunUsageSummary,
    SpendWarningPayload,
    TextDeltaPayload,
    TokenUsagePayload,
    ToolStatusPayload,
)
from bizagent.tools import csv_extract, pdf_extract, sqlite_query

if TYPE_CHECKING:
    from bizagent.server import DaemonState, RunRecord

BASE_SYSTEM_INSTRUCTIONS = """\
You are bizagent, a local-first Small-Business Operations CLI AI assistant.
- Use the registered local tools (csv_extract, pdf_extract, sqlite_query) to inspect real files and databases.
- Never fabricate financial figures, totals, dates, or vendor names; report exact values returned by tools.
- Format responses cleanly in concise Markdown (tables and bullet summaries suitable for terminal rendering).
"""


def _make_tool_call_id() -> str:
    return f"tc_{uuid.uuid4().hex[:16]}"


def create_bizagent(
    model: Model,
    *,
    toolsets: Sequence[AbstractToolset[Any]] | None = None,
) -> Agent[AgentDeps, str]:
    """Build the PydanticAI Agent wired with RunContext[AgentDeps], Tier 0 local tools, and gated MCP toolsets."""
    agent: Agent[AgentDeps, str] = Agent(
        model,
        deps_type=AgentDeps,
        instructions=BASE_SYSTEM_INSTRUCTIONS,
        toolsets=list(toolsets) if toolsets else None,
    )

    @agent.system_prompt
    def _inject_profile(ctx: RunContext[AgentDeps]) -> str:
        profile_md = load_profile_markdown(ctx.deps.profile_path)
        if not profile_md:
            return ""
        return f"## Business Profile (`profile.md`)\n{profile_md}"

    async def _run_tier0_tool(
        ctx: RunContext[AgentDeps],
        tool_name: str,
        summary: str,
        arguments: dict[str, Any],
        fn: Any,
        *args: Any,
        **kwargs: Any,
    ) -> dict[str, Any]:
        tool_call_id = _make_tool_call_id()
        decision = await ctx.deps.policy_gate.authorize(tool_name, 0, arguments)
        if not decision.allowed:
            reason = decision.reason or "Tool execution denied by policy."
            await ctx.deps.emit_event(
                "tool_status",
                ToolStatusPayload(
                    tool_call_id=tool_call_id,
                    tool_name=tool_name,
                    source="local",
                    mcp_server=None,
                    tier=0,
                    status="denied",
                    summary=summary,
                    error=reason,
                ).model_dump(),
            )
            ctx.deps.memory.append_audit_log(
                "tool_denied",
                session_id=ctx.deps.session_id,
                run_id=ctx.deps.run_id,
                tool_name=tool_name,
                tier=0,
                decision="denied",
                actor="policy",
                details={"reason": reason},
            )
            raise PermissionError(reason)

        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name=tool_name,
                source="local",
                mcp_server=None,
                tier=0,
                status="running",
                summary=summary,
            ).model_dump(),
        )
        started = time.perf_counter()
        try:
            result = await asyncio.to_thread(fn, *args, **kwargs)
        except Exception as exc:
            duration_ms = int((time.perf_counter() - started) * 1000)
            await ctx.deps.emit_event(
                "tool_status",
                ToolStatusPayload(
                    tool_call_id=tool_call_id,
                    tool_name=tool_name,
                    source="local",
                    mcp_server=None,
                    tier=0,
                    status="failed",
                    summary=summary,
                    duration_ms=duration_ms,
                    error=str(exc),
                ).model_dump(),
            )
            ctx.deps.memory.append_audit_log(
                "tool_failed",
                session_id=ctx.deps.session_id,
                run_id=ctx.deps.run_id,
                tool_name=tool_name,
                tier=0,
                decision="auto_allow",
                actor="agent",
                details={"arguments": arguments, "error": str(exc)},
            )
            raise

        duration_ms = int((time.perf_counter() - started) * 1000)
        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name=tool_name,
                source="local",
                mcp_server=None,
                tier=0,
                status="succeeded",
                summary=summary,
                duration_ms=duration_ms,
            ).model_dump(),
        )
        ctx.deps.memory.append_audit_log(
            "tool_executed",
            session_id=ctx.deps.session_id,
            run_id=ctx.deps.run_id,
            tool_name=tool_name,
            tier=0,
            decision="auto_allow",
            actor="agent",
            details={"arguments": arguments, "duration_ms": duration_ms},
        )
        return result

    @agent.tool
    async def tool_csv_extract(
        ctx: RunContext[AgentDeps],
        file_path: str,
        max_preview_rows: int = 15,
        group_by: str | None = None,
        amount_column: str | None = None,
    ) -> dict[str, Any]:
        """Inspect and summarize a local CSV file using polars (Tier 0 read-only)."""
        return await _run_tier0_tool(
            ctx,
            "csv_extract",
            f"Reading CSV {Path(file_path).name}",
            {
                "file_path": file_path,
                "max_preview_rows": max_preview_rows,
                "group_by": group_by,
                "amount_column": amount_column,
            },
            csv_extract,
            file_path,
            max_preview_rows=max_preview_rows,
            group_by=group_by,
            amount_column=amount_column,
            base_dir=ctx.deps.workspace_root,
        )

    @agent.tool
    async def tool_pdf_extract(
        ctx: RunContext[AgentDeps],
        file_path: str,
        start_page: int = 1,
        end_page: int | None = None,
        extract_tables: bool = True,
    ) -> dict[str, Any]:
        """Extract text and tables from a local PDF document using pdfplumber (Tier 0 read-only)."""
        return await _run_tier0_tool(
            ctx,
            "pdf_extract",
            f"Extracting PDF {Path(file_path).name}",
            {
                "file_path": file_path,
                "start_page": start_page,
                "end_page": end_page,
                "extract_tables": extract_tables,
            },
            pdf_extract,
            file_path,
            start_page=start_page,
            end_page=end_page,
            extract_tables=extract_tables,
            base_dir=ctx.deps.workspace_root,
        )

    @agent.tool
    async def tool_sqlite_query(
        ctx: RunContext[AgentDeps],
        db_path: str,
        query: str,
        max_rows: int = 100,
    ) -> dict[str, Any]:
        """Run a strictly read-only SELECT query against a local SQLite database (Tier 0)."""
        return await _run_tier0_tool(
            ctx,
            "sqlite_query",
            f"Querying SQLite {Path(db_path).name}",
            {"db_path": db_path, "query": query, "max_rows": max_rows},
            sqlite_query,
            db_path,
            query,
            max_rows=max_rows,
            base_dir=ctx.deps.workspace_root,
        )

    return agent


def _resolve_profile_path(state: DaemonState) -> Path:
    workspace_profile = state.workspace_root / "profile.md"
    if workspace_profile.exists():
        return workspace_profile
    return state.home_dir / "profile.md"


def _compose_user_prompt(prompt: str, attachments: list[str]) -> str:
    if not attachments:
        return prompt
    attached_lines = "\n".join(f"- {path}" for path in attachments)
    return f"{prompt}\n\nAttached local files:\n{attached_lines}"


def _build_mock_llm_model() -> Model:
    """Opt-in deterministic FunctionModel used ONLY when BIZAGENT_MOCK_LLM=1 in integration tests."""
    csv_re = re.compile(r'([^\s"\']+\.csv)', re.IGNORECASE)

    async def _stream_fn(
        messages: list[ModelMessage], _info: AgentInfo
    ) -> AsyncIterator[str | DeltaToolCalls]:
        last_msg = messages[-1]
        tool_return = None
        if isinstance(last_msg, ModelRequest):
            for part in last_msg.parts:
                if isinstance(part, ToolReturnPart):
                    tool_return = part.content

        if tool_return is not None and isinstance(tool_return, dict):
            row_count = tool_return.get("row_count", 0)
            numeric = tool_return.get("numeric_summary") or {}
            amount_stats = numeric.get("amount") or (
                next(iter(numeric.values())) if numeric else {}
            )
            net_sum = amount_stats.get("sum", 0.0)
            yield "### Bank Statement Summary\n\n"
            yield f"- **Rows Analyzed:** {row_count} rows\n"
            yield f"- **Net Total:** ${net_sum:.2f}\n"
            return

        # Extract referenced CSV path from the latest user prompt
        user_text = ""
        if isinstance(last_msg, ModelRequest):
            for part in last_msg.parts:
                if part.part_kind == "user-prompt":
                    user_text += " " + str(part.content)
        match = csv_re.search(user_text)
        if match:
            yield {
                0: DeltaToolCall(
                    name="tool_csv_extract",
                    json_args=json.dumps({"file_path": match.group(1)}),
                )
            }
            return

        yield "Mock response completed."

    return FunctionModel(stream_function=_stream_fn)


async def execute_agent_run(
    state: DaemonState,
    run: RunRecord,
    *,
    model_override: Model | None = None,
) -> None:
    """Execute a PydanticAI agent run, streaming contract SSE events and persisting to state.db."""
    creds = state.credentials
    if creds is None:
        await run.emit(
            "run_failed",
            RunFailedPayload(
                code="PROVIDER_NOT_CONFIGURED",
                message="No BYOK credentials loaded into daemon memory.",
                recoverable=True,
            ).model_dump(),
        )
        return

    # 1) Spend cap pre-check
    daily_spend, monthly_spend = state.store.get_spend_totals()
    if creds.provider != "ollama":
        if creds.daily_cap_usd > 0 and daily_spend >= creds.daily_cap_usd:
            await run.emit(
                "spend_warning",
                SpendWarningPayload(
                    severity="cutoff_blocked",
                    period="daily",
                    estimated_call_cost_usd=0.0,
                    current_spend_usd=daily_spend,
                    cap_usd=creds.daily_cap_usd,
                    message=f"Daily BYOK spend cap (${creds.daily_cap_usd:.2f}) reached.",
                ).model_dump(),
            )
            await run.emit(
                "run_failed",
                RunFailedPayload(
                    code="SPEND_CAP_EXCEEDED",
                    message=f"Daily BYOK spend cap (${creds.daily_cap_usd:.2f}) reached.",
                    recoverable=False,
                ).model_dump(),
            )
            return
        if creds.monthly_cap_usd > 0 and monthly_spend >= creds.monthly_cap_usd:
            await run.emit(
                "spend_warning",
                SpendWarningPayload(
                    severity="cutoff_blocked",
                    period="monthly",
                    estimated_call_cost_usd=0.0,
                    current_spend_usd=monthly_spend,
                    cap_usd=creds.monthly_cap_usd,
                    message=f"Monthly BYOK spend cap (${creds.monthly_cap_usd:.2f}) reached.",
                ).model_dump(),
            )
            await run.emit(
                "run_failed",
                RunFailedPayload(
                    code="SPEND_CAP_EXCEEDED",
                    message=f"Monthly BYOK spend cap (${creds.monthly_cap_usd:.2f}) reached.",
                    recoverable=False,
                ).model_dump(),
            )
            return
        if creds.daily_cap_usd > 0 and daily_spend >= 0.8 * creds.daily_cap_usd:
            pct = int((daily_spend / creds.daily_cap_usd) * 100)
            await run.emit(
                "spend_warning",
                SpendWarningPayload(
                    severity="warning",
                    period="daily",
                    estimated_call_cost_usd=0.0,
                    current_spend_usd=daily_spend,
                    cap_usd=creds.daily_cap_usd,
                    message=f"Daily BYOK spend is at {pct}% (${daily_spend:.2f} / ${creds.daily_cap_usd:.2f}).",
                ).model_dump(),
            )

    # 2) Resolve model & tier
    tier = select_tier(run.request.tier_preference, run.request.prompt)
    override = model_override if model_override is not None else state.test_model
    if override is None and os.environ.get("BIZAGENT_MOCK_LLM") == "1":
        override = _build_mock_llm_model()
    if override is not None:
        llm_model = override
        model_name = creds.model_for_tier(tier)
    else:
        llm_model, model_name = build_pydantic_model(creds, tier=tier)

    await run.emit(
        "run_started",
        RunStartedPayload(
            provider=creds.provider,
            model=model_name,
            tier=tier,
        ).model_dump(),
    )

    # 3) Load prior session message history & persist user turn
    message_history = None
    get_history = getattr(state.store, "get_session_model_messages_json", None)
    if callable(get_history):
        raw_history = get_history(run.session_id)
        if raw_history:
            message_history = ModelMessagesTypeAdapter.validate_json(raw_history)

    composed_prompt = _compose_user_prompt(run.request.prompt, run.request.attachments)
    state.store.add_message(
        run.session_id,
        "user",
        run.request.prompt,
        run_id=run.run_id,
    )

    deps = AgentDeps(
        session_id=run.session_id,
        run_id=run.run_id,
        credentials=creds,
        memory=state.store,
        profile_path=_resolve_profile_path(state),
        policy_gate=HITLPolicyGate(
            state=state,
            run=run,
            headless=run.request.headless,
        ),
        workspace_root=state.workspace_root,
        emit_event=run.emit,
        headless=run.request.headless,
    )

    mcp_toolsets = state.mcp_bus.build_toolsets(
        process_tool_call_factory=build_policy_process_tool_call
    )
    agent = create_bizagent(llm_model, toolsets=mcp_toolsets)
    chunks: list[str] = []

    try:
        async with agent.run_stream(
            composed_prompt,
            deps=deps,
            message_history=message_history,
        ) as result:
            async for delta in result.stream_text(delta=True):
                if delta:
                    chunks.append(delta)
                    await run.emit(
                        "text_delta",
                        TextDeltaPayload(delta=delta, role="assistant").model_dump(),
                    )

            final_text = "".join(chunks)
            usage_obj = result.usage
            input_tokens = int(getattr(usage_obj, "input_tokens", 0) or 0)
            output_tokens = int(getattr(usage_obj, "output_tokens", 0) or 0)
            cached_tokens = int(getattr(usage_obj, "cache_read_tokens", 0) or 0)
            total_tokens = int(
                getattr(usage_obj, "total_tokens", 0) or (input_tokens + output_tokens)
            )
            run_cost_usd = estimate_cost_usd(
                creds.provider,
                model_name,
                input_tokens,
                output_tokens,
                cached_input_tokens=cached_tokens,
                tier=tier,
            )

            raw_all_msgs = result.all_messages_json()
            serialized_history = (
                raw_all_msgs.decode("utf-8")
                if isinstance(raw_all_msgs, bytes)
                else str(raw_all_msgs)
            )

            state.store.add_message(
                run.session_id,
                "assistant",
                final_text,
                run_id=run.run_id,
                model_messages_json=serialized_history,
                input_tokens=input_tokens,
                output_tokens=output_tokens,
                cost_usd=run_cost_usd,
            )
            update_ctx = getattr(state.store, "update_session_context_tokens", None)
            if callable(update_ctx):
                update_ctx(run.session_id, total_tokens)

            session_detail = state.store.get_session(run.session_id)
            session_cost = session_detail.total_cost_usd if session_detail else run_cost_usd
            new_daily, new_monthly = state.store.get_spend_totals()
            ctx_window = get_context_window(creds.provider, model_name)
            ctx_pct = round((total_tokens / ctx_window) * 100.0, 2) if ctx_window > 0 else 0.0

            await run.emit(
                "token_usage",
                TokenUsagePayload(
                    provider=creds.provider,
                    model=model_name,
                    tier=tier,
                    input_tokens=input_tokens,
                    output_tokens=output_tokens,
                    cached_input_tokens=cached_tokens,
                    total_tokens=total_tokens,
                    call_cost_usd=run_cost_usd,
                    run_cost_usd=run_cost_usd,
                    session_cost_usd=session_cost,
                    daily_spend_usd=new_daily,
                    daily_cap_usd=creds.daily_cap_usd,
                    monthly_spend_usd=new_monthly,
                    monthly_cap_usd=creds.monthly_cap_usd,
                    context_used_tokens=total_tokens,
                    context_window_tokens=ctx_window,
                    context_utilization_pct=ctx_pct,
                ).model_dump(),
            )

            await run.emit(
                "run_completed",
                RunCompletedPayload(
                    final_text=final_text,
                    usage_summary=RunUsageSummary(
                        input_tokens=input_tokens,
                        output_tokens=output_tokens,
                        total_tokens=total_tokens,
                        run_cost_usd=run_cost_usd,
                    ),
                ).model_dump(),
            )
    except asyncio.CancelledError:
        if not run.done:
            await asyncio.shield(
                run.emit(
                    "run_cancelled",
                    RunCancelledPayload(reason="user_cancelled").model_dump(),
                )
            )
        raise
    except Exception as exc:
        safe_msg = redact_secret(str(exc), creds.get_api_key())
        await run.emit(
            "run_failed",
            RunFailedPayload(
                code="INTERNAL_ERROR",
                message=safe_msg or "Agent run failed.",
                recoverable=False,
            ).model_dump(),
        )
