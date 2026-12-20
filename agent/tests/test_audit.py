"""Unit tests for AuditLogger secret redaction and RunUsage SpendTracker caps (B2.5)."""

from __future__ import annotations

from pathlib import Path

from pydantic import SecretStr
from pydantic_ai.usage import RunUsage

from bizagent.audit import AuditLogger, SpendTracker
from bizagent.memory import SQLiteMemoryStore
from bizagent.router import BYOKCredentials


def test_audit_logger_scrubs_secrets_before_persisting(tmp_path: Path) -> None:
    store = SQLiteMemoryStore(tmp_path / "state.db")
    try:
        logger = AuditLogger(store)
        logger.log_tool_execution(
            session_id="ses_1",
            run_id="run_1",
            tool_name="gmail_send_email",
            tier=1,
            decision="approved",
            details={
                "api_key": "sk-secret-key-999999999999",
                "note": "Failed using sk-inlineSecretToken1234567890",
                "to": "billing@acme.example",
            },
        )
        entries = store.list_audit_logs(session_id="ses_1")
        assert len(entries) == 1
        d = entries[0]["details"]
        assert d["api_key"] == "[REDACTED]"
        assert "sk-inlineSecretToken1234567890" not in d["note"]
        assert "[REDACTED_SECRET]" in d["note"]
        assert d["to"] == "billing@acme.example"
    finally:
        store.close()


def test_spend_tracker_warnings_cutoffs_and_run_usage(tmp_path: Path) -> None:
    store = SQLiteMemoryStore(tmp_path / "state.db")
    try:
        ses = store.create_session("Budget Test")
        creds = BYOKCredentials(
            provider="openai",
            api_key=SecretStr("sk-test-budget"),
            daily_cap_usd=2.0,
            monthly_cap_usd=10.0,
        )
        tracker = SpendTracker(store)

        # Under 80% -> allowed, no warning
        res0 = tracker.check_pre_call_budget(creds, session_id=ses.session_id, run_id="run_0")
        assert res0.allowed is True
        assert res0.warning is None

        # Seed $1.70 (85% of $2.00 daily cap) -> allowed with warning
        store.add_message(ses.session_id, "assistant", "prior", cost_usd=1.70)
        res1 = tracker.check_pre_call_budget(creds, session_id=ses.session_id, run_id="run_1")
        assert res1.allowed is True
        assert res1.warning is not None
        assert res1.warning.severity == "warning"
        assert res1.warning.period == "daily"

        # Estimated $0.50 call pushes over $2.00 cap -> blocked & logged in audit_log
        res2 = tracker.check_pre_call_budget(
            creds, session_id=ses.session_id, run_id="run_2", estimated_call_cost_usd=0.50
        )
        assert res2.allowed is False
        assert res2.warning is not None
        assert res2.warning.severity == "cutoff_blocked"
        assert any(e["event_type"] == "spend_cutoff" for e in store.list_audit_logs())

        # Summarize PydanticAI RunUsage and verify llm_usage audit entry
        usage = RunUsage(input_tokens=10_000, output_tokens=2_000)
        inp, out, cached, total, cost = tracker.summarize_usage(
            session_id=ses.session_id,
            run_id="run_3",
            creds=creds,
            model_name="gpt-4o-mini",
            tier="tier_fast",
            usage_obj=usage,
        )
        assert (inp, out, cached, total) == (10_000, 2_000, 0, 12_000)
        assert cost > 0
        assert any(e["event_type"] == "llm_usage" for e in store.list_audit_logs())
    finally:
        store.close()
