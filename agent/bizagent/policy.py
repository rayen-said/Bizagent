"""3-Tier Permission Engine and HITL approval policy classification."""

from __future__ import annotations

import asyncio
import json
import re
import uuid
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import TYPE_CHECKING, Any, Literal

from bizagent.deps import PolicyDecision, PolicyGate
from bizagent.schemas import (
    ApprovalPreview,
    ApprovalRequiredPayload,
    Tier2Challenge,
    ToolStatusPayload,
)

if TYPE_CHECKING:
    from bizagent.server import DaemonState, RunRecord

PermissionTier = Literal[0, 1, 2]

DEFAULT_HIGH_VALUE_THRESHOLD_USD = 1000.0

# Explicit read-only Tier 0 tool names (local + MCP)
_TIER0_EXACT: frozenset[str] = frozenset(
    {
        "csv_extract",
        "pdf_extract",
        "sqlite_query",
        "tool_csv_extract",
        "tool_pdf_extract",
        "tool_sqlite_query",
    }
)

# Read-only MCP tool prefixes (applied to unprefixed tool verb)
_TIER0_PREFIXES: tuple[str, ...] = (
    "list_",
    "get_",
    "search_",
    "read_",
    "fetch_",
    "check_",
    "find_",
    "inspect_",
    "query_",
    "describe_",
)

# High-risk / irreversible Tier 2 tool verb patterns
_TIER2_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(r"(^|_)(pay_bill|send_wire|wire_transfer|transfer_funds|approve_payroll)$", re.IGNORECASE),
    re.compile(r"(^|_)(void_invoice|refund|chargeback)(_|$)", re.IGNORECASE),
    re.compile(r"(^|_)(delete|purge|destroy|drop|terminate|revoke)(_|$)", re.IGNORECASE),
    re.compile(r"(^|_)(cancel_order|bulk_delete|close_account)(_|$)", re.IGNORECASE),
)

# Standard mutating Tier 1 tool verb patterns (confirm-once [y/N/edit])
_TIER1_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(r"(^|_)(send_email|create_draft|reply|forward)(_|$)", re.IGNORECASE),
    re.compile(r"(^|_)(run_python_sandbox|python_sandbox)(_|$)", re.IGNORECASE),
    re.compile(r"(^|_)(create|update|edit|patch|record|add|post|schedule|sync)(_|$)", re.IGNORECASE),
)

_AMOUNT_KEYS: tuple[str, ...] = ("amount", "total", "total_amount", "payment_amount", "value")


@dataclass
class ToolClassification:
    """Computed permission tier, diff preview, and optional Tier 2 challenge for a tool call."""

    tool_name: str
    mcp_server: str | None
    tier: PermissionTier
    title: str
    risk_reason: str
    preview: ApprovalPreview
    tier2_challenge: Tier2Challenge | None = None
    estimated_cost_usd: float | None = None


def _strip_server_prefix(tool_name: str, mcp_server: str | None) -> str:
    cleaned = tool_name.strip()
    if mcp_server:
        prefix = f"{mcp_server.strip()}_"
        if cleaned.lower().startswith(prefix.lower()):
            return cleaned[len(prefix) :]
        dot_prefix = f"{mcp_server.strip()}."
        if cleaned.lower().startswith(dot_prefix.lower()):
            return cleaned[len(dot_prefix) :]
    return cleaned


def _extract_numeric_amount(arguments: dict[str, Any]) -> float | None:
    for key in _AMOUNT_KEYS:
        raw = arguments.get(key)
        if raw is None or isinstance(raw, bool):
            continue
        if isinstance(raw, (int, float)):
            return float(raw)
        if isinstance(raw, str):
            cleaned = raw.strip().lstrip("$").replace(",", "")
            try:
                return float(cleaned)
            except ValueError:
                continue
    return None


def _build_preview(tool_name: str, mcp_server: str | None, arguments: dict[str, Any]) -> ApprovalPreview:
    lines: list[str] = []
    if mcp_server:
        lines.append(f"--- server: {mcp_server}")
    lines.append(f"+++ tool: {tool_name}")

    editable_fields: list[str] = []
    for key, val in arguments.items():
        if isinstance(val, (str, int, float, bool)) or val is None:
            editable_fields.append(str(key))
            rendered = "" if val is None else str(val)
            if "\n" in rendered:
                lines.append(f"+ {key}:")
                for subline in rendered.splitlines():
                    lines.append(f"+   {subline}")
            else:
                lines.append(f"+ {key}: {rendered}")
        else:
            lines.append(f"+ {key}: {json.dumps(val, ensure_ascii=True)}")

    return ApprovalPreview(
        format="diff",
        content="\n".join(lines),
        editable_fields=editable_fields,
    )


def _phrase_for_action(raw_action: str, high_value_escalated: bool = False) -> str:
    if high_value_escalated:
        words = [w for w in re.split(r"[^A-Za-z0-9]+", raw_action) if w]
        suffix = " ".join(words[:3]).upper() if words else "HIGH VALUE"
        return f"CONFIRM {suffix}"
    words = [w for w in re.split(r"[^A-Za-z0-9]+", raw_action) if w]
    action_label = " ".join(words[:3]).upper() if words else "ACTION"
    return f"CONFIRM {action_label}"


class PolicyEngine:
    """3-Tier Permission Engine classifying local and MCP tool invocations."""

    def __init__(
        self,
        *,
        tool_tiers: dict[str, PermissionTier] | None = None,
        high_value_threshold_usd: float = DEFAULT_HIGH_VALUE_THRESHOLD_USD,
        pin_configured: bool = False,
    ) -> None:
        self.tool_tiers: dict[str, PermissionTier] = {
            k.lower(): v for k, v in (tool_tiers or {}).items()
        }
        self.high_value_threshold_usd = float(high_value_threshold_usd)
        self.pin_configured = pin_configured

    @classmethod
    def from_home(cls, home_dir: Path, *, pin_configured: bool = False) -> PolicyEngine:
        policy_path = home_dir / "policy.json"
        if not policy_path.exists():
            return cls(pin_configured=pin_configured)
        try:
            raw = json.loads(policy_path.read_text(encoding="utf-8"))
        except Exception:
            return cls(pin_configured=pin_configured)
        tiers_raw = raw.get("tool_tiers") or {}
        tool_tiers: dict[str, PermissionTier] = {}
        for k, v in tiers_raw.items():
            if v in (0, 1, 2):
                tool_tiers[str(k)] = v
        threshold = float(raw.get("high_value_threshold_usd", DEFAULT_HIGH_VALUE_THRESHOLD_USD))
        return cls(
            tool_tiers=tool_tiers,
            high_value_threshold_usd=threshold,
            pin_configured=pin_configured,
        )

    def classify(
        self,
        tool_name: str,
        arguments: dict[str, Any],
        *,
        mcp_server: str | None = None,
        tier_hint: PermissionTier | None = None,
    ) -> ToolClassification:
        lower_full = tool_name.strip().lower()
        raw_verb = _strip_server_prefix(tool_name, mcp_server)
        lower_verb = raw_verb.lower()

        tier: PermissionTier
        reason: str
        high_value_escalated = False

        # 1) Explicit user policy overrides take highest priority
        if lower_full in self.tool_tiers:
            tier = self.tool_tiers[lower_full]
            reason = f"Explicit policy.json override (Tier {tier})"
        elif lower_verb in self.tool_tiers:
            tier = self.tool_tiers[lower_verb]
            reason = f"Explicit policy.json override (Tier {tier})"
        elif tier_hint is not None and lower_full in _TIER0_EXACT:
            tier = tier_hint
            reason = "Local Tier 0 read-only tool"
        elif lower_full in _TIER0_EXACT or lower_verb in _TIER0_EXACT:
            tier = 0
            reason = "Local read-only data tool (Tier 0)"
        elif any(p.search(lower_verb) for p in _TIER2_PATTERNS):
            tier = 2
            reason = f"High-risk irreversible action '{raw_verb}' (Tier 2)"
        elif any(lower_verb.startswith(prefix) for prefix in _TIER0_PREFIXES):
            tier = 0
            reason = f"Read-only query '{raw_verb}' (Tier 0)"
        elif any(p.search(lower_verb) for p in _TIER1_PATTERNS):
            tier = 1
            reason = f"External or state-mutating action '{raw_verb}' (Tier 1)"
        else:
            # Fail-closed default: unknown tools always require at least Tier 1 confirmation
            tier = 1 if tier_hint is None else max(1, tier_hint)  # type: ignore[assignment]
            reason = f"Unclassified tool '{raw_verb}' defaults fail-closed to Tier {tier}"

        # 2) High-value financial escalation: Tier 1 mutations >= threshold escalate to Tier 2
        amount = _extract_numeric_amount(arguments)
        if tier == 1 and amount is not None and abs(amount) >= self.high_value_threshold_usd:
            tier = 2
            high_value_escalated = True
            reason = (
                f"High-value financial mutation (${abs(amount):,.2f} >= "
                f"${self.high_value_threshold_usd:,.2f}) escalated to Tier 2"
            )

        preview = _build_preview(tool_name, mcp_server, arguments)
        pretty_action = raw_verb.replace("_", " ").strip().title()
        title = f"{mcp_server.title()}: {pretty_action}" if mcp_server else pretty_action

        challenge: Tier2Challenge | None = None
        if tier == 2:
            if self.pin_configured:
                challenge = Tier2Challenge(mode="pin", expected_phrase=None)
            else:
                challenge = Tier2Challenge(
                    mode="phrase",
                    expected_phrase=_phrase_for_action(raw_verb, high_value_escalated),
                )

        return ToolClassification(
            tool_name=tool_name,
            mcp_server=mcp_server,
            tier=tier,
            title=title,
            risk_reason=reason,
            preview=preview,
            tier2_challenge=challenge,
        )


DEFAULT_APPROVAL_TIMEOUT_SEC = 900.0


class HITLPolicyGate(PolicyGate):
    """PolicyGate enforcing 3-Tier HITL pause/resume via SSE approval_required and state.db."""

    def __init__(
        self,
        *,
        state: DaemonState,
        run: RunRecord,
        engine: PolicyEngine | None = None,
        headless: bool = False,
        approval_timeout_sec: float = DEFAULT_APPROVAL_TIMEOUT_SEC,
    ) -> None:
        super().__init__(headless=headless)
        self.state = state
        self.run = run
        self.engine = engine or PolicyEngine.from_home(
            state.home_dir, pin_configured=bool(state.tier2_pin)
        )
        self.approval_timeout_sec = approval_timeout_sec

    async def authorize(
        self,
        tool_name: str,
        tier: Literal[0, 1, 2] | None,
        arguments: dict[str, Any],
        *,
        mcp_server: str | None = None,
        tool_call_id: str | None = None,
    ) -> PolicyDecision:
        cls = self.engine.classify(
            tool_name,
            arguments,
            mcp_server=mcp_server,
            tier_hint=tier,
        )
        source: Literal["local", "mcp"] = "mcp" if mcp_server else "local"
        tc_id = tool_call_id or f"tc_{uuid.uuid4().hex[:16]}"

        if cls.tier == 0:
            return PolicyDecision(allowed=True, tier=0, arguments=dict(arguments))

        if self.headless:
            reason = f"Tool '{tool_name}' (Tier {cls.tier}) is blocked in headless mode."
            audit_id = self.state.store.append_audit_log(
                "tool_denied",
                session_id=self.run.session_id,
                run_id=self.run.run_id,
                tool_name=tool_name,
                tier=cls.tier,
                decision="denied",
                actor="policy_headless",
                details={"reason": reason, "mcp_server": mcp_server},
            )
            return PolicyDecision(
                allowed=False,
                tier=cls.tier,
                arguments=dict(arguments),
                reason=reason,
                audit_log_id=audit_id,
            )

        approval_id = f"apr_{uuid.uuid4().hex[:20]}"
        expires_at = (
            datetime.now(timezone.utc) + timedelta(seconds=self.approval_timeout_sec)
        ).strftime("%Y-%m-%dT%H:%M:%SZ")

        stored_challenge: dict[str, Any] | None = None
        if cls.tier2_challenge is not None:
            stored_challenge = cls.tier2_challenge.model_dump()
            if cls.tier2_challenge.mode == "pin" and self.state.tier2_pin:
                stored_challenge["expected_pin"] = self.state.tier2_pin

        self.state.store.create_approval(
            {
                "approval_id": approval_id,
                "run_id": self.run.run_id,
                "session_id": self.run.session_id,
                "tool_call_id": tc_id,
                "tool_name": tool_name,
                "mcp_server": mcp_server,
                "tier": cls.tier,
                "arguments": dict(arguments),
                "preview": cls.preview.model_dump(),
                "challenge": stored_challenge,
                "status": "pending",
                "expires_at": expires_at,
            }
        )
        self.state.store.append_audit_log(
            "hitl_requested",
            session_id=self.run.session_id,
            run_id=self.run.run_id,
            approval_id=approval_id,
            tool_name=tool_name,
            tier=cls.tier,
            decision="pending",
            actor="policy",
            details={"risk_reason": cls.risk_reason, "mcp_server": mcp_server},
        )

        loop = asyncio.get_running_loop()
        waiter: asyncio.Future[dict[str, Any]] = loop.create_future()
        self.state.approval_waiters[approval_id] = waiter

        await self.run.emit(
            "tool_status",
            ToolStatusPayload(
                tool_call_id=tc_id,
                tool_name=tool_name,
                source=source,
                mcp_server=mcp_server,
                tier=cls.tier,
                status="awaiting_approval",
                summary=f"Awaiting Tier {cls.tier} approval for {cls.title}",
            ).model_dump(),
        )
        await self.run.emit(
            "approval_required",
            ApprovalRequiredPayload(
                approval_id=approval_id,
                tool_call_id=tc_id,
                tool_name=tool_name,
                mcp_server=mcp_server,
                tier=cls.tier,
                title=cls.title,
                risk_reason=cls.risk_reason,
                arguments=dict(arguments),
                preview=cls.preview,
                tier2_challenge=cls.tier2_challenge,
                estimated_cost_usd=cls.estimated_cost_usd,
                expires_at=expires_at,
            ).model_dump(),
        )

        try:
            resolution = await asyncio.wait_for(waiter, timeout=self.approval_timeout_sec)
        except asyncio.TimeoutError:
            self.state.approval_waiters.pop(approval_id, None)
            self.state.store.resolve_approval(approval_id, "expired", reason="Timed out")
            audit_id = self.state.store.append_audit_log(
                "hitl_expired",
                session_id=self.run.session_id,
                run_id=self.run.run_id,
                approval_id=approval_id,
                tool_name=tool_name,
                tier=cls.tier,
                decision="expired",
                actor="policy",
                details={"reason": "Approval request timed out"},
            )
            return PolicyDecision(
                allowed=False,
                tier=cls.tier,
                arguments=dict(arguments),
                reason="Approval request timed out.",
                audit_log_id=audit_id,
            )
        except asyncio.CancelledError:
            self.state.approval_waiters.pop(approval_id, None)
            self.state.store.resolve_approval(approval_id, "denied", reason="Run cancelled")
            raise

        status = resolution.get("status", "denied")
        audit_id = resolution.get("audit_log_id")
        if status == "approved":
            return PolicyDecision(
                allowed=True,
                tier=cls.tier,
                arguments=dict(arguments),
                audit_log_id=audit_id,
            )
        if status == "edited":
            merged = dict(arguments)
            edited = resolution.get("edited_arguments") or {}
            merged.update(edited)
            return PolicyDecision(
                allowed=True,
                tier=cls.tier,
                arguments=merged,
                audit_log_id=audit_id,
            )
        return PolicyDecision(
            allowed=False,
            tier=cls.tier,
            arguments=dict(arguments),
            reason=resolution.get("reason") or "Denied by user",
            audit_log_id=audit_id,
        )
