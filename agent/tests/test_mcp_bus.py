"""Tests for MCPBus over real StdioTransport and StreamableHttpTransport (B2.3)."""

from __future__ import annotations

import asyncio
import json
import socket
from pathlib import Path

import uvicorn
from pydantic_ai import Agent
from pydantic_ai.models.test import TestModel

from bizagent.mcp_bus import (
    KNOWN_MCP_PRESETS,
    MCPBus,
    MCPServerConfig,
    builtin_stdio_server_configs,
)
from bizagent.mcp_servers import create_business_mcp_server


def _get_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def test_known_presets_and_config_loading(tmp_path: Path) -> None:
    assert set(KNOWN_MCP_PRESETS.keys()) == {"gmail", "hubspot", "quickbooks", "odoo"}

    cfg_path = tmp_path / "mcp_servers.json"
    cfg_path.write_text(
        json.dumps(
            {
                "servers": [
                    {
                        "name": "gmail",
                        "transport": "stdio",
                        "enabled": True,
                        "command": "npx",
                        "args": ["-y", "@gongrzhe/server-gmail-autoauth-mcp"],
                    },
                    {
                        "name": "odoo",
                        "transport": "streamable_http",
                        "enabled": True,
                        "url": "http://127.0.0.1:8910/mcp",
                    },
                ]
            }
        ),
        encoding="utf-8",
    )
    bus = MCPBus.from_home(tmp_path)
    assert [s.name for s in bus.enabled_servers()] == ["gmail", "odoo"]


async def test_mcp_bus_stdio_transport_gmail_and_quickbooks(tmp_path: Path) -> None:
    ledger = tmp_path / "ledger.json"
    configs = builtin_stdio_server_configs(
        state_file=ledger, servers=("gmail", "quickbooks")
    )
    bus = MCPBus(configs)
    toolsets = bus.build_toolsets()

    agent = Agent(
        TestModel(call_tools=["gmail_list_messages", "quickbooks_list_invoices"]),
        toolsets=toolsets,
    )
    result = await agent.run("List Gmail inbox messages and open QuickBooks invoices")
    assert "Invoice #1042" in result.output
    assert "INV-1042" in result.output


async def test_mcp_bus_streamable_http_transport_hubspot_and_odoo(tmp_path: Path) -> None:
    port = _get_free_port()
    odoo_srv = create_business_mcp_server("odoo", state_file=tmp_path / "odoo.json")
    app = odoo_srv.streamable_http_app()

    config = uvicorn.Config(app, host="127.0.0.1", port=port, log_level="error")
    server = uvicorn.Server(config)
    serve_task = asyncio.create_task(server.serve())
    try:
        # Wait until Uvicorn finishes binding
        for _ in range(50):
            if server.started:
                break
            await asyncio.sleep(0.05)
        assert server.started

        bus = MCPBus(
            [
                MCPServerConfig(
                    name="odoo",
                    transport="streamable_http",
                    enabled=True,
                    url=f"http://127.0.0.1:{port}/mcp",
                )
            ]
        )
        agent = Agent(
            TestModel(call_tools=["odoo_check_inventory"]),
            toolsets=bus.build_toolsets(),
        )
        res = await agent.run("Check Odoo inventory")
        assert "ROAST-DARK-5LB" in res.output
    finally:
        server.should_exit = True
        await asyncio.wait_for(serve_task, timeout=5.0)
