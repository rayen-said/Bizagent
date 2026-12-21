"""Append-only audit_log writer and PydanticAI RunUsage spend cap tracker."""

from __future__ import annotations

import re
from dataclasses import dataclass
from typing import Any

from bizagent.router import (
    BYOKCredentials,
    ModelTier,
    estimate_cost_usd,
    get_context_window,
    is_local_provider,
)
from bizagent.schemas import SpendWarningPayload, TokenUsagePayload

_SENSITIVE_KEY_RE = re.compile(
    r"(api[_-]?key|secret|password|passwd|token|authorization|pin)", re.IGNORECASE
)
_SECRET_VALUE_RE = re.compile(
    r"\b(sk-[A-Za-z0-9_\-]{12,}|AIza[0-9A-Za-z_\-]{20,}|xox[baprs]-[0-9A-Za-z\-]{10,})\b"
)


def _sanitize_audit_value(val: Any) -> Any:
    if isinstance(val, dict):
        out: dict[str, Any] = {}
        for k, v in val.items():
            if _SENSITIVE_KEY_RE.search(str(k)):
                out[str(k)] = "[REDACTED]"
            else:
                out[str(k)] = _sanitize_audit_value(v)
        return out
    if isinstance(val, list):
        return [_sanitize_audit_value(item) for item in val]
    if isinstance(val, str):
        return _SECRET_VALUE_RE.sub("[REDACTED_SECRET]", val)
    return val


class AuditLogger:
    """Typed, secret-scrubbing facade over the immutable SQLite audit_log table."""

    def __init__(self, store: Any) -> None:
        self.store = store

    def _write(
        self,
        event_type: str,
        *,
        session_id: str | None = None,
        run_id: str | None = None,
        approval_id: str | None = None,
        tool_name: str | None = None,
        tier: int | None = None,
        decision: str | None = None,
        actor: str = "system",
        details: dict[str, Any] | None = None,
        cost_usd: float = 0.0,
    ) -> str:
        safe_details = _sanitize_audit_value(details or {})
        return str(
            self.store.append_audit_log(
                event_type,
                session_id=session_id,
                run_id=run_id,
                approval_id=approval_id,
                tool_name=tool_name,
                tier=tier,
                decision=decision,
                actor=actor,
                details=safe_details,
                cost_usd=cost_usd,
            )
        )

    def log_tool_execution(
        self,
        *,
        session_id: str,
        run_id: str,
        tool_name: str,
        tier: int,
        decision: str,
        details: dict[str, Any] | None = None,
    ) -> str:
        return self._write(
            "tool_executed",
            session_id=session_id,
            run_id=run_id,
            tool_name=tool_name,
            tier=tier,
            decision=decision,
            actor="agent",
            details=details,
        )

    def log_tool_denied(
        self,
        *,
        session_id: str,
        run_id: str,
        tool_name: str,
        tier: int,
        reason: str,
        actor: str = "policy",
    ) -> str:
        return self._write(
            "tool_denied",
            session_id=session_id,
            run_id=run_id,
            tool_name=tool_name,
            tier=tier,
            decision="denied",
            actor=actor,
            details={"reason": reason},
        )

    def log_hitl_requested(
        self,
        *,
        session_id: str,
        run_id: str,
        approval_id: str,
        tool_name: str,
        tier: int,
        risk_reason: str,
        mcp_server: str | None = None,
    ) -> str:
        return self._write(
            "hitl_requested",
            session_id=session_id,
            run_id=run_id,
            approval_id=approval_id,
            tool_name=tool_name,
            tier=tier,
            decision="pending",
            actor="policy",
            details={"risk_reason": risk_reason, "mcp_server": mcp_server},
        )

    def log_hitl_decision(
        self,
        *,
        session_id: str | None,
        run_id: str,
        approval_id: str,
        tool_name: str | None,
        tier: int | None,
        decision: str,
        details: dict[str, Any] | None = None,
    ) -> str:
        return self._write(
            "hitl_decision",
            session_id=session_id,
            run_id=run_id,
            approval_id=approval_id,
            tool_name=tool_name,
            tier=tier,
            decision=decision,
            actor="user",
            details=details,
        )

    def log_llm_usage(
        self,
        *,
        session_id: str,
        run_id: str,
        provider: str,
        model: str,
        tier: str,
        input_tokens: int,
        output_tokens: int,
        cached_input_tokens: int,
        cost_usd: float,
    ) -> str:
        return self._write(
            "llm_usage",
            session_id=session_id,
            run_id=run_id,
            actor="llm",
            details={
                "provider": provider,
                "model": model,
                "tier": tier,
                "input_tokens": input_tokens,
                "output_tokens": output_tokens,
                "cached_input_tokens": cached_input_tokens,
            },
            cost_usd=cost_usd,
        )

    def log_spend_cutoff(
        self,
        *,
        session_id: str | None,
        run_id: str | None,
        period: str,
        current_spend_usd: float,
        cap_usd: float,
    ) -> str:
        return self._write(
            "spend_cutoff",
            session_id=session_id,
            run_id=run_id,
            decision="blocked",
            actor="spend_tracker",
            details={
                "period": period,
                "current_spend_usd": current_spend_usd,
                "cap_usd": cap_usd,
            },
        )

    def log_pii_redaction(
        self,
        *,
        session_id: str,
        run_id: str,
        source: str,
        counts: dict[str, int],
    ) -> str:
        return self._write(
            "pii_scrubbed",
            session_id=session_id,
            run_id=run_id,
            actor="pii_scrubber",
            details={"source": source, "redacted_counts": counts},
        )


@dataclass
class BudgetCheckResult:
    """Result of evaluating daily/monthly BYOK spend caps before an LLM call."""

    allowed: bool
    warning: SpendWarningPayload | None = None


def estimate_pre_call_cost_usd(
    creds: BYOKCredentials,
    model_name: str,
    tier: ModelTier,
    *,
    prompt_chars: int,
    history_tokens: int = 0,
    system_chars: int = 1200,
) -> float:
    """Conservatively estimate upcoming LLM call cost before dispatching tokens."""
    if is_local_provider(creds.provider, creds.base_url):
        return 0.0
    est_input = max(1, int(history_tokens) + ((max(0, prompt_chars) + max(0, system_chars)) // 4))
    est_output = max(512, min(4096, max(256, est_input // 2)))
    return estimate_cost_usd(
        creds.provider,
        model_name,
        est_input,
        est_output,
        tier=tier,
        base_url=creds.base_url,
    )


class SpendTracker:
    """Tracks PydanticAI RunUsage costs and enforces daily/monthly BYOK spend caps."""

    def __init__(
        self,
        store: Any,
        audit_logger: AuditLogger | None = None,
        *,
        warning_threshold_ratio: float = 0.80,
    ) -> None:
        self.store = store
        self.audit = audit_logger or AuditLogger(store)
        self.warning_threshold_ratio = warning_threshold_ratio

    def check_pre_call_budget(
        self,
        creds: BYOKCredentials,
        *,
        session_id: str | None = None,
        run_id: str | None = None,
        estimated_call_cost_usd: float = 0.0,
    ) -> BudgetCheckResult:
        if is_local_provider(creds.provider, creds.base_url):
            return BudgetCheckResult(allowed=True)

        daily_spend, monthly_spend = self.store.get_spend_totals()
        projected_daily = daily_spend + max(0.0, estimated_call_cost_usd)
        projected_monthly = monthly_spend + max(0.0, estimated_call_cost_usd)

        if creds.daily_cap_usd > 0 and (
            daily_spend >= creds.daily_cap_usd or projected_daily > creds.daily_cap_usd
        ):
            self.audit.log_spend_cutoff(
                session_id=session_id,
                run_id=run_id,
                period="daily",
                current_spend_usd=daily_spend,
                cap_usd=creds.daily_cap_usd,
            )
            return BudgetCheckResult(
                allowed=False,
                warning=SpendWarningPayload(
                    severity="cutoff_blocked",
                    period="daily",
                    estimated_call_cost_usd=estimated_call_cost_usd,
                    current_spend_usd=daily_spend,
                    cap_usd=creds.daily_cap_usd,
                    message=f"Daily BYOK spend cap (${creds.daily_cap_usd:.2f}) reached.",
                ),
            )

        if creds.monthly_cap_usd > 0 and (
            monthly_spend >= creds.monthly_cap_usd
            or projected_monthly > creds.monthly_cap_usd
        ):
            self.audit.log_spend_cutoff(
                session_id=session_id,
                run_id=run_id,
                period="monthly",
                current_spend_usd=monthly_spend,
                cap_usd=creds.monthly_cap_usd,
            )
            return BudgetCheckResult(
                allowed=False,
                warning=SpendWarningPayload(
                    severity="cutoff_blocked",
                    period="monthly",
                    estimated_call_cost_usd=estimated_call_cost_usd,
                    current_spend_usd=monthly_spend,
                    cap_usd=creds.monthly_cap_usd,
                    message=f"Monthly BYOK spend cap (${creds.monthly_cap_usd:.2f}) reached.",
                ),
            )

        if (
            creds.daily_cap_usd > 0
            and projected_daily >= self.warning_threshold_ratio * creds.daily_cap_usd
        ):
            pct = int((projected_daily / creds.daily_cap_usd) * 100)
            return BudgetCheckResult(
                allowed=True,
                warning=SpendWarningPayload(
                    severity="warning",
                    period="daily",
                    estimated_call_cost_usd=estimated_call_cost_usd,
                    current_spend_usd=daily_spend,
                    cap_usd=creds.daily_cap_usd,
                    message=f"Daily BYOK spend is at {pct}% (${daily_spend:.2f} / ${creds.daily_cap_usd:.2f}).",
                ),
            )

        if (
            creds.monthly_cap_usd > 0
            and projected_monthly >= self.warning_threshold_ratio * creds.monthly_cap_usd
        ):
            pct = int((projected_monthly / creds.monthly_cap_usd) * 100)
            return BudgetCheckResult(
                allowed=True,
                warning=SpendWarningPayload(
                    severity="warning",
                    period="monthly",
                    estimated_call_cost_usd=estimated_call_cost_usd,
                    current_spend_usd=monthly_spend,
                    cap_usd=creds.monthly_cap_usd,
                    message=f"Monthly BYOK spend is at {pct}% (${monthly_spend:.2f} / ${creds.monthly_cap_usd:.2f}).",
                ),
            )

        # Pre-call expensive single-call warning (P4.2)
        exp_threshold = creds.expensive_call_threshold_usd
        if creds.daily_cap_usd > 0:
            exp_threshold = min(exp_threshold, 0.25 * creds.daily_cap_usd) if exp_threshold > 0 else 0.25 * creds.daily_cap_usd
        if estimated_call_cost_usd > 0 and exp_threshold > 0 and estimated_call_cost_usd >= exp_threshold:
            return BudgetCheckResult(
                allowed=True,
                warning=SpendWarningPayload(
                    severity="warning",
                    period="call",
                    estimated_call_cost_usd=estimated_call_cost_usd,
                    current_spend_usd=daily_spend,
                    cap_usd=creds.daily_cap_usd,
                    message=(
                        f"Expensive call warning: estimated ~${estimated_call_cost_usd:.4f} "
                        f"(daily spend ${daily_spend:.4f} / ${creds.daily_cap_usd:.2f})."
                    ),
                ),
            )

        return BudgetCheckResult(allowed=True)

    def check_post_call_cutoff(
        self,
        creds: BYOKCredentials,
        *,
        session_id: str | None = None,
        run_id: str | None = None,
    ) -> SpendWarningPayload | None:
        """Emit a cutoff alert immediately if actual cumulative spend reached daily/monthly caps."""
        if is_local_provider(creds.provider, creds.base_url):
            return None
        daily_spend, monthly_spend = self.store.get_spend_totals()
        if creds.daily_cap_usd > 0 and daily_spend >= creds.daily_cap_usd:
            self.audit.log_spend_cutoff(
                session_id=session_id,
                run_id=run_id,
                period="daily",
                current_spend_usd=daily_spend,
                cap_usd=creds.daily_cap_usd,
            )
            return SpendWarningPayload(
                severity="cutoff_blocked",
                period="daily",
                estimated_call_cost_usd=0.0,
                current_spend_usd=daily_spend,
                cap_usd=creds.daily_cap_usd,
                message=f"Daily BYOK spend cap (${creds.daily_cap_usd:.2f}) reached; further external calls are blocked.",
            )
        if creds.monthly_cap_usd > 0 and monthly_spend >= creds.monthly_cap_usd:
            self.audit.log_spend_cutoff(
                session_id=session_id,
                run_id=run_id,
                period="monthly",
                current_spend_usd=monthly_spend,
                cap_usd=creds.monthly_cap_usd,
            )
            return SpendWarningPayload(
                severity="cutoff_blocked",
                period="monthly",
                estimated_call_cost_usd=0.0,
                current_spend_usd=monthly_spend,
                cap_usd=creds.monthly_cap_usd,
                message=f"Monthly BYOK spend cap (${creds.monthly_cap_usd:.2f}) reached; further external calls are blocked.",
            )
        return None

    def summarize_usage(
        self,
        *,
        session_id: str,
        run_id: str,
        creds: BYOKCredentials,
        model_name: str,
        tier: ModelTier,
        usage_obj: Any,
    ) -> tuple[int, int, int, int, float]:
        """Extract normalized token counts and USD cost from PydanticAI RunUsage."""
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
            base_url=creds.base_url,
        )
        self.audit.log_llm_usage(
            session_id=session_id,
            run_id=run_id,
            provider=creds.provider,
            model=model_name,
            tier=tier,
            input_tokens=input_tokens,
            output_tokens=output_tokens,
            cached_input_tokens=cached_tokens,
            cost_usd=run_cost_usd,
        )
        return input_tokens, output_tokens, cached_tokens, total_tokens, run_cost_usd

    def build_token_usage_payload(
        self,
        *,
        session_id: str,
        creds: BYOKCredentials,
        model_name: str,
        tier: ModelTier,
        input_tokens: int,
        output_tokens: int,
        cached_tokens: int,
        total_tokens: int,
        run_cost_usd: float,
    ) -> TokenUsagePayload:
        session_detail = self.store.get_session(session_id)
        session_cost = session_detail.total_cost_usd if session_detail else run_cost_usd
        new_daily, new_monthly = self.store.get_spend_totals()
        ctx_window = get_context_window(creds.provider, model_name, base_url=creds.base_url)
        ctx_pct = round((total_tokens / ctx_window) * 100.0, 2) if ctx_window > 0 else 0.0

        return TokenUsagePayload(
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
        )
