"""Unit tests for Tier 0 local tools: polars CSV, pdfplumber PDF, and read-only SQLite."""

from __future__ import annotations

import sqlite3
from pathlib import Path

import pytest

from bizagent.tools import csv_extract, pdf_extract, sqlite_query


def _write_minimal_pdf(path: Path, text: str) -> None:
    """Create a minimal valid 1-page PDF 1.4 file with an embedded text stream."""
    escaped = text.replace("\\", "\\\\").replace("(", "\\(").replace(")", "\\)")
    stream = f"BT /F1 12 Tf 72 720 Td ({escaped}) Tj ET".encode("ascii")
    objects = [
        b"1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n",
        b"2 0 obj << /Type /Pages /Kids [3 0 R] /Count 1 >> endobj\n",
        b"3 0 obj << /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >> endobj\n",
        b"4 0 obj << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> endobj\n",
        f"5 0 obj << /Length {len(stream)} >> stream\n".encode("ascii")
        + stream
        + b"\nendstream endobj\n",
    ]
    out = bytearray(b"%PDF-1.4\n")
    offsets: list[int] = [0]
    for obj in objects:
        offsets.append(len(out))
        out.extend(obj)
    xref_pos = len(out)
    out.extend(f"xref\n0 {len(objects) + 1}\n0000000000 65535 f \n".encode("ascii"))
    for off in offsets[1:]:
        out.extend(f"{off:010d} 00000 n \n".encode("ascii"))
    out.extend(
        f"trailer << /Size {len(objects) + 1} /Root 1 0 R >>\nstartxref\n{xref_pos}\n%%EOF\n".encode(
            "ascii"
        )
    )
    path.write_bytes(bytes(out))


def test_csv_extract_bank_statement_and_grouping(tmp_path: Path) -> None:
    csv_path = tmp_path / "bank_december.csv"
    csv_path.write_text(
        "date,vendor,category,amount\n"
        "2026-12-01,AWS,Cloud,-120.50\n"
        "2026-12-03,Stripe Payout,Revenue,2400.00\n"
        "2026-12-05,AWS,Cloud,-80.00\n"
        "2026-12-10,Gusto,Payroll,-950.00\n",
        encoding="utf-8",
    )

    result = csv_extract(str(csv_path), group_by="vendor", amount_column="amount")
    assert result["row_count"] == 4
    assert result["column_count"] == 4
    assert result["numeric_summary"]["amount"]["sum"] == pytest.approx(1249.50)
    assert result["numeric_summary"]["amount"]["min"] == pytest.approx(-950.00)
    assert result["numeric_summary"]["amount"]["max"] == pytest.approx(2400.00)

    grouped = {row["vendor"]: row for row in result["grouped_totals"]}
    assert grouped["AWS"]["row_count"] == 2
    assert grouped["AWS"]["total_amount"] == pytest.approx(-200.50)
    assert grouped["Stripe Payout"]["total_amount"] == pytest.approx(2400.00)


def test_pdf_extract_reads_text_and_pages(tmp_path: Path) -> None:
    pdf_path = tmp_path / "invoice_1042.pdf"
    _write_minimal_pdf(pdf_path, "Invoice 1042 Total USD 1250.00")

    result = pdf_extract(str(pdf_path))
    assert result["total_pages"] == 1
    assert result["extracted_pages"] == 1
    assert result["truncated"] is False
    assert "Invoice 1042 Total USD 1250.00" in result["pages"][0]["text"]


def test_sqlite_query_readonly_allows_select_and_blocks_mutations(tmp_path: Path) -> None:
    db_path = tmp_path / "books.db"
    conn = sqlite3.connect(db_path)
    conn.execute("CREATE TABLE invoices (id INTEGER PRIMARY KEY, client TEXT, amount REAL)")
    conn.execute("INSERT INTO invoices(client, amount) VALUES ('Acme', 1200.0), ('Globex', 850.5)")
    conn.commit()
    conn.close()

    res = sqlite_query(str(db_path), "SELECT COUNT(*) AS n, SUM(amount) AS total FROM invoices")
    assert res["row_count"] == 1
    assert res["rows"][0]["n"] == 2
    assert res["rows"][0]["total"] == pytest.approx(2050.5)

    for bad_sql in (
        "INSERT INTO invoices(client, amount) VALUES ('Evil', 9999)",
        "DROP TABLE invoices",
        "ATTACH DATABASE ':memory:' AS extra",
        "SELECT 1; DELETE FROM invoices",
    ):
        with pytest.raises(PermissionError):
            sqlite_query(str(db_path), bad_sql)

    # Confirm DB remains untouched
    verify = sqlite_query(str(db_path), "SELECT COUNT(*) AS n FROM invoices")
    assert verify["rows"][0]["n"] == 2
