"""Unit tests for the 3-Tier Permission Engine (policy.py)."""

from __future__ import annotations

import json
from pathlib import Path

from bizagent.policy import PolicyEngine


def test_tier0_local_and_readonly_mcp_tools_auto_allow() -> None:
    engine = PolicyEngine()
    for tool_name, server in (
        ("csv_extract", None),
        ("pdf_extract", None),
        ("sqlite_query", None),
        ("gmail_list_messages", "gmail"),
        ("hubspot_search_contacts", "hubspot"),
        ("quickbooks_list_invoices", "quickbooks"),
        ("odoo_check_inventory", "odoo"),
    ):
        cls = engine.classify(tool_name, {"query": "acme"}, mcp_server=server)
        assert cls.tier == 0
        assert cls.tier2_challenge is None


def test_tier1_mutations_and_fail_closed_unknown_tools() -> None:
    engine = PolicyEngine()

    email_cls = engine.classify(
        "gmail_send_email",
        {"to": "client@acme.example", "subject": "Invoice #1042", "body": "Attached."},
        mcp_server="gmail",
    )
    assert email_cls.tier == 1
    assert email_cls.tier2_challenge is None
    assert email_cls.preview.format == "diff"
    assert "+ to: client@acme.example" in email_cls.preview.content
    assert set(email_cls.preview.editable_fields) == {"to", "subject", "body"}

    # Standard sub-threshold invoice creation is Tier 1
    inv_cls = engine.classify(
        "quickbooks_create_invoice",
        {"customer": "Acme", "amount": 450.0, "due_date": "2026-12-31"},
        mcp_server="quickbooks",
    )
    assert inv_cls.tier == 1

    # Unrecognized MCP tool must fail closed to Tier 1 (never Tier 0)
    unknown_cls = engine.classify("custom_mystery_action", {"x": 1}, mcp_server="custom")
    assert unknown_cls.tier == 1


def test_tier2_high_risk_verbs_high_value_escalation_and_pin_mode() -> None:
    engine = PolicyEngine(high_value_threshold_usd=1000.0, pin_configured=False)

    pay_cls = engine.classify(
        "quickbooks_pay_bill",
        {"bill_id": "BILL-99", "vendor": "AWS", "amount": 250.0},
        mcp_server="quickbooks",
    )
    assert pay_cls.tier == 2
    assert pay_cls.tier2_challenge is not None
    assert pay_cls.tier2_challenge.mode == "phrase"
    assert pay_cls.tier2_challenge.expected_phrase == "CONFIRM PAY BILL"

    del_cls = engine.classify(
        "hubspot_delete_contact", {"contact_id": "C-12"}, mcp_server="hubspot"
    )
    assert del_cls.tier == 2
    assert del_cls.tier2_challenge is not None
    assert del_cls.tier2_challenge.expected_phrase == "CONFIRM DELETE CONTACT"

    # Tier 1 purchase order >= $1,000 escalates to Tier 2
    po_cls = engine.classify(
        "odoo_create_purchase_order",
        {"supplier": "BeanCo", "sku": "ROAST-1", "quantity": 50, "amount": 1500.0},
        mcp_server="odoo",
    )
    assert po_cls.tier == 2
    assert "escalated" in po_cls.risk_reason.lower()
    assert po_cls.tier2_challenge is not None
    assert po_cls.tier2_challenge.mode == "phrase"

    # PIN mode generates pin challenge without exposing phrase
    pin_engine = PolicyEngine(pin_configured=True)
    pin_cls = pin_engine.classify("odoo_cancel_order", {"order_id": "SO-5"}, mcp_server="odoo")
    assert pin_cls.tier == 2
    assert pin_cls.tier2_challenge is not None
    assert pin_cls.tier2_challenge.mode == "pin"
    assert pin_cls.tier2_challenge.expected_phrase is None


def test_policy_json_overrides(tmp_path: Path) -> None:
    (tmp_path / "policy.json").write_text(
        json.dumps(
            {
                "tool_tiers": {"gmail_send_email": 2},
                "high_value_threshold_usd": 500.0,
            }
        ),
        encoding="utf-8",
    )
    engine = PolicyEngine.from_home(tmp_path)
    cls = engine.classify("gmail_send_email", {"to": "a@b.com"}, mcp_server="gmail")
    assert cls.tier == 2
    assert engine.high_value_threshold_usd == 500.0
