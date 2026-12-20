"""Dynamic layered profile.md loader for @agent.system_prompt injection (B3.1)."""

from __future__ import annotations

import re
from pathlib import Path

MAX_PROFILE_CHARS = 16_000

_SECRET_RE = re.compile(
    r"\b(?:sk-[A-Za-z0-9_\-]{12,}|AIza[0-9A-Za-z_\-]{20,}|xox[baprs]-[0-9A-Za-z\-]{10,})\b"
)

DEFAULT_PROFILE_TEMPLATE = """\
# Business Profile

- **Company Name:** (Your Small Business LLC)
- **Currency:** USD
- **Fiscal Year:** January - December
- **Accounting Basis:** Accrual / Cash
- **Preferred Tone:** Concise, actionable, numbers-first
"""


def _read_profile_file(path: Path) -> str:
    if not path.exists() or not path.is_file():
        return ""
    return path.read_text(encoding="utf-8", errors="replace").strip()


def load_dynamic_profile(
    home_dir: Path | None,
    workspace_root: Path | None,
    *,
    explicit_path: Path | None = None,
    scrub_secrets: bool = True,
    max_chars: int = MAX_PROFILE_CHARS,
) -> str:
    """Read and merge global (~/.bizagent/profile.md) and workspace profile.md on every run."""
    sections: list[tuple[str, str]] = []
    seen_paths: set[Path] = set()

    def _add(label: str, candidate: Path | None) -> None:
        if candidate is None:
            return
        try:
            resolved = candidate.resolve()
        except OSError:
            resolved = candidate
        if resolved in seen_paths:
            return
        text = _read_profile_file(candidate)
        if text:
            seen_paths.add(resolved)
            sections.append((label, text))

    if home_dir is not None:
        _add("Global Business Profile", home_dir / "profile.md")

    if workspace_root is not None:
        ws_root_profile = workspace_root / "profile.md"
        ws_hidden_profile = workspace_root / ".bizagent" / "profile.md"
        if ws_root_profile.exists():
            _add("Workspace Business Profile", ws_root_profile)
        elif ws_hidden_profile.exists():
            _add("Workspace Business Profile", ws_hidden_profile)

    if explicit_path is not None:
        _add("Custom Business Profile", explicit_path)

    if not sections:
        return ""

    if len(sections) == 1:
        combined = sections[0][1]
    else:
        combined = "\n\n".join(f"### {label}\n{body}" for label, body in sections)

    if scrub_secrets:
        combined = _SECRET_RE.sub("[REDACTED_SECRET]", combined)

    if len(combined) > max_chars:
        combined = combined[:max_chars] + "\n...[truncated]"
    return combined
