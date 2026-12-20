"""Syntax and fixture validation tests for Charm VHS demo .tape files (P4.4)."""

from __future__ import annotations

import re
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
DEMOS_DIR = REPO_ROOT / "demos"

_VALID_VHS_DIRECTIVES: frozenset[str] = frozenset(
    {
        "Output",
        "Set",
        "Type",
        "Enter",
        "Sleep",
        "Tab",
        "Escape",
        "Backspace",
        "Space",
        "Up",
        "Down",
        "Left",
        "Right",
        "PageUp",
        "PageDown",
        "Hide",
        "Show",
        "Require",
        "Env",
    }
)
_CTRL_KEY_RE = re.compile(r"^Ctrl\+[A-Za-z]$")
_FIXTURE_REF_RE = re.compile(r"demos/fixtures/[A-Za-z0-9_.\-]+")


def test_vhs_tapes_present_valid_and_reference_existing_fixtures() -> None:
    tapes = sorted(DEMOS_DIR.glob("*.tape"))
    assert len(tapes) >= 3
    names = {t.name for t in tapes}
    assert {"01_onboarding.tape", "02_bank_csv_summary.tape", "03_hitl_and_headless.tape"}.issubset(
        names
    )

    for tape in tapes:
        lines = tape.read_text(encoding="utf-8").splitlines()
        has_output = False
        has_set = False
        for lineno, raw in enumerate(lines, start=1):
            stripped = raw.strip()
            if not stripped or stripped.startswith("#"):
                continue
            cmd = stripped.split()[0]
            assert (
                cmd in _VALID_VHS_DIRECTIVES or _CTRL_KEY_RE.match(cmd) is not None
            ), f"Unknown VHS directive '{cmd}' in {tape.name}:{lineno}"
            if cmd == "Output":
                has_output = True
            elif cmd == "Set":
                has_set = True

            for ref in _FIXTURE_REF_RE.findall(stripped):
                assert (REPO_ROOT / ref).exists(), f"Missing fixture '{ref}' referenced in {tape.name}:{lineno}"

        assert has_output, f"{tape.name} missing Output directive"
        assert has_set, f"{tape.name} missing Set directives"
