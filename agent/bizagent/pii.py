"""PII redaction scrubber applied before external cloud LLM calls (regex + optional Presidio)."""

from __future__ import annotations

import re
from typing import Any

_SSN_RE = re.compile(r"\b(?!000|666|9\d\d)\d{3}-(?!00)\d{2}-(?!0000)\d{4}\b")
_CARD_CANDIDATE_RE = re.compile(r"(?<!\d)(?:\d[ -]?){13,19}(?!\d)")
_IBAN_RE = re.compile(r"\b[A-Z]{2}\d{2}[A-Z0-9]{11,30}\b")
_BANK_ACCT_RE = re.compile(
    r"(?i)(\b(?:account|acct|routing)(?:\s+(?:number|no|#))?\s*[:=]?\s*)(\d{6,17}\b)"
)
_SECRET_RE = re.compile(
    r"\b(?:sk-[A-Za-z0-9_\-]{12,}|AIza[0-9A-Za-z_\-]{20,}|xox[baprs]-[0-9A-Za-z\-]{10,})\b"
)
_EMAIL_RE = re.compile(r"\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b")
_PHONE_RE = re.compile(
    r"(?<!\d)(?:\+?1[-.\s]?)?(?:\(\d{3}\)|\d{3})[-.\s]\d{3}[-.\s]\d{4}(?!\d)"
)


def _passes_luhn(digits: str) -> bool:
    if not digits.isdigit() or not (13 <= len(digits) <= 19):
        return False
    total = 0
    reverse_digits = digits[::-1]
    for idx, ch in enumerate(reverse_digits):
        n = int(ch)
        if idx % 2 == 1:
            n *= 2
            if n > 9:
                n -= 9
        total += n
    return total % 10 == 0


class PIIScrubber:
    """Scrubs sensitive PII from prompts and tool results prior to external LLM calls."""

    def __init__(self, *, use_presidio: bool = True) -> None:
        self._presidio_analyzer: Any | None = None
        self._presidio_anonymizer: Any | None = None
        if use_presidio:
            try:
                from presidio_analyzer import AnalyzerEngine  # type: ignore[import-not-found]
                from presidio_anonymizer import AnonymizerEngine  # type: ignore[import-not-found]

                self._presidio_analyzer = AnalyzerEngine()
                self._presidio_anonymizer = AnonymizerEngine()
            except Exception:
                self._presidio_analyzer = None
                self._presidio_anonymizer = None

    @property
    def presidio_active(self) -> bool:
        return self._presidio_analyzer is not None and self._presidio_anonymizer is not None

    def scrub_text(self, text: str) -> tuple[str, dict[str, int]]:
        """Redact PII in a string and return (redacted_text, counts_by_category)."""
        if not text:
            return text, {}

        counts: dict[str, int] = {}
        out = text

        def _bump(kind: str, n: int = 1) -> None:
            if n > 0:
                counts[kind] = counts.get(kind, 0) + n

        # 1) Secrets / API keys
        out, n = _SECRET_RE.subn("[REDACTED_SECRET]", out)
        _bump("secret", n)

        # 2) US SSNs
        out, n = _SSN_RE.subn("[REDACTED_SSN]", out)
        _bump("ssn", n)

        # 3) IBANs
        out, n = _IBAN_RE.subn("[REDACTED_IBAN]", out)
        _bump("iban", n)

        # 4) Labeled bank account / routing numbers
        def _replace_bank(match: re.Match[str]) -> str:
            _bump("bank_account", 1)
            return f"{match.group(1)}[REDACTED_BANK_ACCOUNT]"

        out = _BANK_ACCT_RE.sub(_replace_bank, out)

        # 5) Luhn-validated credit/debit card numbers
        def _replace_card(match: re.Match[str]) -> str:
            raw = match.group(0)
            digits = re.sub(r"[^0-9]", "", raw)
            if _passes_luhn(digits):
                _bump("card", 1)
                return "[REDACTED_CARD]"
            return raw

        out = _CARD_CANDIDATE_RE.sub(_replace_card, out)

        # 6) Email addresses
        out, n = _EMAIL_RE.subn("[REDACTED_EMAIL]", out)
        _bump("email", n)

        # 7) Phone numbers
        out, n = _PHONE_RE.subn("[REDACTED_PHONE]", out)
        _bump("phone", n)

        # 8) Optional Presidio second-pass if installed in environment
        if self.presidio_active:
            results = self._presidio_analyzer.analyze(text=out, language="en")
            if results:
                anon = self._presidio_anonymizer.anonymize(text=out, analyzer_results=results)
                out = anon.text
                _bump("presidio", len(results))

        return out, counts

    def scrub_data(self, value: Any) -> tuple[Any, dict[str, int]]:
        """Recursively scrub strings within dicts/lists while keeping numeric values intact."""
        total_counts: dict[str, int] = {}

        def _merge(sub: dict[str, int]) -> None:
            for k, v in sub.items():
                total_counts[k] = total_counts.get(k, 0) + v

        def _walk(obj: Any) -> Any:
            if isinstance(obj, str):
                cleaned, sub = self.scrub_text(obj)
                _merge(sub)
                return cleaned
            if isinstance(obj, dict):
                return {k: _walk(v) for k, v in obj.items()}
            if isinstance(obj, list):
                return [_walk(item) for item in obj]
            if isinstance(obj, tuple):
                return tuple(_walk(item) for item in obj)
            return obj

        return _walk(value), total_counts
