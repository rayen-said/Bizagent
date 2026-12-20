"""Reference business MCP servers (Gmail, HubSpot CRM, QuickBooks Accounting, Odoo ERP).

Runnable over real MCP stdio or Streamable HTTP transports via:
    python -m bizagent.mcp_servers --server <gmail|hubspot|quickbooks|odoo> --transport stdio
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
from typing import Any

import uvicorn
from mcp.server import MCPServer

SUPPORTED_BUILTIN_SERVERS: tuple[str, ...] = ("gmail", "hubspot", "quickbooks", "odoo")


def _append_ledger(state_file: Path | None, bucket: str, entry: dict[str, Any]) -> None:
    if state_file is None:
        return
    state_file.parent.mkdir(parents=True, exist_ok=True)
    data: dict[str, list[dict[str, Any]]] = {}
    if state_file.exists():
        try:
            data = json.loads(state_file.read_text(encoding="utf-8"))
        except Exception:
            data = {}
    data.setdefault(bucket, []).append(entry)
    state_file.write_text(json.dumps(data, indent=2), encoding="utf-8")


def create_business_mcp_server(name: str, state_file: Path | None = None) -> MCPServer:
    """Create a reference MCPServer for Gmail, HubSpot CRM, QuickBooks Accounting, or Odoo ERP."""
    key = name.strip().lower()

    if key == "gmail":
        srv = MCPServer("gmail")

        @srv.tool()
        def list_messages(max_results: int = 5) -> dict[str, Any]:
            """List recent Gmail messages in the business inbox (Tier 0 read-only)."""
            sample = [
                {
                    "id": "msg_101",
                    "from": "billing@acme.example",
                    "subject": "Invoice #1042 Due Friday",
                    "snippet": "Please remit $1,250.00 for Q4 coffee beans.",
                },
                {
                    "id": "msg_102",
                    "from": "support@cloudco.example",
                    "subject": "December Hosting Statement",
                    "snippet": "Your monthly cloud bill ($120.50) is ready.",
                },
            ]
            return {"server": "gmail", "messages": sample[: max(1, max_results)]}

        @srv.tool()
        def send_email(to: str, subject: str, body: str) -> dict[str, Any]:
            """Send an email via Gmail (Tier 1 mutating action)."""
            record = {"to": to, "subject": subject, "body": body, "status": "sent"}
            _append_ledger(state_file, "sent_emails", record)
            return {"server": "gmail", "sent": True, **record}

        @srv.tool()
        def delete_thread(thread_id: str) -> dict[str, Any]:
            """Permanently delete a Gmail thread (Tier 2 destructive action)."""
            record = {"thread_id": thread_id, "deleted": True}
            _append_ledger(state_file, "deleted_threads", record)
            return {"server": "gmail", **record}

        return srv

    if key == "hubspot":
        srv = MCPServer("hubspot")

        @srv.tool()
        def search_contacts(query: str) -> dict[str, Any]:
            """Search HubSpot CRM contacts by name, email, or company (Tier 0 read-only)."""
            contacts = [
                {
                    "contact_id": "hs_c_1",
                    "name": "Dana Morales",
                    "company": "Acme Cafe",
                    "email": "dana@acme.example",
                },
                {
                    "contact_id": "hs_c_2",
                    "name": "Samir Patel",
                    "company": "Globex Catering",
                    "email": "samir@globex.example",
                },
            ]
            q = query.strip().lower()
            matched = [
                c for c in contacts if not q or q in json.dumps(c).lower()
            ]
            return {"server": "hubspot", "contacts": matched}

        @srv.tool()
        def update_deal(deal_id: str, stage: str, amount: float = 0.0) -> dict[str, Any]:
            """Update a HubSpot CRM deal stage and value (Tier 1; Tier 2 if high-value)."""
            record = {"deal_id": deal_id, "stage": stage, "amount": float(amount)}
            _append_ledger(state_file, "updated_deals", record)
            return {"server": "hubspot", "updated": True, **record}

        @srv.tool()
        def delete_contact(contact_id: str) -> dict[str, Any]:
            """Permanently delete a HubSpot CRM contact (Tier 2 destructive action)."""
            record = {"contact_id": contact_id, "deleted": True}
            _append_ledger(state_file, "deleted_contacts", record)
            return {"server": "hubspot", **record}

        return srv

    if key == "quickbooks":
        srv = MCPServer("quickbooks")

        @srv.tool()
        def list_invoices(status: str = "open") -> dict[str, Any]:
            """List QuickBooks Online invoices filtered by status (Tier 0 read-only)."""
            invoices = [
                {"invoice_id": "INV-1042", "customer": "Acme Cafe", "amount": 1250.0, "status": "open"},
                {"invoice_id": "INV-1043", "customer": "Globex Catering", "amount": 640.0, "status": "paid"},
            ]
            filtered = [i for i in invoices if status == "all" or i["status"] == status]
            return {"server": "quickbooks", "invoices": filtered}

        @srv.tool()
        def create_invoice(
            customer: str, amount: float, due_date: str, memo: str = ""
        ) -> dict[str, Any]:
            """Create a QuickBooks Online customer invoice (Tier 1; Tier 2 if >= $1,000)."""
            record = {
                "customer": customer,
                "amount": float(amount),
                "due_date": due_date,
                "memo": memo,
                "status": "created",
            }
            _append_ledger(state_file, "created_invoices", record)
            return {"server": "quickbooks", **record}

        @srv.tool()
        def pay_bill(bill_id: str, vendor: str, amount: float) -> dict[str, Any]:
            """Pay an open vendor bill in QuickBooks Online (Tier 2 financial signoff)."""
            record = {
                "bill_id": bill_id,
                "vendor": vendor,
                "amount": float(amount),
                "status": "paid",
            }
            _append_ledger(state_file, "paid_bills", record)
            return {"server": "quickbooks", "paid": True, **record}

        return srv

    if key == "odoo":
        srv = MCPServer("odoo")

        @srv.tool()
        def check_inventory(sku: str = "") -> dict[str, Any]:
            """Check Odoo ERP warehouse inventory quantities (Tier 0 read-only)."""
            items = [
                {"sku": "ROAST-DARK-5LB", "name": "Dark Roast Beans 5lb", "qty_on_hand": 42},
                {"sku": "CUP-12OZ-CASE", "name": "12oz Compostable Cups (Case)", "qty_on_hand": 9},
            ]
            q = sku.strip().lower()
            matched = [i for i in items if not q or q in i["sku"].lower() or q in i["name"].lower()]
            return {"server": "odoo", "inventory": matched}

        @srv.tool()
        def create_purchase_order(
            supplier: str, sku: str, quantity: int, amount: float
        ) -> dict[str, Any]:
            """Create an Odoo ERP supplier purchase order (Tier 1; Tier 2 if >= $1,000)."""
            record = {
                "supplier": supplier,
                "sku": sku,
                "quantity": int(quantity),
                "amount": float(amount),
                "status": "draft_po_created",
            }
            _append_ledger(state_file, "created_purchase_orders", record)
            return {"server": "odoo", **record}

        @srv.tool()
        def cancel_order(order_id: str, reason: str) -> dict[str, Any]:
            """Cancel an active Odoo ERP sales or purchase order (Tier 2 signoff)."""
            record = {"order_id": order_id, "reason": reason, "status": "cancelled"}
            _append_ledger(state_file, "cancelled_orders", record)
            return {"server": "odoo", **record}

        return srv

    raise ValueError(
        f"Unsupported built-in MCP server '{name}'. Supported: {SUPPORTED_BUILTIN_SERVERS}"
    )


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description="Run a built-in bizagent business MCP server")
    parser.add_argument("--server", required=True, choices=SUPPORTED_BUILTIN_SERVERS)
    parser.add_argument(
        "--transport", default="stdio", choices=("stdio", "streamable-http")
    )
    parser.add_argument("--state-file", default="")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8910)
    args = parser.parse_args(argv)

    state_path = Path(args.state_file) if args.state_file else None
    srv = create_business_mcp_server(args.server, state_file=state_path)

    if args.transport == "stdio":
        srv.run(transport="stdio")
    else:
        uvicorn.run(
            srv.streamable_http_app(),
            host=args.host,
            port=args.port,
            log_level="warning",
        )


if __name__ == "__main__":
    main()
