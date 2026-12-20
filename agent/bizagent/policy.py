"""3-Tier Permission Engine and HITL approval policy classification."""

from __future__ import annotations

import json
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Literal

from bizagent.schemas import ApprovalPreview, Tier2Challenge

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
