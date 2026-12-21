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

from bizagent.audit import AuditLogger, SpendTracker, estimate_pre_call_cost_usd
from bizagent.compaction import estimate_message_tokens, maybe_compact_history
from bizagent.deps import AgentDeps
from bizagent.mcp_bus import build_policy_process_tool_call
from bizagent.pii import PIIScrubber
from bizagent.policy import HITLPolicyGate
from bizagent.profile import load_dynamic_profile
from bizagent.router import (
    build_pydantic_model,
    classify_task_tier,
    get_context_window,
    is_local_provider,
    redact_secret,
)
from bizagent.sandbox import DockerSandboxRunner
from bizagent.schemas import (
    ContextCompactedPayload,
    RunCancelledPayload,
    RunCompletedPayload,
    RunFailedPayload,
    RunStartedPayload,
    RunUsageSummary,
    TextDeltaPayload,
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

    @agent.system_prompt(dynamic=True)
    def _inject_profile(ctx: RunContext[AgentDeps]) -> str:
        profile_md = load_dynamic_profile(
            ctx.deps.home_dir,
            ctx.deps.workspace_root,
            explicit_path=ctx.deps.profile_path,
            scrub_secrets=True,
        )
        if not profile_md:
            return ""
        return f"## Business Profile (`profile.md`)\n{profile_md}"

    @agent.system_prompt(dynamic=True)
    def _inject_skills(ctx: RunContext[AgentDeps]) -> str:
        parts: list[str] = []
        if ctx.deps.skill_manager is not None:
            names = ctx.deps.skill_manager.list_skill_names()
            if names:
                parts.append(
                    "Available operational playbooks (callable via tool_load_skill): "
                    + ", ".join(names)
                )
        for doc in ctx.deps.matched_skills:
            parts.append(f"### Playbook: {doc.name} (`{doc.path.name}`)\n{doc.body}")
        if not parts:
            return ""
        return "## Active Operational Playbooks (`SKILL.md`)\n" + "\n\n".join(parts)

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
        if not is_local_provider(ctx.deps.credentials.provider, ctx.deps.credentials.base_url):
            scrubber = PIIScrubber()
            scrubbed_result, counts = scrubber.scrub_data(result)
            if counts:
                AuditLogger(ctx.deps.memory).log_pii_redaction(
                    session_id=ctx.deps.session_id,
                    run_id=ctx.deps.run_id,
                    source=f"tool:{tool_name}",
                    counts=counts,
                )
            return scrubbed_result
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

    @agent.tool
    async def tool_load_skill(
        ctx: RunContext[AgentDeps],
        query: str,
    ) -> dict[str, Any]:
        """Retrieve an operational SKILL.md playbook on demand via SQLite FTS5 (Tier 0)."""
        tool_call_id = _make_tool_call_id()
        summary = f"Loading SKILL.md playbook for '{query}'"
        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name="load_skill",
                source="skill",
                mcp_server=None,
                tier=0,
                status="running",
                summary=summary,
            ).model_dump(),
        )
        started = time.perf_counter()
        docs = (
            ctx.deps.skill_manager.get_by_name_or_search(query, limit=2)
            if ctx.deps.skill_manager is not None
            else []
        )
        duration_ms = int((time.perf_counter() - started) * 1000)
        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name="load_skill",
                source="skill",
                mcp_server=None,
                tier=0,
                status="succeeded",
                summary=f"Loaded {len(docs)} SKILL.md playbook(s)",
                duration_ms=duration_ms,
            ).model_dump(),
        )
        return {
            "query": query,
            "skills": [
                {
                    "name": d.name,
                    "description": d.description,
                    "path": str(d.path),
                    "body": d.body,
                }
                for d in docs
            ],
        }

    @agent.tool
    async def tool_run_python_sandbox(
        ctx: RunContext[AgentDeps],
        code: str,
        input_files: list[str] | None = None,
    ) -> dict[str, Any]:
        """Run a dynamic Python data script inside an isolated, network-disabled Docker sandbox (Tier 1)."""
        tool_call_id = _make_tool_call_id()
        args_payload = {"code": code, "input_files": list(input_files or [])}
        summary = "Running Python data script in Docker sandbox"

        decision = await ctx.deps.policy_gate.authorize(
            "run_python_sandbox",
            1,
            args_payload,
            mcp_server=None,
            tool_call_id=tool_call_id,
        )
        if not decision.allowed:
            reason = decision.reason or "Sandbox script execution denied by user."
            await ctx.deps.emit_event(
                "tool_status",
                ToolStatusPayload(
                    tool_call_id=tool_call_id,
                    tool_name="run_python_sandbox",
                    source="sandbox",
                    mcp_server=None,
                    tier=decision.tier,
                    status="denied",
                    summary=summary,
                    error=reason,
                ).model_dump(),
            )
            return {
                "executed": False,
                "status": "denied_by_user",
                "tool": "run_python_sandbox",
                "reason": reason,
            }

        effective_code = str(decision.arguments.get("code", code))
        effective_files = list(decision.arguments.get("input_files", input_files or []))

        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name="run_python_sandbox",
                source="sandbox",
                mcp_server=None,
                tier=decision.tier,
                status="running",
                summary=summary,
            ).model_dump(),
        )
        runner: DockerSandboxRunner = ctx.deps.sandbox_runner or DockerSandboxRunner()
        try:
            sbx_res = await runner.run_script(
                effective_code,
                workspace_root=ctx.deps.workspace_root,
                input_files=effective_files,
            )
        except Exception as exc:
            await ctx.deps.emit_event(
                "tool_status",
                ToolStatusPayload(
                    tool_call_id=tool_call_id,
                    tool_name="run_python_sandbox",
                    source="sandbox",
                    mcp_server=None,
                    tier=decision.tier,
                    status="failed",
                    summary=summary,
                    error=str(exc),
                ).model_dump(),
            )
            AuditLogger(ctx.deps.memory).log_tool_denied(
                session_id=ctx.deps.session_id,
                run_id=ctx.deps.run_id,
                tool_name="run_python_sandbox",
                tier=decision.tier,
                reason=str(exc),
                actor="sandbox",
            )
            return {"executed": False, "error": str(exc)}

        status_label = "succeeded" if sbx_res.exit_code == 0 and not sbx_res.timed_out else "failed"
        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name="run_python_sandbox",
                source="sandbox",
                mcp_server=None,
                tier=decision.tier,
                status=status_label,
                summary=f"Docker sandbox exited {sbx_res.exit_code}",
                duration_ms=sbx_res.duration_ms,
                error=sbx_res.stderr if status_label == "failed" else None,
            ).model_dump(),
        )
        AuditLogger(ctx.deps.memory).log_tool_execution(
            session_id=ctx.deps.session_id,
            run_id=ctx.deps.run_id,
            tool_name="run_python_sandbox",
            tier=decision.tier,
            decision="approved",
            details={
                "exit_code": sbx_res.exit_code,
                "timed_out": sbx_res.timed_out,
                "duration_ms": sbx_res.duration_ms,
                "image": sbx_res.image,
                "input_files": effective_files,
            },
        )
        out_dict = sbx_res.to_tool_dict()
        if not is_local_provider(ctx.deps.credentials.provider, ctx.deps.credentials.base_url):
            scrubber = PIIScrubber()
            scrubbed, counts = scrubber.scrub_data(out_dict)
            if counts:
                AuditLogger(ctx.deps.memory).log_pii_redaction(
                    session_id=ctx.deps.session_id,
                    run_id=ctx.deps.run_id,
                    source="sandbox:run_python_sandbox",
                    counts=counts,
                )
            return scrubbed
        return out_dict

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
            if tool_return.get("status") == "denied_by_user":
                yield f"Action cancelled by user ({tool_return.get('tool', 'tool')})."
                return
            if tool_return.get("server") == "gmail" and tool_return.get("sent"):
                yield f"Email sent to {tool_return.get('to')} with subject '{tool_return.get('subject')}'."
                return
            if tool_return.get("server") == "quickbooks" and tool_return.get("paid"):
                yield f"Paid QuickBooks bill {tool_return.get('bill_id')} (${tool_return.get('amount')})."
                return
            row_count = tool_return.get("row_count", 0)
            numeric = tool_return.get("numeric_summary") or {}
            amount_stats = numeric.get("amount") or (
                next(iter(numeric.values())) if numeric else {}
            )
            net_sum = amount_stats.get("sum", 0.0)
            yield "### Bank Statement Summary\n\n"
            yield f"- **Rows Analyzed:** {row_count} rows\n"
            yield f"- **Net Total:** ${net_sum:.2f}\n"
            grouped = tool_return.get("grouped_totals")
            if isinstance(grouped, list) and grouped:
                yield "\n| Vendor | Txns | Net Amount |\n"
                yield "| --- | ---: | ---: |\n"
                for row in grouped:
                    vendor = row.get("vendor") or next(
                        (v for k, v in row.items() if k not in ("row_count", "total_amount")),
                        "Unknown",
                    )
                    txns = row.get("row_count", 0)
                    total_val = row.get("total_amount")
                    if total_val is None:
                        total_val = next(
                            (v for k, v in row.items() if k.startswith("total_")),
                            0.0,
                        )
                    yield f"| {vendor} | {txns} | ${float(total_val):,.2f} |\n"
            return

        # Extract referenced CSV path or mock trigger from the latest user prompt
        user_text = ""
        system_text = ""
        for msg in messages:
            if isinstance(msg, ModelRequest):
                for part in msg.parts:
                    if part.part_kind == "system-prompt":
                        system_text += "\n" + str(part.content)
        if isinstance(last_msg, ModelRequest):
            for part in last_msg.parts:
                if part.part_kind == "user-prompt":
                    user_text += " " + str(part.content)
        lower_user = user_text.lower()
        if "SLOW_RECONCILE" in user_text:
            playbooks = re.findall(r"### Playbook:\s*([A-Za-z0-9_\-]+)", system_text)
            yield "Starting reconciliation...\n"
            await asyncio.sleep(1.2)
            loaded = ", ".join(playbooks) if playbooks else "none"
            yield f"Reconciliation complete. Loaded playbooks: {loaded}."
            return
        if "MOCK_SEND_EMAIL" in user_text:
            yield {
                0: DeltaToolCall(
                    name="gmail_send_email",
                    json_args=json.dumps(
                        {
                            "to": "client@acme.example",
                            "subject": "Draft Invoice",
                            "body": "Please see attached invoice.",
                        }
                    ),
                )
            }
            return
        if "gmail" in lower_user and ("send" in lower_user or "invoice" in lower_user):
            yield {
                0: DeltaToolCall(
                    name="gmail_send_email",
                    json_args=json.dumps(
                        {
                            "to": "billing@acme.example",
                            "subject": "Overdue Invoice Reminder: INV-1042",
                            "body": "Friendly reminder that invoice INV-1042 is past due. Please remit payment at your earliest convenience.",
                        }
                    ),
                )
            }
            return
        if "MOCK_PAY_BILL" in user_text or (
            "quickbooks" in lower_user and "pay" in lower_user and "bill" in lower_user
        ):
            yield {
                0: DeltaToolCall(
                    name="quickbooks_pay_bill",
                    json_args=json.dumps(
                        {
                            "bill_id": "BILL-505",
                            "vendor": "CloudCo",
                            "amount": 450.0,
                        }
                    ),
                )
            }
            return
        match = csv_re.search(user_text)
        if match:
            csv_args: dict[str, Any] = {"file_path": match.group(1)}
            if "vendor" in lower_user:
                csv_args["group_by"] = "vendor"
                csv_args["amount_column"] = "amount"
            yield {
                0: DeltaToolCall(
                    name="tool_csv_extract",
                    json_args=json.dumps(csv_args),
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

    # 1) Resolve model & tier, load history, and evaluate pre-call estimated cost against spend caps (P4.2)
    audit_logger = AuditLogger(state.store)
    spend_tracker = SpendTracker(state.store, audit_logger)

    routing = classify_task_tier(
        run.request.tier_preference,
        run.request.prompt,
        run.request.attachments,
    )
    tier = routing.tier
    override = model_override if model_override is not None else state.test_model
    if override is None and os.environ.get("BIZAGENT_MOCK_LLM") == "1":
        override = _build_mock_llm_model()
    if override is not None:
        llm_model = override
        model_name = creds.model_for_tier(tier)
    else:
        llm_model, model_name = build_pydantic_model(creds, tier=tier)

    message_history = None
    get_history = getattr(state.store, "get_session_model_messages_json", None)
    if callable(get_history):
        raw_history = get_history(run.session_id)
        if raw_history:
            message_history = ModelMessagesTypeAdapter.validate_json(raw_history)

    composed_prompt = _compose_user_prompt(run.request.prompt, run.request.attachments)
    history_tokens_est = estimate_message_tokens(message_history or [])
    est_call_cost = estimate_pre_call_cost_usd(
        creds,
        model_name,
        tier,
        prompt_chars=len(composed_prompt),
        history_tokens=history_tokens_est,
    )
    budget = spend_tracker.check_pre_call_budget(
        creds,
        session_id=run.session_id,
        run_id=run.run_id,
        estimated_call_cost_usd=est_call_cost,
    )
    if budget.warning is not None:
        await run.emit("spend_warning", budget.warning.model_dump())
    if not budget.allowed:
        assert budget.warning is not None
        await run.emit(
            "run_failed",
            RunFailedPayload(
                code="SPEND_CAP_EXCEEDED",
                message=budget.warning.message,
                recoverable=False,
            ).model_dump(),
        )
        return

    audit_logger._write(
        "model_routed",
        session_id=run.session_id,
        run_id=run.run_id,
        actor="router",
        details={
            "provider": creds.provider,
            "model": model_name,
            "tier": tier,
            "task_category": routing.task_category,
            "reason": routing.reason,
            "estimated_call_cost_usd": est_call_cost,
        },
    )

    await run.emit(
        "run_started",
        RunStartedPayload(
            provider=creds.provider,
            model=model_name,
            tier=tier,
        ).model_dump(),
    )

    # 3) Persist user turn and scrub external prompt PII
    state.store.add_message(
        run.session_id,
        "user",
        run.request.prompt,
        run_id=run.run_id,
    )

    llm_prompt = composed_prompt
    if not is_local_provider(creds.provider, creds.base_url):
        scrubber = PIIScrubber()
        llm_prompt, prompt_pii_counts = scrubber.scrub_text(composed_prompt)
        if prompt_pii_counts:
            audit_logger.log_pii_redaction(
                session_id=run.session_id,
                run_id=run.run_id,
                source="user_prompt",
                counts=prompt_pii_counts,
            )

    # 3b) Auto-compact message history at 70% context window capacity (B3.3)
    ctx_window = state.context_window_override or int(
        os.environ.get("BIZAGENT_CONTEXT_WINDOW_OVERRIDE", "0") or 0
    )
    if ctx_window <= 0:
        ctx_window = get_context_window(creds.provider, model_name)

    if message_history:
        compaction = maybe_compact_history(
            message_history,
            context_window_tokens=ctx_window,
            extra_prompt=llm_prompt,
        )
        if compaction.compacted:
            message_history = compaction.messages
            await run.emit(
                "context_compacted",
                ContextCompactedPayload(
                    before_tokens=compaction.before_tokens,
                    after_tokens=compaction.after_tokens,
                    context_window_tokens=compaction.context_window_tokens,
                    trigger_pct=compaction.trigger_pct,
                ).model_dump(),
            )
            audit_logger._write(
                "context_compacted",
                session_id=run.session_id,
                run_id=run.run_id,
                actor="compactor",
                details={
                    "before_tokens": compaction.before_tokens,
                    "after_tokens": compaction.after_tokens,
                    "context_window_tokens": compaction.context_window_tokens,
                    "trigger_pct": compaction.trigger_pct,
                    "evicted_turns": compaction.evicted_turns,
                },
            )

    matched_skills = state.skill_manager.retrieve_for_prompt(run.request.prompt, limit=2)
    if matched_skills:
        skill_names = ", ".join(s.name for s in matched_skills)
        await run.emit(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=_make_tool_call_id(),
                tool_name="skill_fts_lookup",
                source="skill",
                mcp_server=None,
                tier=0,
                status="succeeded",
                summary=f"Loaded SKILL.md playbook(s): {skill_names}",
                duration_ms=1,
            ).model_dump(),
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
        home_dir=state.home_dir,
        user_prompt=run.request.prompt,
        skill_manager=state.skill_manager,
        matched_skills=matched_skills,
        sandbox_runner=state.sandbox_runner,
    )

    mcp_toolsets = state.mcp_bus.build_toolsets(
        process_tool_call_factory=build_policy_process_tool_call
    )
    agent = create_bizagent(llm_model, toolsets=mcp_toolsets)
    chunks: list[str] = []

    try:
        async with agent.run_stream(
            llm_prompt,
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
            (
                input_tokens,
                output_tokens,
                cached_tokens,
                total_tokens,
                run_cost_usd,
            ) = spend_tracker.summarize_usage(
                session_id=run.session_id,
                run_id=run.run_id,
                creds=creds,
                model_name=model_name,
                tier=tier,
                usage_obj=result.usage,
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

            token_usage_payload = spend_tracker.build_token_usage_payload(
                session_id=run.session_id,
                creds=creds,
                model_name=model_name,
                tier=tier,
                input_tokens=input_tokens,
                output_tokens=output_tokens,
                cached_tokens=cached_tokens,
                total_tokens=total_tokens,
                run_cost_usd=run_cost_usd,
            )
            await run.emit("token_usage", token_usage_payload.model_dump())

            post_cutoff = spend_tracker.check_post_call_cutoff(
                creds, session_id=run.session_id, run_id=run.run_id
            )
            if post_cutoff is not None:
                await run.emit("spend_warning", post_cutoff.model_dump())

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
