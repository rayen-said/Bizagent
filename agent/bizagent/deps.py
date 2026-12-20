"""PydanticAI RunContext dependencies, profile.md loader, and Phase 1 PolicyGate hook."""

from __future__ import annotations

from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Literal

from bizagent.router import BYOKCredentials
from bizagent.schemas import SSEEventType

MAX_PROFILE_CHARS = 16_000


def load_profile_markdown(profile_path: Path) -> str:
    """Load business profile.md if present, safely capped for system prompt injection."""
    if not profile_path.exists() or not profile_path.is_file():
        return ""
    text = profile_path.read_text(encoding="utf-8", errors="replace").strip()
    if len(text) > MAX_PROFILE_CHARS:
        return text[:MAX_PROFILE_CHARS] + "\n...[truncated]"
    return text


@dataclass
class PolicyDecision:
    """Result of checking a tool invocation against the permission engine."""

    allowed: bool
    tier: Literal[0, 1, 2]
    arguments: dict[str, Any] = field(default_factory=dict)
    reason: str | None = None
    audit_log_id: str | None = None


ApprovalRequester = Callable[
    [str, Literal[1, 2], dict[str, Any]], Awaitable[PolicyDecision]
]


class PolicyGate:
    """3-Tier permission gate hook (Tier 0 auto-allow in Phase 1; Tier 1/2 HITL hook for Phase 2)."""

    def __init__(
        self,
        *,
        headless: bool = False,
        approval_requester: ApprovalRequester | None = None,
    ) -> None:
        self.headless = headless
        self._approval_requester = approval_requester

    async def authorize(
        self,
        tool_name: str,
        tier: Literal[0, 1, 2] | None,
        arguments: dict[str, Any],
        *,
        mcp_server: str | None = None,
        tool_call_id: str | None = None,
    ) -> PolicyDecision:
        resolved_tier: Literal[0, 1, 2] = 0 if tier == 0 else (tier if tier is not None else 1)
        if resolved_tier == 0:
            return PolicyDecision(allowed=True, tier=0, arguments=dict(arguments))

        if self.headless:
            return PolicyDecision(
                allowed=False,
                tier=resolved_tier,
                arguments=dict(arguments),
                reason=f"Tool '{tool_name}' (Tier {resolved_tier}) is blocked in headless mode.",
            )

        if self._approval_requester is not None:
            return await self._approval_requester(tool_name, resolved_tier, dict(arguments))

        return PolicyDecision(
            allowed=False,
            tier=resolved_tier,
            arguments=dict(arguments),
            reason=f"Tool '{tool_name}' (Tier {resolved_tier}) requires HITL approval.",
        )


EventEmitter = Callable[[SSEEventType, dict[str, Any]], Awaitable[Any]]


@dataclass
class AgentDeps:
    """Dependencies injected into PydanticAI RunContext for every agent run."""

    session_id: str
    run_id: str
    credentials: BYOKCredentials
    memory: Any
    profile_path: Path
    policy_gate: PolicyGate
    workspace_root: Path
    emit_event: EventEmitter
    headless: bool = False
    home_dir: Path | None = None
    user_prompt: str = ""
    skill_manager: Any | None = None
    matched_skills: list[Any] = field(default_factory=list)
    sandbox_runner: Any | None = None
