"""FastAPI/Uvicorn local daemon with Unix-socket / 127.0.0.1 transport and replayable SSE."""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import secrets
import sys
import time
import uuid
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Literal, Protocol

import uvicorn
from fastapi import Depends, FastAPI, Header, Query, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse, StreamingResponse
from pydantic import SecretStr, ValidationError

from bizagent.agent_core import execute_agent_run
from bizagent.mcp_bus import MCPBus
from bizagent.memory import SQLiteMemoryStore
from bizagent.router import BYOKCredentials, test_provider_connection
from bizagent.sandbox import DockerSandboxRunner
from bizagent.skills import SkillManager, default_skill_dirs
from bizagent.schemas import (
    SCHEMA_VERSION,
    TERMINAL_EVENT_TYPES,
    ApprovalDecisionRequest,
    ApprovalDecisionResponse,
    CancelRunResponse,
    CreateRunRequest,
    CreateRunResponse,
    CreateSessionRequest,
    CredentialsConfigRequest,
    CredentialsConfigResponse,
    DaemonDescriptor,
    ErrorBody,
    ErrorEnvelope,
    HealthModels,
    HealthResponse,
    HealthSpend,
    MessageRecord,
    ProviderTestRequest,
    ProviderTestResponse,
    RunCancelledPayload,
    RunCompletedPayload,
    RunFailedPayload,
    RunStartedPayload,
    RunUsageSummary,
    SessionDetail,
    SessionListResponse,
    SessionSummary,
    ShutdownRequest,
    ShutdownResponse,
    SSEEnvelope,
    SSEEventType,
    TextDeltaPayload,
    utc_now_iso,
)

ALLOWED_LOOPBACK_HOSTS: frozenset[str] = frozenset({"127.0.0.1", "localhost", "::1"})


def make_id(prefix: str) -> str:
    return f"{prefix}_{uuid.uuid4().hex[:20]}"


def validate_bind_host(host: str) -> str:
    """Reject non-loopback hosts to prevent accidental LAN/WAN exposure."""
    cleaned = host.strip()
    if cleaned not in ALLOWED_LOOPBACK_HOSTS:
        raise ValueError(
            f"Refusing non-loopback bind host '{host}'. Allowed: {sorted(ALLOWED_LOOPBACK_HOSTS)}"
        )
    return cleaned


class APIError(Exception):
    """Structured contract error serialized as ErrorEnvelope."""

    def __init__(
        self,
        status_code: int,
        code: str,
        message: str,
        details: dict[str, Any] | None = None,
    ) -> None:
        super().__init__(message)
        self.status_code = status_code
        self.code = code
        self.message = message
        self.details = details or {}


class DaemonStore(Protocol):
    """Storage interface implemented by InMemoryStore (B1.3) and SQLiteMemoryStore (B1.4)."""

    def check_health(self) -> bool: ...
    def create_session(self, title: str | None = None) -> SessionSummary: ...
    def list_sessions(self) -> list[SessionSummary]: ...
    def get_session(self, session_id: str) -> SessionDetail | None: ...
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
    ) -> MessageRecord: ...
    def get_spend_totals(self) -> tuple[float, float]: ...
    def get_approval(self, approval_id: str) -> dict[str, Any] | None: ...
    def create_approval(self, record: dict[str, Any]) -> dict[str, Any]: ...
    def resolve_approval(
        self,
        approval_id: str,
        status: Literal["approved", "edited", "denied", "expired"],
        edited_arguments: dict[str, Any] | None = None,
        reason: str | None = None,
    ) -> dict[str, Any] | None: ...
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
    ) -> str: ...
    def close(self) -> None: ...


class InMemoryStore:
    """Lightweight in-memory store used prior to SQLiteMemoryStore wiring and in isolated tests."""

    def __init__(self) -> None:
        self._sessions: dict[str, SessionDetail] = {}
        self._approvals: dict[str, dict[str, Any]] = {}
        self._audit_logs: list[dict[str, Any]] = []
        self._daily_spend: float = 0.0
        self._monthly_spend: float = 0.0

    def check_health(self) -> bool:
        return True

    def create_session(self, title: str | None = None) -> SessionSummary:
        now = utc_now_iso()
        session_id = make_id("ses")
        detail = SessionDetail(
            session_id=session_id,
            title=(title or "New Session").strip() or "New Session",
            created_at=now,
            updated_at=now,
            total_cost_usd=0.0,
            active_run_id=None,
            messages=[],
        )
        self._sessions[session_id] = detail
        return SessionSummary(**detail.model_dump(exclude={"active_run_id", "messages"}))

    def list_sessions(self) -> list[SessionSummary]:
        ordered = sorted(
            self._sessions.values(), key=lambda s: s.updated_at, reverse=True
        )
        return [
            SessionSummary(**s.model_dump(exclude={"active_run_id", "messages"}))
            for s in ordered
        ]

    def get_session(self, session_id: str) -> SessionDetail | None:
        item = self._sessions.get(session_id)
        return item.model_copy(deep=True) if item else None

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
        session = self._sessions[session_id]
        now = utc_now_iso()
        msg = MessageRecord(id=make_id("msg"), role=role, content=content, created_at=now)
        session.messages.append(msg)
        session.updated_at = now
        session.total_cost_usd = round(session.total_cost_usd + cost_usd, 8)
        self._daily_spend = round(self._daily_spend + cost_usd, 8)
        self._monthly_spend = round(self._monthly_spend + cost_usd, 8)
        return msg

    def get_spend_totals(self) -> tuple[float, float]:
        return self._daily_spend, self._monthly_spend

    def create_approval(self, record: dict[str, Any]) -> dict[str, Any]:
        self._approvals[record["approval_id"]] = dict(record)
        return dict(record)

    def get_approval(self, approval_id: str) -> dict[str, Any] | None:
        item = self._approvals.get(approval_id)
        return dict(item) if item else None

    def resolve_approval(
        self,
        approval_id: str,
        status: Literal["approved", "edited", "denied", "expired"],
        edited_arguments: dict[str, Any] | None = None,
        reason: str | None = None,
    ) -> dict[str, Any] | None:
        item = self._approvals.get(approval_id)
        if item is None:
            return None
        item["status"] = status
        item["edited_arguments"] = edited_arguments
        item["reason"] = reason
        item["resolved_at"] = utc_now_iso()
        return dict(item)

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
        audit_id = make_id("aud")
        self._audit_logs.append(
            {
                "audit_log_id": audit_id,
                "timestamp": utc_now_iso(),
                "session_id": session_id,
                "run_id": run_id,
                "approval_id": approval_id,
                "event_type": event_type,
                "tool_name": tool_name,
                "tier": tier,
                "decision": decision,
                "actor": actor,
                "details": details or {},
                "cost_usd": cost_usd,
            }
        )
        return audit_id

    def close(self) -> None:
        return None


@dataclass
class RunRecord:
    """In-memory state for a decoupled background agent run and its replayable SSE buffer."""

    run_id: str
    session_id: str
    request: CreateRunRequest
    status: str = "running"
    events: list[SSEEnvelope] = field(default_factory=list)
    condition: asyncio.Condition = field(default_factory=asyncio.Condition)
    task: asyncio.Task[None] | None = None
    done: bool = False

    async def emit(self, event_type: SSEEventType, payload: dict[str, Any]) -> SSEEnvelope:
        async with self.condition:
            seq = len(self.events) + 1
            envelope = SSEEnvelope(
                schema_version=SCHEMA_VERSION,
                seq=seq,
                timestamp=utc_now_iso(),
                session_id=self.session_id,
                run_id=self.run_id,
                type=event_type,
                payload=payload,
            )
            self.events.append(envelope)
            if event_type in TERMINAL_EVENT_TYPES:
                self.done = True
                self.status = (
                    "completed"
                    if event_type == "run_completed"
                    else ("cancelled" if event_type == "run_cancelled" else "failed")
                )
            self.condition.notify_all()
            return envelope


RunExecutor = Callable[["DaemonState", RunRecord], Awaitable[None]]


async def default_placeholder_executor(state: DaemonState, run: RunRecord) -> None:
    """Placeholder streaming executor used before B1.6 wires the PydanticAI Agent."""
    assert state.credentials is not None
    model_name = state.credentials.model_for_tier("tier_fast")
    await run.emit(
        "run_started",
        RunStartedPayload(
            provider=state.credentials.provider,
            model=model_name,
            tier="tier_fast",
        ).model_dump(),
    )
    state.store.add_message(run.session_id, "user", run.request.prompt, run_id=run.run_id)
    reply = f"Daemon received prompt: {run.request.prompt}"
    await run.emit("text_delta", TextDeltaPayload(delta=reply).model_dump())
    state.store.add_message(run.session_id, "assistant", reply, run_id=run.run_id)
    await run.emit(
        "run_completed",
        RunCompletedPayload(
            final_text=reply,
            usage_summary=RunUsageSummary(),
        ).model_dump(),
    )


class DaemonState:
    """Holds runtime daemon state, credentials (memory-only), active runs, and approval waiters."""

    def __init__(
        self,
        *,
        home_dir: Path | None = None,
        transport: Literal["unix", "tcp"] = "tcp",
        endpoint: str = "http://127.0.0.1:8765",
        auth_token: str | None = None,
        store: DaemonStore | None = None,
        run_executor: RunExecutor | None = None,
        heartbeat_interval_sec: float = 15.0,
        shutdown_callback: Callable[[], None] | None = None,
        workspace_root: Path | None = None,
        test_model: Any | None = None,
        mcp_bus: MCPBus | None = None,
        sandbox_runner: DockerSandboxRunner | None = None,
    ) -> None:
        self.home_dir = home_dir or Path(
            os.environ.get("BIZAGENT_HOME", str(Path.home() / ".bizagent"))
        )
        env_ws = os.environ.get("BIZAGENT_WORKSPACE_ROOT", "").strip()
        self.workspace_root = workspace_root or (Path(env_ws) if env_ws else Path.cwd())
        self.transport: Literal["unix", "tcp"] = transport
        self.endpoint = endpoint
        self.auth_token = auth_token or secrets.token_hex(32)
        self.pid = os.getpid()
        self.started_monotonic = time.monotonic()
        self.started_at = utc_now_iso()
        self.store: DaemonStore = (
            store if store is not None else SQLiteMemoryStore(self.home_dir / "state.db")
        )
        self.run_executor: RunExecutor = run_executor or execute_agent_run
        self.heartbeat_interval_sec = heartbeat_interval_sec
        self.shutdown_callback = shutdown_callback
        self.test_model = test_model
        self.mcp_bus: MCPBus = mcp_bus if mcp_bus is not None else MCPBus.from_home(self.home_dir)
        self.skill_manager = SkillManager(
            self.store, default_skill_dirs(self.home_dir, self.workspace_root)
        )
        self.sandbox_runner = sandbox_runner or DockerSandboxRunner()
        self.context_window_override: int | None = None

        # Strictly in-memory BYOK credentials (never written to disk or state.db).
        self.credentials: BYOKCredentials | None = None
        self.runs: dict[str, RunRecord] = {}
        self.session_active_run: dict[str, str] = {}
        self.approval_waiters: dict[str, asyncio.Future[dict[str, Any]]] = {}
        self.tier2_pin: str | None = os.environ.get("BIZAGENT_TIER2_PIN")

    @property
    def descriptor_path(self) -> Path:
        return self.home_dir / "daemon.json"

    @property
    def active_runs_count(self) -> int:
        return sum(1 for r in self.runs.values() if not r.done)

    def write_descriptor(self) -> Path:
        self.home_dir.mkdir(parents=True, exist_ok=True)
        descriptor = DaemonDescriptor(
            version=SCHEMA_VERSION,
            pid=self.pid,
            transport=self.transport,
            endpoint=self.endpoint,
            auth_token=self.auth_token,
            started_at=self.started_at,
        )
        path = self.descriptor_path
        path.write_text(descriptor.model_dump_json(indent=2), encoding="utf-8")
        if os.name != "nt":
            os.chmod(path, 0o600)
        return path

    def remove_descriptor(self) -> None:
        try:
            self.descriptor_path.unlink(missing_ok=True)
        except OSError:
            pass

    def start_run(self, session_id: str, request: CreateRunRequest) -> RunRecord:
        run_id = make_id("run")
        run = RunRecord(run_id=run_id, session_id=session_id, request=request)
        self.runs[run_id] = run
        self.session_active_run[session_id] = run_id

        async def _runner() -> None:
            try:
                await self.run_executor(self, run)
                if not run.done:
                    await run.emit(
                        "run_completed",
                        RunCompletedPayload(
                            final_text="",
                            usage_summary=RunUsageSummary(),
                        ).model_dump(),
                    )
            except asyncio.CancelledError:
                if not run.done:
                    await asyncio.shield(
                        run.emit(
                            "run_cancelled",
                            RunCancelledPayload(reason="user_cancelled").model_dump(),
                        )
                    )
                raise
            except Exception as exc:
                if not run.done:
                    await run.emit(
                        "run_failed",
                        RunFailedPayload(
                            code="INTERNAL_ERROR",
                            message=str(exc),
                            recoverable=False,
                        ).model_dump(),
                    )
            finally:
                if self.session_active_run.get(session_id) == run_id:
                    self.session_active_run.pop(session_id, None)

        run.task = asyncio.create_task(_runner(), name=f"bizagent-{run_id}")

        def _on_task_done(task: asyncio.Task[None]) -> None:
            if self.session_active_run.get(session_id) == run_id:
                self.session_active_run.pop(session_id, None)
            if not run.done:
                loop = asyncio.get_running_loop()
                if task.cancelled():
                    loop.create_task(
                        run.emit(
                            "run_cancelled",
                            RunCancelledPayload(reason="user_cancelled").model_dump(),
                        )
                    )
                else:
                    exc = task.exception()
                    if exc is not None:
                        loop.create_task(
                            run.emit(
                                "run_failed",
                                RunFailedPayload(
                                    code="INTERNAL_ERROR",
                                    message=str(exc),
                                    recoverable=False,
                                ).model_dump(),
                            )
                        )

        run.task.add_done_callback(_on_task_done)
        return run


def format_sse_frame(envelope: SSEEnvelope) -> str:
    """Serialize an SSEEnvelope into wire SSE format."""
    data = envelope.model_dump_json()
    return f"id: {envelope.seq}\nevent: {envelope.type}\ndata: {data}\n\n"


def format_heartbeat_frame(session_id: str, run_id: str, seq: int) -> str:
    payload = {
        "schema_version": SCHEMA_VERSION,
        "seq": seq,
        "timestamp": utc_now_iso(),
        "session_id": session_id,
        "run_id": run_id,
        "type": "heartbeat",
        "payload": {"status": "alive"},
    }
    return f"event: heartbeat\ndata: {json.dumps(payload, separators=(',', ':'))}\n\n"


def create_app(state: DaemonState | None = None) -> FastAPI:
    """Build the FastAPI local daemon application adhering to docs/api_contract.md v1.0.0."""
    daemon_state = state or DaemonState()

    @asynccontextmanager
    async def lifespan(_app: FastAPI) -> AsyncIterator[None]:
        daemon_state.write_descriptor()
        try:
            yield
        finally:
            for run in list(daemon_state.runs.values()):
                if run.task and not run.task.done():
                    run.task.cancel()
            daemon_state.remove_descriptor()
            daemon_state.store.close()

    app = FastAPI(
        title="bizagent local daemon",
        version=SCHEMA_VERSION,
        docs_url=None,
        redoc_url=None,
        openapi_url=None,
        lifespan=lifespan,
    )
    app.state.daemon = daemon_state

    @app.exception_handler(APIError)
    async def _handle_api_error(_request: Request, exc: APIError) -> JSONResponse:
        body = ErrorEnvelope(
            error=ErrorBody(code=exc.code, message=exc.message, details=exc.details)
        )
        return JSONResponse(status_code=exc.status_code, content=body.model_dump())

    @app.exception_handler(RequestValidationError)
    async def _handle_validation_error(
        _request: Request, exc: RequestValidationError
    ) -> JSONResponse:
        body = ErrorEnvelope(
            error=ErrorBody(
                code="INVALID_REQUEST",
                message="Request payload failed schema validation.",
                details={"errors": exc.errors()},
            )
        )
        return JSONResponse(status_code=400, content=body.model_dump())

    @app.exception_handler(Exception)
    async def _handle_unexpected_error(_request: Request, exc: Exception) -> JSONResponse:
        body = ErrorEnvelope(
            error=ErrorBody(
                code="INTERNAL_ERROR",
                message=str(exc) or "Unhandled daemon error.",
            )
        )
        return JSONResponse(status_code=500, content=body.model_dump())

    async def require_auth(authorization: str | None = Header(default=None)) -> None:
        if not authorization or not authorization.startswith("Bearer "):
            raise APIError(401, "UNAUTHORIZED", "Missing or invalid local bearer token.")
        presented = authorization[len("Bearer ") :].strip()
        if not secrets.compare_digest(presented, daemon_state.auth_token):
            raise APIError(401, "UNAUTHORIZED", "Missing or invalid local bearer token.")

    @app.get("/v1/health", response_model=HealthResponse, dependencies=[Depends(require_auth)])
    async def get_health() -> HealthResponse:
        daily_spend, monthly_spend = daemon_state.store.get_spend_totals()
        creds = daemon_state.credentials
        return HealthResponse(
            status="ok",
            schema_version=SCHEMA_VERSION,
            pid=daemon_state.pid,
            uptime_sec=int(time.monotonic() - daemon_state.started_monotonic),
            active_runs=daemon_state.active_runs_count,
            provider_configured=creds is not None,
            provider=creds.provider if creds else None,
            adapter=creds.adapter if creds else None,
            models=HealthModels(
                tier_fast=creds.tier_fast_model if creds else None,
                tier_reasoning=creds.tier_reasoning_model if creds else None,
            ),
            spend=HealthSpend(
                daily_spend_usd=daily_spend,
                daily_cap_usd=creds.daily_cap_usd if creds else 5.0,
                monthly_spend_usd=monthly_spend,
                monthly_cap_usd=creds.monthly_cap_usd if creds else 50.0,
            ),
            db_ok=daemon_state.store.check_health(),
        )

    @app.post(
        "/v1/daemon/shutdown",
        response_model=ShutdownResponse,
        dependencies=[Depends(require_auth)],
    )
    async def shutdown_daemon(req: ShutdownRequest | None = None) -> ShutdownResponse:
        payload = req or ShutdownRequest()
        if daemon_state.active_runs_count > 0 and not payload.force:
            raise APIError(
                409,
                "DAEMON_BUSY",
                "Active runs are still in progress. Pass force=true to shut down anyway.",
                details={"active_runs": daemon_state.active_runs_count},
            )
        if daemon_state.shutdown_callback is not None:
            loop = asyncio.get_running_loop()
            loop.call_soon(daemon_state.shutdown_callback)
        return ShutdownResponse(status="shutting_down")

    @app.post(
        "/v1/providers/test",
        response_model=ProviderTestResponse,
        dependencies=[Depends(require_auth)],
    )
    async def test_provider(req: ProviderTestRequest) -> ProviderTestResponse:
        provider_id = req.provider_id or req.provider or ""
        ok, latency_ms, resolved_model, err = await test_provider_connection(
            provider=provider_id,
            api_key=req.api_key,
            model=req.model,
            base_url=req.base_url,
            adapter=req.adapter,
        )
        return ProviderTestResponse(
            ok=ok,
            provider_id=provider_id,
            provider=provider_id,
            adapter=req.adapter or "openai_compatible",
            model=resolved_model,
            latency_ms=latency_ms,
            error=err,
        )

    @app.post(
        "/v1/config/credentials",
        response_model=CredentialsConfigResponse,
        dependencies=[Depends(require_auth)],
    )
    async def configure_credentials(
        req: CredentialsConfigRequest,
    ) -> CredentialsConfigResponse:
        provider_id = req.provider_id or req.provider or ""
        try:
            creds = BYOKCredentials(
                provider=provider_id,
                adapter=req.adapter,
                api_key=SecretStr(req.api_key) if req.api_key else None,
                base_url=req.base_url,
                tier_fast_model=req.tier_fast_model,
                tier_reasoning_model=req.tier_reasoning_model,
                daily_cap_usd=req.daily_cap_usd,
                monthly_cap_usd=req.monthly_cap_usd,
            )
        except ValidationError as exc:
            raise APIError(
                400,
                "INVALID_REQUEST",
                "Invalid BYOK provider credentials configuration.",
                details={"errors": exc.errors()},
            ) from exc

        daemon_state.credentials = creds
        return CredentialsConfigResponse(
            configured=True,
            provider_id=creds.provider,
            provider=creds.provider,
            adapter=creds.adapter or "openai_compatible",
            base_url=creds.base_url,
            tier_fast_model=creds.model_for_tier("tier_fast"),
            tier_reasoning_model=creds.model_for_tier("tier_reasoning"),
        )

    @app.post(
        "/v1/sessions",
        status_code=201,
        response_model=SessionSummary,
        dependencies=[Depends(require_auth)],
    )
    async def create_session(req: CreateSessionRequest | None = None) -> SessionSummary:
        payload = req or CreateSessionRequest()
        return daemon_state.store.create_session(title=payload.title)

    @app.get(
        "/v1/sessions",
        response_model=SessionListResponse,
        dependencies=[Depends(require_auth)],
    )
    async def list_sessions() -> SessionListResponse:
        return SessionListResponse(sessions=daemon_state.store.list_sessions())

    @app.get(
        "/v1/sessions/{session_id}",
        response_model=SessionDetail,
        dependencies=[Depends(require_auth)],
    )
    async def get_session(session_id: str) -> SessionDetail:
        detail = daemon_state.store.get_session(session_id)
        if detail is None:
            raise APIError(404, "SESSION_NOT_FOUND", f"Session '{session_id}' not found.")
        detail.active_run_id = daemon_state.session_active_run.get(session_id)
        return detail

    @app.post(
        "/v1/sessions/{session_id}/runs",
        status_code=202,
        response_model=CreateRunResponse,
        dependencies=[Depends(require_auth)],
    )
    async def start_session_run(
        session_id: str, req: CreateRunRequest
    ) -> CreateRunResponse:
        if daemon_state.store.get_session(session_id) is None:
            raise APIError(404, "SESSION_NOT_FOUND", f"Session '{session_id}' not found.")
        if daemon_state.credentials is None:
            raise APIError(
                422,
                "PROVIDER_NOT_CONFIGURED",
                "No BYOK credentials loaded into daemon memory.",
            )
        run = daemon_state.start_run(session_id, req)
        return CreateRunResponse(
            run_id=run.run_id,
            session_id=session_id,
            status="running",
            events_url=f"/v1/runs/{run.run_id}/events",
        )

    @app.get("/v1/runs/{run_id}/events", dependencies=[Depends(require_auth)])
    async def stream_run_events(
        run_id: str,
        request: Request,
        after_seq: int | None = Query(default=None, ge=0),
        last_event_id: str | None = Header(default=None, alias="Last-Event-ID"),
    ) -> StreamingResponse:
        run = daemon_state.runs.get(run_id)
        if run is None:
            raise APIError(404, "RUN_NOT_FOUND", f"Run '{run_id}' not found.")

        cursor = 0
        if after_seq is not None:
            cursor = after_seq
        elif last_event_id:
            try:
                cursor = max(0, int(last_event_id.strip()))
            except ValueError:
                cursor = 0

        async def _event_stream() -> AsyncIterator[str]:
            nonlocal cursor
            try:
                while True:
                    async with run.condition:
                        pending = [e for e in run.events if e.seq > cursor]
                        task_finished = run.task is not None and run.task.done()
                        if not pending and not run.done and not task_finished:
                            try:
                                await asyncio.wait_for(
                                    run.condition.wait(),
                                    timeout=daemon_state.heartbeat_interval_sec,
                                )
                            except asyncio.TimeoutError:
                                if await request.is_disconnected():
                                    return
                                yield format_heartbeat_frame(run.session_id, run.run_id, cursor)
                                continue
                            pending = [e for e in run.events if e.seq > cursor]
                        is_done = run.done or (run.task is not None and run.task.done())

                    for envelope in pending:
                        cursor = envelope.seq
                        yield format_sse_frame(envelope)
                        if envelope.type in TERMINAL_EVENT_TYPES:
                            return

                    if is_done:
                        return
                    if await request.is_disconnected():
                        return
            except asyncio.CancelledError:
                # Client disconnected: leave the background run task running.
                return

        return StreamingResponse(
            _event_stream(),
            media_type="text/event-stream",
            headers={
                "Cache-Control": "no-cache",
                "Connection": "keep-alive",
                "X-Accel-Buffering": "no",
            },
        )

    @app.post(
        "/v1/runs/{run_id}/cancel",
        response_model=CancelRunResponse,
        dependencies=[Depends(require_auth)],
    )
    async def cancel_run(run_id: str) -> CancelRunResponse:
        run = daemon_state.runs.get(run_id)
        if run is None:
            raise APIError(404, "RUN_NOT_FOUND", f"Run '{run_id}' not found.")
        if run.task and not run.task.done():
            run.task.cancel()
            try:
                await asyncio.wait_for(asyncio.shield(run.task), timeout=0.05)
            except (asyncio.CancelledError, asyncio.TimeoutError, Exception):
                pass
        if (run.task is None or run.task.done()) and not run.done:
            await run.emit(
                "run_cancelled",
                RunCancelledPayload(reason="user_cancelled").model_dump(),
            )
        return CancelRunResponse(run_id=run_id, status="cancelling")

    @app.post(
        "/v1/approvals/{approval_id}",
        response_model=ApprovalDecisionResponse,
        dependencies=[Depends(require_auth)],
    )
    async def resolve_approval(
        approval_id: str, req: ApprovalDecisionRequest
    ) -> ApprovalDecisionResponse:
        record = daemon_state.store.get_approval(approval_id)
        if record is None:
            raise APIError(
                404, "APPROVAL_NOT_FOUND", f"Approval '{approval_id}' not found."
            )
        if record.get("status") != "pending":
            raise APIError(
                409,
                "APPROVAL_ALREADY_RESOLVED",
                f"Approval '{approval_id}' was already resolved ({record.get('status')}).",
            )

        expires_at = record.get("expires_at")
        if expires_at:
            exp_dt = datetime.fromisoformat(expires_at.replace("Z", "+00:00"))
            if datetime.now(timezone.utc) > exp_dt:
                daemon_state.store.resolve_approval(approval_id, "expired")
                raise APIError(
                    410, "APPROVAL_EXPIRED", f"Approval '{approval_id}' has expired."
                )

        if req.decision == "edit" and req.edited_arguments is None:
            raise APIError(
                400,
                "INVALID_REQUEST",
                "edited_arguments is required when decision is 'edit'.",
            )

        tier = int(record.get("tier", 1))
        if tier == 2 and req.decision != "deny":
            challenge = record.get("challenge") or {}
            mode = challenge.get("mode", "phrase")
            if req.signoff is None or req.signoff.mode != mode:
                raise APIError(
                    403,
                    "APPROVAL_SIGNOFF_INVALID",
                    f"Tier 2 approval requires explicit '{mode}' signoff.",
                )
            if mode == "phrase":
                expected = str(challenge.get("expected_phrase") or "")
                if not expected or not secrets.compare_digest(
                    req.signoff.value.strip(), expected.strip()
                ):
                    raise APIError(
                        403,
                        "APPROVAL_SIGNOFF_INVALID",
                        "Tier 2 confirmation phrase did not match.",
                    )
            elif mode == "pin":
                expected_pin = str(
                    challenge.get("expected_pin") or daemon_state.tier2_pin or ""
                )
                if not expected_pin or not secrets.compare_digest(
                    req.signoff.value.strip(), expected_pin.strip()
                ):
                    raise APIError(
                        403,
                        "APPROVAL_SIGNOFF_INVALID",
                        "Tier 2 PIN verification failed.",
                    )

        status_map: dict[str, Literal["approved", "edited", "denied"]] = {
            "approve": "approved",
            "edit": "edited",
            "deny": "denied",
        }
        resolved_status = status_map[req.decision]
        daemon_state.store.resolve_approval(
            approval_id,
            resolved_status,
            edited_arguments=req.edited_arguments,
            reason=req.reason,
        )
        audit_id = daemon_state.store.append_audit_log(
            "hitl_decision",
            session_id=record.get("session_id"),
            run_id=req.run_id,
            approval_id=approval_id,
            tool_name=record.get("tool_name"),
            tier=tier,
            decision=resolved_status,
            actor="user",
            details={
                "reason": req.reason,
                "edited_arguments": req.edited_arguments,
            },
        )

        waiter = daemon_state.approval_waiters.pop(approval_id, None)
        if waiter and not waiter.done():
            waiter.set_result(
                {
                    "status": resolved_status,
                    "edited_arguments": req.edited_arguments,
                    "audit_log_id": audit_id,
                    "reason": req.reason,
                }
            )

        run = daemon_state.runs.get(req.run_id)
        if run is not None and not run.done:
            await run.emit(
                "approval_resolved",
                {
                    "approval_id": approval_id,
                    "tool_call_id": record.get("tool_call_id", ""),
                    "status": resolved_status,
                    "audit_log_id": audit_id,
                },
            )

        return ApprovalDecisionResponse(
            approval_id=approval_id,
            status=resolved_status,
            audit_log_id=audit_id,
            resumed=True,
        )

    return app


def main(argv: list[str] | None = None) -> None:
    """CLI entrypoint for launching the local bizagent FastAPI/Uvicorn daemon."""
    parser = argparse.ArgumentParser(description="bizagent local Python PydanticAI daemon")
    parser.add_argument(
        "--transport",
        choices=("auto", "unix", "tcp"),
        default=os.environ.get("BIZAGENT_TRANSPORT", "auto"),
    )
    parser.add_argument("--host", default=os.environ.get("BIZAGENT_HOST", "127.0.0.1"))
    parser.add_argument(
        "--port", type=int, default=int(os.environ.get("BIZAGENT_PORT", "8765"))
    )
    parser.add_argument("--uds", default=os.environ.get("BIZAGENT_UDS", ""))
    parser.add_argument(
        "--home",
        default=os.environ.get("BIZAGENT_HOME", str(Path.home() / ".bizagent")),
    )
    parser.add_argument(
        "--workspace",
        default=os.environ.get("BIZAGENT_WORKSPACE_ROOT", ""),
    )
    args = parser.parse_args(argv)

    home_dir = Path(args.home)
    transport: Literal["unix", "tcp"]
    if args.transport == "auto":
        transport = "tcp" if os.name == "nt" else "unix"
    else:
        transport = args.transport

    if transport == "unix" and os.name == "nt":
        print(
            "Unix socket transport is unsupported on Windows; falling back to 127.0.0.1 TCP.",
            file=sys.stderr,
        )
        transport = "tcp"

    uvicorn_kwargs: dict[str, Any] = {"log_level": "info"}
    if transport == "unix":
        uds_path = Path(args.uds) if args.uds else home_dir / "run" / "daemon.sock"
        uds_path.parent.mkdir(parents=True, exist_ok=True)
        uds_path.unlink(missing_ok=True)
        endpoint = str(uds_path)
        uvicorn_kwargs["uds"] = endpoint
    else:
        host = validate_bind_host(args.host)
        endpoint = f"http://{host}:{args.port}"
        uvicorn_kwargs["host"] = host
        uvicorn_kwargs["port"] = args.port

    server_holder: dict[str, uvicorn.Server] = {}

    def _trigger_shutdown() -> None:
        srv = server_holder.get("server")
        if srv is not None:
            srv.should_exit = True

    state = DaemonState(
        home_dir=home_dir,
        transport=transport,
        endpoint=endpoint,
        shutdown_callback=_trigger_shutdown,
        workspace_root=Path(args.workspace) if args.workspace else None,
    )
    app = create_app(state)
    config = uvicorn.Config(app, **uvicorn_kwargs)
    server = uvicorn.Server(config)
    server_holder["server"] = server
    server.run()


if __name__ == "__main__":
    main()
