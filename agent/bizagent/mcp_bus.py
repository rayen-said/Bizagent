"""PydanticAI MCP client bus supporting stdio and Streamable HTTP business SaaS servers."""

from __future__ import annotations

import json
import os
import sys
import time
import uuid
from collections.abc import Callable, Sequence
from pathlib import Path
from typing import Any, Literal

from pydantic import BaseModel, Field, model_validator
from pydantic_ai import RunContext
from pydantic_ai.mcp import (
    AbstractToolset,
    CallToolFunc,
    MCPToolset,
    ProcessToolCallback,
    StdioTransport,
    StreamableHttpTransport,
)

from bizagent.audit import AuditLogger
from bizagent.mcp_servers import SUPPORTED_BUILTIN_SERVERS
from bizagent.pii import PIIScrubber
from bizagent.schemas import ToolStatusPayload


class MCPServerConfig(BaseModel):
    """Configuration for a single MCP server connected via stdio or Streamable HTTP."""

    name: str = Field(min_length=1)
    transport: Literal["stdio", "streamable_http"]
    enabled: bool = True
    description: str = ""
    # Stdio transport settings
    command: str | None = None
    args: list[str] = Field(default_factory=list)
    env: dict[str, str] = Field(default_factory=dict)
    cwd: str | None = None
    # Streamable HTTP transport settings
    url: str | None = None
    headers: dict[str, str] = Field(default_factory=dict)
    bearer_token_env: str | None = None

    @model_validator(mode="after")
    def _validate_transport_fields(self) -> MCPServerConfig:
        if self.transport == "stdio" and not self.command:
            raise ValueError(f"MCP server '{self.name}' with stdio transport requires 'command'")
        if self.transport == "streamable_http" and not self.url:
            raise ValueError(
                f"MCP server '{self.name}' with streamable_http transport requires 'url'"
            )
        return self


# Ready-to-enable external SaaS MCP server presets (Gmail, HubSpot CRM, QuickBooks Accounting, Odoo ERP)
KNOWN_MCP_PRESETS: dict[str, MCPServerConfig] = {
    "gmail": MCPServerConfig(
        name="gmail",
        transport="stdio",
        enabled=False,
        description="Gmail MCP server for reading inbox threads and sending customer emails",
        command="npx",
        args=["-y", "@gongrzhe/server-gmail-autoauth-mcp"],
    ),
    "hubspot": MCPServerConfig(
        name="hubspot",
        transport="stdio",
        enabled=False,
        description="Official HubSpot CRM MCP server for contacts, companies, and deals",
        command="npx",
        args=["-y", "@hubspot/mcp-server"],
        env={"PRIVATE_APP_ACCESS_TOKEN": "${HUBSPOT_ACCESS_TOKEN}"},
    ),
    "quickbooks": MCPServerConfig(
        name="quickbooks",
        transport="stdio",
        enabled=False,
        description="QuickBooks Online Accounting MCP server for invoices, expenses, and bills",
        command="npx",
        args=["-y", "quickbooks-mcp-server"],
        env={
            "QUICKBOOKS_CLIENT_ID": "${QUICKBOOKS_CLIENT_ID}",
            "QUICKBOOKS_CLIENT_SECRET": "${QUICKBOOKS_CLIENT_SECRET}",
        },
    ),
    "odoo": MCPServerConfig(
        name="odoo",
        transport="stdio",
        enabled=False,
        description="Odoo ERP MCP server for inventory, purchase orders, and sales orders",
        command="uvx",
        args=["mcp-server-odoo"],
        env={
            "ODOO_URL": "${ODOO_URL}",
            "ODOO_DB": "${ODOO_DB}",
            "ODOO_USERNAME": "${ODOO_USERNAME}",
            "ODOO_PASSWORD": "${ODOO_PASSWORD}",
        },
    ),
}


def builtin_stdio_server_configs(
    *,
    state_file: Path | None = None,
    servers: Sequence[str] = SUPPORTED_BUILTIN_SERVERS,
) -> list[MCPServerConfig]:
    """Build stdio MCPServerConfigs launching the built-in Gmail, HubSpot, QuickBooks, and Odoo servers."""
    configs: list[MCPServerConfig] = []
    for name in servers:
        cleaned = name.strip().lower()
        if cleaned not in SUPPORTED_BUILTIN_SERVERS:
            continue
        args = ["-m", "bizagent.mcp_servers", "--server", cleaned, "--transport", "stdio"]
        if state_file is not None:
            args.extend(["--state-file", str(state_file)])
        configs.append(
            MCPServerConfig(
                name=cleaned,
                transport="stdio",
                enabled=True,
                description=f"Built-in local reference MCP server for {cleaned}",
                command=sys.executable,
                args=args,
            )
        )
    return configs


def _expand_env_vars(mapping: dict[str, str]) -> dict[str, str]:
    expanded: dict[str, str] = {}
    for k, v in mapping.items():
        if v.startswith("${") and v.endswith("}") and len(v) > 3:
            env_name = v[2:-1]
            val = os.environ.get(env_name, "")
            if val:
                expanded[k] = val
        else:
            expanded[k] = v
    return expanded


class MCPBus:
    """Manages configured MCP servers and builds PydanticAI MCPToolset instances."""

    def __init__(self, servers: Sequence[MCPServerConfig] | None = None) -> None:
        self.servers: list[MCPServerConfig] = list(servers or [])

    @classmethod
    def from_home(cls, home_dir: Path) -> MCPBus:
        cfg_path = home_dir / "mcp_servers.json"
        if cfg_path.exists():
            raw = json.loads(cfg_path.read_text(encoding="utf-8"))
            items = raw.get("servers", raw) if isinstance(raw, dict) else raw
            configs = [MCPServerConfig.model_validate(item) for item in items]
            return cls(configs)

        if os.environ.get("BIZAGENT_ENABLE_BUILTIN_MCP") == "1":
            state_env = os.environ.get("BIZAGENT_MCP_STATE_FILE", "").strip()
            state_file = Path(state_env) if state_env else (home_dir / "mcp_state.json")
            selected_raw = os.environ.get("BIZAGENT_BUILTIN_MCP_SERVERS", "").strip()
            selected = (
                [s.strip() for s in selected_raw.split(",") if s.strip()]
                if selected_raw
                else list(SUPPORTED_BUILTIN_SERVERS)
            )
            return cls(builtin_stdio_server_configs(state_file=state_file, servers=selected))

        return cls([])

    def enabled_servers(self) -> list[MCPServerConfig]:
        return [s for s in self.servers if s.enabled]

    def build_transport(self, cfg: MCPServerConfig) -> StdioTransport | StreamableHttpTransport:
        if cfg.transport == "stdio":
            assert cfg.command is not None
            env = {**os.environ, **_expand_env_vars(cfg.env)}
            return StdioTransport(
                command=cfg.command,
                args=list(cfg.args),
                env=env,
                cwd=cfg.cwd,
            )

        assert cfg.url is not None
        headers = dict(cfg.headers)
        if cfg.bearer_token_env:
            token = os.environ.get(cfg.bearer_token_env, "").strip()
            if token:
                headers["Authorization"] = f"Bearer {token}"
        return StreamableHttpTransport(url=cfg.url, headers=headers or None)

    def build_toolsets(
        self,
        *,
        process_tool_call_factory: Callable[[str], ProcessToolCallback] | None = None,
    ) -> list[AbstractToolset[Any]]:
        """Instantiate prefixed PydanticAI MCPToolset objects for all enabled MCP servers."""
        toolsets: list[AbstractToolset[Any]] = []
        for cfg in self.enabled_servers():
            transport = self.build_transport(cfg)
            callback = (
                process_tool_call_factory(cfg.name)
                if process_tool_call_factory is not None
                else None
            )
            ts = MCPToolset(
                transport,
                id=cfg.name,
                process_tool_call=callback,
                max_retries=0,
            ).prefixed(cfg.name)
            toolsets.append(ts)
        return toolsets


def build_policy_process_tool_call(server_name: str) -> ProcessToolCallback:
    """Create a PydanticAI MCPToolset process_tool_call interceptor enforcing 3-Tier HITL policy."""

    async def _intercept(
        ctx: RunContext[Any],
        call_tool: CallToolFunc,
        raw_name: str,
        tool_args: dict[str, Any],
    ) -> Any:
        qualified_name = f"{server_name}_{raw_name}"
        tool_call_id = f"tc_{uuid.uuid4().hex[:16]}"
        summary = f"MCP {server_name}: {raw_name}"

        decision = await ctx.deps.policy_gate.authorize(
            qualified_name,
            None,
            dict(tool_args),
            mcp_server=server_name,
            tool_call_id=tool_call_id,
        )

        if not decision.allowed:
            reason = decision.reason or "Tool execution denied by user."
            await ctx.deps.emit_event(
                "tool_status",
                ToolStatusPayload(
                    tool_call_id=tool_call_id,
                    tool_name=qualified_name,
                    source="mcp",
                    mcp_server=server_name,
                    tier=decision.tier,
                    status="denied",
                    summary=summary,
                    error=reason,
                ).model_dump(),
            )
            return {
                "executed": False,
                "status": "denied_by_user",
                "tool": qualified_name,
                "reason": reason,
                "message": f"User denied execution of {qualified_name}. Do not retry this action.",
            }

        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name=qualified_name,
                source="mcp",
                mcp_server=server_name,
                tier=decision.tier,
                status="running",
                summary=summary,
            ).model_dump(),
        )

        started = time.perf_counter()
        try:
            result = await call_tool(raw_name, decision.arguments)
        except Exception as exc:
            duration_ms = int((time.perf_counter() - started) * 1000)
            await ctx.deps.emit_event(
                "tool_status",
                ToolStatusPayload(
                    tool_call_id=tool_call_id,
                    tool_name=qualified_name,
                    source="mcp",
                    mcp_server=server_name,
                    tier=decision.tier,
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
                tool_name=qualified_name,
                tier=decision.tier,
                decision="failed",
                actor="agent",
                details={"mcp_server": server_name, "error": str(exc)},
            )
            raise

        duration_ms = int((time.perf_counter() - started) * 1000)
        await ctx.deps.emit_event(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tool_call_id,
                tool_name=qualified_name,
                source="mcp",
                mcp_server=server_name,
                tier=decision.tier,
                status="succeeded",
                summary=summary,
                duration_ms=duration_ms,
            ).model_dump(),
        )
        ctx.deps.memory.append_audit_log(
            "tool_executed",
            session_id=ctx.deps.session_id,
            run_id=ctx.deps.run_id,
            tool_name=qualified_name,
            tier=decision.tier,
            decision="auto_allow" if decision.tier == 0 else "approved",
            actor="agent",
            details={
                "mcp_server": server_name,
                "duration_ms": duration_ms,
                "hitl_audit_log_id": decision.audit_log_id,
            },
        )
        if ctx.deps.credentials.provider != "ollama":
            scrubber = PIIScrubber()
            scrubbed, counts = scrubber.scrub_data(result)
            if counts:
                AuditLogger(ctx.deps.memory).log_pii_redaction(
                    session_id=ctx.deps.session_id,
                    run_id=ctx.deps.run_id,
                    source=f"mcp:{qualified_name}",
                    counts=counts,
                )
            return scrubbed
        return result

    return _intercept
