"""Tier 0 read-only local tools: CSV extraction (polars), PDF extraction (pdfplumber), SQLite queries."""

from __future__ import annotations

import re
import sqlite3
from pathlib import Path
from typing import Any

import pdfplumber
import polars as pl

TIER0_TOOL_METADATA: dict[str, dict[str, Any]] = {
    "csv_extract": {"tier": 0, "source": "local"},
    "pdf_extract": {"tier": 0, "source": "local"},
    "sqlite_query": {"tier": 0, "source": "local"},
}

_FORBIDDEN_SQL_RE = re.compile(
    r"\b(insert|update|delete|drop|alter|create|attach|detach|replace|vacuum|reindex|begin|commit|rollback|savepoint)\b",
    re.IGNORECASE,
)
_ALLOWED_START_RE = re.compile(
    r"^\s*(select|with|explain|pragma\s+(table_info|table_list|index_list))\b",
    re.IGNORECASE,
)


def _resolve_existing_file(raw_path: str, base_dir: Path | None = None) -> Path:
    candidate = Path(raw_path)
    if not candidate.is_absolute() and base_dir is not None:
        candidate = base_dir / candidate
    resolved = candidate.resolve()
    if not resolved.exists() or not resolved.is_file():
        raise FileNotFoundError(f"File not found: {raw_path}")
    return resolved


def csv_extract(
    file_path: str,
    *,
    max_preview_rows: int = 15,
    group_by: str | None = None,
    amount_column: str | None = None,
    base_dir: Path | None = None,
) -> dict[str, Any]:
    """Read and summarize a local CSV file with polars (Tier 0, read-only)."""
    resolved = _resolve_existing_file(file_path, base_dir=base_dir)
    df = pl.read_csv(resolved, try_parse_dates=True)

    columns_meta = [
        {
            "name": col,
            "dtype": str(df.schema[col]),
            "null_count": int(df[col].null_count()),
        }
        for col in df.columns
    ]

    numeric_cols = [
        col
        for col, dtype in df.schema.items()
        if dtype.is_numeric()
    ]
    numeric_summary: dict[str, dict[str, float | None]] = {}
    for col in numeric_cols:
        series = df[col].drop_nulls()
        if len(series) == 0:
            numeric_summary[col] = {"sum": None, "mean": None, "min": None, "max": None}
        else:
            numeric_summary[col] = {
                "sum": round(float(series.sum()), 4),
                "mean": round(float(series.mean()), 4),
                "min": round(float(series.min()), 4),
                "max": round(float(series.max()), 4),
            }

    grouped_totals: list[dict[str, Any]] | None = None
    if group_by is not None:
        if group_by not in df.columns:
            raise ValueError(
                f"Column '{group_by}' not found in CSV. Available columns: {df.columns}"
            )
        target_amount = amount_column
        if target_amount is None and numeric_cols:
            target_amount = numeric_cols[0]
        if target_amount is not None:
            if target_amount not in df.columns:
                raise ValueError(
                    f"Amount column '{target_amount}' not found in CSV. Available columns: {df.columns}"
                )
            grouped_df = (
                df.group_by(group_by)
                .agg(
                    pl.len().alias("row_count"),
                    pl.col(target_amount).sum().round(4).alias(f"total_{target_amount}"),
                )
                .sort(pl.col(f"total_{target_amount}").abs(), descending=True)
            )
        else:
            grouped_df = (
                df.group_by(group_by)
                .agg(pl.len().alias("row_count"))
                .sort("row_count", descending=True)
            )
        grouped_totals = grouped_df.head(50).to_dicts()

    preview_limit = max(1, min(int(max_preview_rows), 100))
    preview_rows = [
        {k: (v.isoformat() if hasattr(v, "isoformat") else v) for k, v in row.items()}
        for row in df.head(preview_limit).to_dicts()
    ]

    result: dict[str, Any] = {
        "file_path": str(resolved),
        "row_count": int(df.height),
        "column_count": int(df.width),
        "columns": columns_meta,
        "numeric_summary": numeric_summary,
        "preview_rows": preview_rows,
    }
    if grouped_totals is not None:
        result["grouped_totals"] = grouped_totals
    return result


def pdf_extract(
    file_path: str,
    *,
    start_page: int = 1,
    end_page: int | None = None,
    extract_tables: bool = True,
    max_chars: int = 20_000,
    base_dir: Path | None = None,
) -> dict[str, Any]:
    """Extract text and tables from a local PDF file with pdfplumber (Tier 0, read-only)."""
    resolved = _resolve_existing_file(file_path, base_dir=base_dir)
    if start_page < 1:
        raise ValueError("start_page must be >= 1")

    pages_out: list[dict[str, Any]] = []
    total_chars = 0
    truncated = False

    with pdfplumber.open(resolved) as pdf:
        total_pages = len(pdf.pages)
        last_page = min(end_page, total_pages) if end_page is not None else total_pages
        if start_page > total_pages and total_pages > 0:
            raise ValueError(
                f"start_page ({start_page}) exceeds document page count ({total_pages})"
            )

        for idx in range(start_page - 1, last_page):
            page = pdf.pages[idx]
            text = (page.extract_text() or "").strip()
            remaining = max_chars - total_chars
            if len(text) > remaining:
                text = text[: max(0, remaining)]
                truncated = True
            total_chars += len(text)

            page_entry: dict[str, Any] = {
                "page_number": idx + 1,
                "text": text,
            }
            if extract_tables:
                tables = page.extract_tables() or []
                if tables:
                    page_entry["tables"] = tables
            pages_out.append(page_entry)

            if truncated:
                break

    return {
        "file_path": str(resolved),
        "total_pages": total_pages,
        "extracted_pages": len(pages_out),
        "truncated": truncated,
        "pages": pages_out,
    }


def _readonly_sqlite_authorizer(
    action_code: int,
    arg1: str | None,
    arg2: str | None,
    db_name: str | None,
    trigger_name: str | None,
) -> int:
    """SQLite authorizer permitting strictly read-only SELECT/READ/FUNCTION/metadata PRAGMA."""
    if action_code in (sqlite3.SQLITE_SELECT, sqlite3.SQLITE_READ, sqlite3.SQLITE_FUNCTION):
        return sqlite3.SQLITE_OK
    if action_code == sqlite3.SQLITE_PRAGMA and (arg1 or "").lower() in (
        "table_info",
        "table_list",
        "index_list",
    ):
        return sqlite3.SQLITE_OK
    return sqlite3.SQLITE_DENY


def sqlite_query(
    db_path: str,
    query: str,
    *,
    max_rows: int = 100,
    base_dir: Path | None = None,
) -> dict[str, Any]:
    """Execute a strictly read-only SQLite query using URI mode=ro and authorizer guard."""
    resolved = _resolve_existing_file(db_path, base_dir=base_dir)
    if resolved.name.lower() == "daemon.json":
        raise PermissionError("Access to daemon.json is forbidden.")

    cleaned_sql = query.strip()
    if not cleaned_sql:
        raise ValueError("SQL query must not be empty.")
    # Reject multi-statement queries (strip a single optional trailing semicolon)
    without_trailing = cleaned_sql[:-1] if cleaned_sql.endswith(";") else cleaned_sql
    if ";" in without_trailing:
        raise PermissionError("Multi-statement SQL queries are not permitted.")
    if not _ALLOWED_START_RE.match(without_trailing) or _FORBIDDEN_SQL_RE.search(without_trailing):
        raise PermissionError(
            "Only read-only SELECT / WITH / EXPLAIN / read-only PRAGMA queries are allowed in Tier 0."
        )

    uri = f"{resolved.as_uri()}?mode=ro"
    conn = sqlite3.connect(uri, uri=True)
    try:
        conn.row_factory = sqlite3.Row
        conn.set_authorizer(_readonly_sqlite_authorizer)
        cur = conn.execute(without_trailing)
        limit = max(1, min(int(max_rows), 500))
        fetched = cur.fetchmany(limit + 1)
        truncated = len(fetched) > limit
        rows = [dict(r) for r in fetched[:limit]]
        columns = [desc[0] for desc in (cur.description or [])]
        return {
            "db_path": str(resolved),
            "columns": columns,
            "row_count": len(rows),
            "truncated": truncated,
            "rows": rows,
        }
    finally:
        conn.close()
