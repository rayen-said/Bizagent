"""Automatic 70% context window compaction preserving PydanticAI tool-call atomicity (B3.3)."""

from __future__ import annotations

import json
import re
from collections.abc import Sequence
from dataclasses import dataclass

from pydantic_ai.messages import (
    ModelMessage,
    ModelRequest,
    ModelResponse,
    TextPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)

DEFAULT_COMPACT_THRESHOLD = 0.70
DEFAULT_COMPACT_TARGET = 0.35

_MONEY_RE = re.compile(r"\$[0-9][0-9,]*(?:\.[0-9]{2})?")
_FILE_RE = re.compile(r"\b[\w\-./]+\.(?:csv|pdf|db|sqlite|md)\b", re.IGNORECASE)


@dataclass
class CompactionOutcome:
    """Result of evaluating and optionally compacting a session's message history."""

    compacted: bool
    messages: list[ModelMessage]
    before_tokens: int
    after_tokens: int
    context_window_tokens: int
    trigger_pct: float
    evicted_turns: int = 0


def _part_text_length(part: object) -> int:
    content = getattr(part, "content", None)
    if content is not None:
        if isinstance(content, str):
            return len(content)
        try:
            return len(json.dumps(content, default=str))
        except Exception:
            return len(str(content))
    args = getattr(part, "args", None)
    if args is not None:
        return len(str(args))
    return 16


def estimate_message_tokens(
    messages: Sequence[ModelMessage], extra_text: str = ""
) -> int:
    """Estimate token footprint (~4 chars/token + per-message framing overhead)."""
    chars = len(extra_text)
    overhead = 0
    for msg in messages:
        overhead += 8
        for part in getattr(msg, "parts", ()):
            chars += _part_text_length(part) + 12
    return max(0, (chars // 4) + overhead)


def _is_user_turn_start(msg: ModelMessage) -> bool:
    if not isinstance(msg, ModelRequest):
        return False
    has_user_prompt = any(
        getattr(p, "part_kind", "") == "user-prompt" for p in msg.parts
    )
    has_tool_return = any(isinstance(p, ToolReturnPart) for p in msg.parts)
    return has_user_prompt and not has_tool_return


def group_atomic_turns(messages: Sequence[ModelMessage]) -> list[list[ModelMessage]]:
    """Group messages into atomic user turns so ToolCallPart/ToolReturnPart pairs never split."""
    turns: list[list[ModelMessage]] = []
    current: list[ModelMessage] = []
    for msg in messages:
        if _is_user_turn_start(msg) and current:
            turns.append(current)
            current = [msg]
        else:
            current.append(msg)
    if current:
        turns.append(current)
    return turns


def _summarize_turns(turns: Sequence[list[ModelMessage]], max_chars: int = 2400) -> str:
    """Create a deterministic high-signal checkpoint summary of evicted conversation turns."""
    bullets: list[str] = []
    files_seen: list[str] = []
    figures_seen: list[str] = []

    for idx, turn in enumerate(turns, start=1):
        user_snippet = ""
        assistant_snippet = ""
        tools_used: list[str] = []

        for msg in turn:
            for part in getattr(msg, "parts", ()):
                kind = getattr(part, "part_kind", "")
                if kind == "user-prompt" and not user_snippet:
                    raw = str(getattr(part, "content", "")).strip()
                    user_snippet = raw.splitlines()[0][:140]
                    for f in _FILE_RE.findall(raw):
                        if f not in files_seen:
                            files_seen.append(f)
                elif isinstance(part, ToolCallPart):
                    if part.tool_name not in tools_used:
                        tools_used.append(part.tool_name)
                elif kind == "text":
                    raw = str(getattr(part, "content", "")).strip()
                    if raw:
                        assistant_snippet = " ".join(raw.split())[:180]
                        for m in _MONEY_RE.findall(raw):
                            if m not in figures_seen:
                                figures_seen.append(m)

        tool_note = f" [tools: {', '.join(tools_used)}]" if tools_used else ""
        line = f"- Turn {idx}{tool_note}: User asked '{user_snippet}'."
        if assistant_snippet:
            line += f" Outcome: {assistant_snippet}"
        bullets.append(line)

    header_lines = ["[Compacted Session Memory — earlier turns condensed at 70% context cap]"]
    if files_seen:
        header_lines.append("Referenced files: " + ", ".join(files_seen[:8]))
    if figures_seen:
        header_lines.append("Key figures: " + ", ".join(figures_seen[:12]))
    header_lines.extend(bullets)

    summary = "\n".join(header_lines)
    if len(summary) > max_chars:
        summary = summary[:max_chars] + "\n...[older turns further condensed]"
    return summary


def maybe_compact_history(
    messages: Sequence[ModelMessage] | None,
    *,
    context_window_tokens: int,
    extra_prompt: str = "",
    threshold_ratio: float = DEFAULT_COMPACT_THRESHOLD,
    target_ratio: float = DEFAULT_COMPACT_TARGET,
) -> CompactionOutcome:
    """Auto-compact session history when estimated usage reaches >= 70% of the context window."""
    msg_list = list(messages or [])
    before_tokens = estimate_message_tokens(msg_list, extra_prompt)
    if context_window_tokens <= 0 or not msg_list:
        return CompactionOutcome(
            compacted=False,
            messages=msg_list,
            before_tokens=before_tokens,
            after_tokens=before_tokens,
            context_window_tokens=context_window_tokens,
            trigger_pct=0.0,
        )

    utilization = before_tokens / context_window_tokens
    trigger_pct = round(utilization * 100.0, 2)
    if utilization < threshold_ratio:
        return CompactionOutcome(
            compacted=False,
            messages=msg_list,
            before_tokens=before_tokens,
            after_tokens=before_tokens,
            context_window_tokens=context_window_tokens,
            trigger_pct=trigger_pct,
        )

    turns = group_atomic_turns(msg_list)
    target_tokens = max(128, int(context_window_tokens * target_ratio))

    # Keep the newest atomic turns that fit within target_tokens (never split tool pairs)
    kept_turns: list[list[ModelMessage]] = []
    running_tokens = estimate_message_tokens([], extra_prompt)
    for turn in reversed(turns):
        t_tokens = estimate_message_tokens(turn)
        if kept_turns and (running_tokens + t_tokens > target_tokens):
            break
        kept_turns.insert(0, turn)
        running_tokens += t_tokens

    evicted_count = len(turns) - len(kept_turns)
    if evicted_count == 0 and len(turns) > 1:
        # Force evicting at least the oldest turn when threshold was breached
        evicted_count = 1
        kept_turns = turns[1:]

    evicted_turns = turns[:evicted_count]
    if not evicted_turns:
        # Single huge turn: summarize entire turn cleanly
        evicted_turns = turns
        kept_turns = []

    max_summary_chars = max(320, min(2400, int(target_tokens * 1.5)))
    summary_text = _summarize_turns(evicted_turns, max_chars=max_summary_chars)
    checkpoint: list[ModelMessage] = [
        ModelRequest(parts=[UserPromptPart(content=summary_text)]),
        ModelResponse(parts=[TextPart(content="Acknowledged compacted session context.")]),
    ]
    compacted_messages: list[ModelMessage] = checkpoint + [
        m for turn in kept_turns for m in turn
    ]
    after_tokens = estimate_message_tokens(compacted_messages, extra_prompt)

    return CompactionOutcome(
        compacted=True,
        messages=compacted_messages,
        before_tokens=before_tokens,
        after_tokens=after_tokens,
        context_window_tokens=context_window_tokens,
        trigger_pct=trigger_pct,
        evicted_turns=len(evicted_turns),
    )
