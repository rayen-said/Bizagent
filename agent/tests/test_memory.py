"""Tests for SQLite state.db persistence, FTS5 indexes, approvals, and immutable audit_log."""

from __future__ import annotations

import sqlite3
from datetime import datetime, timedelta, timezone
from pathlib import Path

import httpx
import pytest

from bizagent.memory import SQLiteMemoryStore
from bizagent.server import DaemonState, create_app


def test_sessions_messages_and_durability(tmp_path: Path) -> None:
    db_path = tmp_path / "state.db"
    store = SQLiteMemoryStore(db_path)
    assert store.check_health() is True

    ses = store.create_session("Invoice Reconciliation")
    store.add_message(
        ses.session_id,
        "user",
        "Check Acme Corp invoice #1042",
        run_id="run_1",
    )
    store.add_message(
        ses.session_id,
        "assistant",
        "Invoice #1042 totals $1,250.00.",
        run_id="run_1",
        model_messages_json='[{"kind":"request"}]',
        input_tokens=400,
        output_tokens=120,
        cost_usd=0.00125,
    )
    store.close()

    # Reopen from disk to confirm persistence
    reopened = SQLiteMemoryStore(db_path)
    try:
        sessions = reopened.list_sessions()
        assert len(sessions) == 1
        assert sessions[0].session_id == ses.session_id
        assert sessions[0].total_cost_usd == pytest.approx(0.00125)

        detail = reopened.get_session(ses.session_id)
        assert detail is not None
        assert len(detail.messages) == 2
        assert detail.messages[1].content == "Invoice #1042 totals $1,250.00."
        assert reopened.get_session_model_messages_json(ses.session_id) == '[{"kind":"request"}]'

        daily, monthly = reopened.get_spend_totals()
        assert daily == pytest.approx(0.00125)
        assert monthly == pytest.approx(0.00125)
    finally:
        reopened.close()


def test_fts5_messages_and_skills_search(tmp_path: Path) -> None:
    store = SQLiteMemoryStore(tmp_path / "state.db")
    try:
        ses = store.create_session("Bookkeeping")
        store.add_message(ses.session_id, "user", "Reconcile Stripe payout batch for December")
        store.add_message(ses.session_id, "assistant", "Found three unmatched vendor receipts")

        msg_hits = store.search_messages("Stripe payout")
        assert len(msg_hits) == 1
        assert msg_hits[0]["session_id"] == ses.session_id

        store.index_skill(
            "bank-reconciliation",
            "skills/bank-reconciliation/SKILL.md",
            "Match bank CSV debits against QuickBooks vendor bills and flag duplicates.",
        )
        store.index_skill(
            "invoice-chaser",
            "skills/invoice-chaser/SKILL.md",
            "Draft polite overdue invoice reminders after 30 days net.",
        )

        skill_hits = store.search_skills("QuickBooks duplicates")
        assert len(skill_hits) == 1
        assert skill_hits[0]["skill_name"] == "bank-reconciliation"
    finally:
        store.close()


def test_audit_log_is_append_only(tmp_path: Path) -> None:
    db_path = tmp_path / "state.db"
    store = SQLiteMemoryStore(db_path)
    try:
        audit_id = store.append_audit_log(
            "hitl_decision",
            session_id="ses_1",
            run_id="run_1",
            tool_name="gmail.send_email",
            tier=1,
            decision="approved",
            actor="user",
            details={"to": "client@example.com"},
        )
        logs = store.list_audit_logs(session_id="ses_1")
        assert len(logs) == 1
        assert logs[0]["audit_log_id"] == audit_id

        with pytest.raises(sqlite3.DatabaseError, match="append-only"):
            store._conn.execute(
                "UPDATE audit_log SET decision = 'denied' WHERE audit_log_id = ?",
                (audit_id,),
            )

        with pytest.raises(sqlite3.DatabaseError, match="append-only"):
            store._conn.execute(
                "DELETE FROM audit_log WHERE audit_log_id = ?",
                (audit_id,),
            )
    finally:
        store.close()


async def test_approval_queue_and_tier2_signoff_endpoint(tmp_path: Path) -> None:
    state = DaemonState(home_dir=tmp_path, auth_token="tok")
    app = create_app(state)
    headers = {"Authorization": "Bearer tok"}
    expires = (datetime.now(timezone.utc) + timedelta(minutes=10)).strftime(
        "%Y-%m-%dT%H:%M:%SZ"
    )

    async with app.router.lifespan_context(app):
        assert (tmp_path / "state.db").exists()
        ses = state.store.create_session("Wire Approval")
        state.store.create_approval(
            {
                "approval_id": "apr_tier2_test",
                "run_id": "run_wire_1",
                "session_id": ses.session_id,
                "tool_call_id": "tc_wire_1",
                "tool_name": "bank.send_wire",
                "mcp_server": "accounting",
                "tier": 2,
                "arguments": {"amount": 2500.0, "recipient": "Acme LLC"},
                "challenge": {"mode": "phrase", "expected_phrase": "CONFIRM WIRE"},
                "status": "pending",
                "expires_at": expires,
            }
        )

        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # Wrong phrase -> 403 APPROVAL_SIGNOFF_INVALID, remains pending
            bad = await client.post(
                "/v1/approvals/apr_tier2_test",
                headers=headers,
                json={
                    "run_id": "run_wire_1",
                    "decision": "approve",
                    "signoff": {"mode": "phrase", "value": "WRONG"},
                },
            )
            assert bad.status_code == 403
            assert bad.json()["error"]["code"] == "APPROVAL_SIGNOFF_INVALID"

            # Correct phrase -> 200 OK + immutable audit_log entry
            good = await client.post(
                "/v1/approvals/apr_tier2_test",
                headers=headers,
                json={
                    "run_id": "run_wire_1",
                    "decision": "approve",
                    "signoff": {"mode": "phrase", "value": "CONFIRM WIRE"},
                    "reason": "Verified vendor invoice",
                },
            )
            assert good.status_code == 200
            body = good.json()
            assert body["status"] == "approved"
            assert body["audit_log_id"].startswith("aud_")

            # Second submission -> 409 APPROVAL_ALREADY_RESOLVED
            dup = await client.post(
                "/v1/approvals/apr_tier2_test",
                headers=headers,
                json={"run_id": "run_wire_1", "decision": "deny"},
            )
            assert dup.status_code == 409
            assert dup.json()["error"]["code"] == "APPROVAL_ALREADY_RESOLVED"
