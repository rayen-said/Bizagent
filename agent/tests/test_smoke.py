"""Smoke tests verifying core Track B daemon dependencies import cleanly."""

import bizagent
import fastapi
import pdfplumber
import polars
import pydantic_ai
import uvicorn


def test_core_dependencies_importable() -> None:
    assert bizagent.__version__ == "0.1.0"
    assert hasattr(pydantic_ai, "Agent")
    assert hasattr(fastapi, "FastAPI")
    assert hasattr(uvicorn, "run")
    assert hasattr(pdfplumber, "open")
    assert hasattr(polars, "read_csv")
