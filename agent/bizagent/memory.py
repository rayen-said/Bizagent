"""SQLite state.db persistence: sessions, messages, FTS5 indexes, approval_queue, audit_log."""

from __future__ import annotations

import json
import sqlite3
import threading
import uuid
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Literal

from bizagent.schemas import MessageRecord, SessionDetail, SessionSummary, utc_now_iso


def _make_id(prefix: str) -> str:
    return f"{prefix}_{uuid.uuid4().hex[:20]}"


_SCHEMA_SQL = """
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS sessions (
    session_id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    total_cost_usd REAL NOT NULL DEFAULT 0.0,
    context_used_tokens INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS messages (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    run_id TEXT,
    role TEXT NOT NULL,
    content TEXT NOT NULL,
    model_messages_json TEXT,
    input_tokens INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    cost_usd REAL NOT NULL DEFAULT 0.0,
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_messages_session_created
    ON messages(session_id, created_at);

CREATE INDEX IF NOT EXISTS idx_messages_created
    ON messages(created_at);

CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
    message_id UNINDEXED,
    session_id UNINDEXED,
    role UNINDEXED,
    content
);

CREATE TRIGGER IF NOT EXISTS trg_messages_ai AFTER INSERT ON messages BEGIN
    INSERT INTO messages_fts(message_id, session_id, role, content)
    VALUES (new.id, new.session_id, new.role, new.content);
END;

CREATE TRIGGER IF NOT EXISTS trg_messages_ad AFTER DELETE ON messages BEGIN
    DELETE FROM messages_fts WHERE message_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS trg_messages_au AFTER UPDATE OF content ON messages BEGIN
    DELETE FROM messages_fts WHERE message_id = old.id;
    INSERT INTO messages_fts(message_id, session_id, role, content)
    VALUES (new.id, new.session_id, new.role, new.content);
END;

CREATE VIRTUAL TABLE IF NOT EXISTS skills_fts USING fts5(
    skill_name,
    path UNINDEXED,
    content
);

CREATE TABLE IF NOT EXISTS approval_queue (
    approval_id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    tool_call_id TEXT NOT NULL,
    tool_name TEXT NOT NULL,
    mcp_server TEXT,
    tier INTEGER NOT NULL,
    arguments_json TEXT NOT NULL,
    preview_json TEXT,
    challenge_json TEXT,
    status TEXT NOT NULL,
    edited_arguments_json TEXT,
    reason TEXT,
    expires_at TEXT,
    created_at TEXT NOT NULL,
    resolved_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_approval_queue_status
    ON approval_queue(status, created_at);

CREATE TABLE IF NOT EXISTS audit_log (
    audit_log_id TEXT PRIMARY KEY,
    timestamp TEXT NOT NULL,
    session_id TEXT,
    run_id TEXT,
    approval_id TEXT,
    event_type TEXT NOT NULL,
    tool_name TEXT,
    tier INTEGER,
    decision TEXT,
    actor TEXT NOT NULL,
    details_json TEXT NOT NULL,
    cost_usd REAL NOT NULL DEFAULT 0.0
);

CREATE INDEX IF NOT EXISTS idx_audit_log_timestamp
    ON audit_log(timestamp);

CREATE TRIGGER IF NOT EXISTS trg_audit_log_no_update
BEFORE UPDATE ON audit_log BEGIN
    SELECT RAISE(ABORT, 'audit_log is append-only');
END;

CREATE TRIGGER IF NOT EXISTS trg_audit_log_no_delete
BEFORE DELETE ON audit_log BEGIN
    SELECT RAISE(ABORT, 'audit_log is append-only');
END;
"""


class SQLiteMemoryStore:
    """Thread-safe SQLite state.db backing sessions, FTS5 search, HITL approvals, and audit logs."""

    def __init__(self, db_path: Path) -> None:
        self.db_path = Path(db_path)
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self._lock = threading.RLock()
        self._conn = sqlite3.connect(
            str(self.db_path),
            check_same_thread=False,
            isolation_level=None,
        )
        self._conn.row_factory = sqlite3.Row
        with self._lock:
            self._conn.executescript(_SCHEMA_SQL)

    def check_health(self) -> bool:
        with self._lock:
            row = self._conn.execute("SELECT 1").fetchone()
            return row is not None and row[0] == 1

    def create_session(self, title: str | None = None) -> SessionSummary:
        now = utc_now_iso()
        session_id = _make_id("ses")
        clean_title = (title or "New Session").strip() or "New Session"
        with self._lock:
            self._conn.execute(
                """
                INSERT INTO sessions(session_id, title, created_at, updated_at, total_cost_usd, context_used_tokens)
                VALUES (?, ?, ?, ?, 0.0, 0)
                """,
                (session_id, clean_title, now, now),
            )
        return SessionSummary(
            session_id=session_id,
            title=clean_title,
            created_at=now,
            updated_at=now,
            total_cost_usd=0.0,
        )

    def list_sessions(self) -> list[SessionSummary]:
        with self._lock:
            rows = self._conn.execute(
                """
                SELECT session_id, title, created_at, updated_at, total_cost_usd
                FROM sessions
                ORDER BY updated_at DESC, rowid DESC
                """
            ).fetchall()
        return [
            SessionSummary(
                session_id=r["session_id"],
                title=r["title"],
                created_at=r["created_at"],
                updated_at=r["updated_at"],
                total_cost_usd=float(r["total_cost_usd"]),
            )
            for r in rows
        ]

    def get_session(self, session_id: str) -> SessionDetail | None:
        with self._lock:
            row = self._conn.execute(
                """
                SELECT session_id, title, created_at, updated_at, total_cost_usd
                FROM sessions
                WHERE session_id = ?
                """,
                (session_id,),
            ).fetchone()
            if row is None:
                return None
            msg_rows = self._conn.execute(
                """
                SELECT id, role, content, created_at
                FROM messages
                WHERE session_id = ?
                ORDER BY rowid ASC
                """,
                (session_id,),
            ).fetchall()

        messages = [
            MessageRecord(
                id=m["id"],
                role=m["role"],
                content=m["content"],
                created_at=m["created_at"],
            )
            for m in msg_rows
        ]
        return SessionDetail(
            session_id=row["session_id"],
            title=row["title"],
            created_at=row["created_at"],
            updated_at=row["updated_at"],
            total_cost_usd=float(row["total_cost_usd"]),
            active_run_id=None,
            messages=messages,
        )

    def add_message(
        self,
        session_id: str,
        role: Literal["user", "assistant", "system"],
        content: str,
        *,
        run_id: str | None = None,
        model_messages_json: str | None = None,
        input_tokens: int = 0,
        output_tokens: int = 0,
        cost_usd: float = 0.0,
    ) -> MessageRecord:
        now = utc_now_iso()
        msg_id = _make_id("msg")
        with self._lock:
            self._conn.execute("BEGIN")
            try:
                self._conn.execute(
                    """
                    INSERT INTO messages(
                        id, session_id, run_id, role, content, model_messages_json,
                        input_tokens, output_tokens, cost_usd, created_at
                    )
                    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        msg_id,
                        session_id,
                        run_id,
                        role,
                        content,
                        model_messages_json,
                        int(input_tokens),
                        int(output_tokens),
                        float(cost_usd),
                        now,
                    ),
                )
                self._conn.execute(
                    """
                    UPDATE sessions
                    SET updated_at = ?, total_cost_usd = ROUND(total_cost_usd + ?, 8)
                    WHERE session_id = ?
                    """,
                    (now, float(cost_usd), session_id),
                )
                self._conn.execute("COMMIT")
            except Exception:
                self._conn.execute("ROLLBACK")
                raise
        return MessageRecord(id=msg_id, role=role, content=content, created_at=now)

    def get_session_model_messages_json(self, session_id: str) -> str | None:
        """Return the latest serialized PydanticAI message history snapshot for a session."""
        with self._lock:
            row = self._conn.execute(
                """
                SELECT model_messages_json
                FROM messages
                WHERE session_id = ? AND model_messages_json IS NOT NULL
                ORDER BY rowid DESC
                LIMIT 1
                """,
                (session_id,),
            ).fetchone()
        return str(row["model_messages_json"]) if row else None

    def update_session_context_tokens(self, session_id: str, context_used_tokens: int) -> None:
        with self._lock:
            self._conn.execute(
                "UPDATE sessions SET context_used_tokens = ? WHERE session_id = ?",
                (int(context_used_tokens), session_id),
            )

    def search_messages(
        self, query: str, *, session_id: str | None = None, limit: int = 10
    ) -> list[dict[str, Any]]:
        """Full-text FTS5 search over persisted conversation messages."""
        with self._lock:
            if session_id:
                rows = self._conn.execute(
                    """
                    SELECT message_id, session_id, role, content, bm25(messages_fts) AS rank
                    FROM messages_fts
                    WHERE messages_fts MATCH ? AND session_id = ?
                    ORDER BY rank
                    LIMIT ?
                    """,
                    (query, session_id, int(limit)),
                ).fetchall()
            else:
                rows = self._conn.execute(
                    """
                    SELECT message_id, session_id, role, content, bm25(messages_fts) AS rank
                    FROM messages_fts
                    WHERE messages_fts MATCH ?
                    ORDER BY rank
                    LIMIT ?
                    """,
                    (query, int(limit)),
                ).fetchall()
        return [dict(r) for r in rows]

    def index_skill(self, skill_name: str, path: str, content: str) -> None:
        """Insert or replace a SKILL.md playbook entry in the SQLite FTS5 index."""
        with self._lock:
            self._conn.execute("BEGIN")
            try:
                self._conn.execute(
                    "DELETE FROM skills_fts WHERE skill_name = ?", (skill_name,)
                )
                self._conn.execute(
                    "INSERT INTO skills_fts(skill_name, path, content) VALUES (?, ?, ?)",
                    (skill_name, path, content),
                )
                self._conn.execute("COMMIT")
            except Exception:
                self._conn.execute("ROLLBACK")
                raise

    def search_skills(self, query: str, *, limit: int = 5) -> list[dict[str, Any]]:
        """Full-text FTS5 retrieval over indexed SKILL.md playbooks."""
        with self._lock:
            rows = self._conn.execute(
                """
                SELECT skill_name, path, content, bm25(skills_fts) AS rank
                FROM skills_fts
                WHERE skills_fts MATCH ?
                ORDER BY rank
                LIMIT ?
                """,
                (query, int(limit)),
            ).fetchall()
        return [dict(r) for r in rows]

    def get_spend_totals(self, now_utc: datetime | None = None) -> tuple[float, float]:
        """Return (daily_spend_usd, monthly_spend_usd) for the UTC day and month."""
        current = now_utc or datetime.now(timezone.utc)
        day_prefix = current.strftime("%Y-%m-%d") + "%"
        month_prefix = current.strftime("%Y-%m") + "%"
        with self._lock:
            day_row = self._conn.execute(
                "SELECT COALESCE(SUM(cost_usd), 0.0) AS total FROM messages WHERE created_at LIKE ?",
                (day_prefix,),
            ).fetchone()
            month_row = self._conn.execute(
                "SELECT COALESCE(SUM(cost_usd), 0.0) AS total FROM messages WHERE created_at LIKE ?",
                (month_prefix,),
            ).fetchone()
        daily = round(float(day_row["total"]), 8) if day_row else 0.0
        monthly = round(float(month_row["total"]), 8) if month_row else 0.0
        return daily, monthly

    def create_approval(self, record: dict[str, Any]) -> dict[str, Any]:
        now = record.get("created_at") or utc_now_iso()
        approval_id = record.get("approval_id") or _make_id("apr")
        status = record.get("status", "pending")
        with self._lock:
            self._conn.execute(
                """
                INSERT INTO approval_queue(
                    approval_id, run_id, session_id, tool_call_id, tool_name, mcp_server,
                    tier, arguments_json, preview_json, challenge_json, status,
                    edited_arguments_json, reason, expires_at, created_at, resolved_at
                )
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    approval_id,
                    record["run_id"],
                    record["session_id"],
                    record["tool_call_id"],
                    record["tool_name"],
                    record.get("mcp_server"),
                    int(record["tier"]),
                    json.dumps(record.get("arguments", {})),
                    json.dumps(record["preview"]) if record.get("preview") is not None else None,
                    json.dumps(record["challenge"]) if record.get("challenge") is not None else None,
                    status,
                    json.dumps(record["edited_arguments"])
                    if record.get("edited_arguments") is not None
                    else None,
                    record.get("reason"),
                    record.get("expires_at"),
                    now,
                    record.get("resolved_at"),
                ),
            )
        stored = self.get_approval(approval_id)
        assert stored is not None
        return stored

    def get_approval(self, approval_id: str) -> dict[str, Any] | None:
        with self._lock:
            row = self._conn.execute(
                "SELECT * FROM approval_queue WHERE approval_id = ?", (approval_id,)
            ).fetchone()
        if row is None:
            return None
        return {
            "approval_id": row["approval_id"],
            "run_id": row["run_id"],
            "session_id": row["session_id"],
            "tool_call_id": row["tool_call_id"],
            "tool_name": row["tool_name"],
            "mcp_server": row["mcp_server"],
            "tier": row["tier"],
            "arguments": json.loads(row["arguments_json"]),
            "preview": json.loads(row["preview_json"]) if row["preview_json"] else None,
            "challenge": json.loads(row["challenge_json"]) if row["challenge_json"] else None,
            "status": row["status"],
            "edited_arguments": json.loads(row["edited_arguments_json"])
            if row["edited_arguments_json"]
            else None,
            "reason": row["reason"],
            "expires_at": row["expires_at"],
            "created_at": row["created_at"],
            "resolved_at": row["resolved_at"],
        }

    def resolve_approval(
        self,
        approval_id: str,
        status: Literal["approved", "edited", "denied", "expired"],
        edited_arguments: dict[str, Any] | None = None,
        reason: str | None = None,
    ) -> dict[str, Any] | None:
        now = utc_now_iso()
        with self._lock:
            cur = self._conn.execute(
                """
                UPDATE approval_queue
                SET status = ?, edited_arguments_json = ?, reason = ?, resolved_at = ?
                WHERE approval_id = ?
                """,
                (
                    status,
                    json.dumps(edited_arguments) if edited_arguments is not None else None,
                    reason,
                    now,
                    approval_id,
                ),
            )
            if cur.rowcount == 0:
                return None
        return self.get_approval(approval_id)

    def append_audit_log(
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
        audit_id = _make_id("aud")
        now = utc_now_iso()
        with self._lock:
            self._conn.execute(
                """
                INSERT INTO audit_log(
                    audit_log_id, timestamp, session_id, run_id, approval_id,
                    event_type, tool_name, tier, decision, actor, details_json, cost_usd
                )
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    audit_id,
                    now,
                    session_id,
                    run_id,
                    approval_id,
                    event_type,
                    tool_name,
                    tier,
                    decision,
                    actor,
                    json.dumps(details or {}),
                    float(cost_usd),
                ),
            )
        return audit_id

    def list_audit_logs(
        self, *, session_id: str | None = None, limit: int = 100
    ) -> list[dict[str, Any]]:
        with self._lock:
            if session_id:
                rows = self._conn.execute(
                    """
                    SELECT * FROM audit_log
                    WHERE session_id = ?
                    ORDER BY rowid DESC
                    LIMIT ?
                    """,
                    (session_id, int(limit)),
                ).fetchall()
            else:
                rows = self._conn.execute(
                    "SELECT * FROM audit_log ORDER BY rowid DESC LIMIT ?",
                    (int(limit),),
                ).fetchall()
        return [
            {
                **{k: r[k] for k in r.keys() if k != "details_json"},
                "details": json.loads(r["details_json"]),
            }
            for r in rows
        ]

    def close(self) -> None:
        with self._lock:
            self._conn.close()
