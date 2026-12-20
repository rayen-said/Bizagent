"""On-demand SKILL.md playbook indexing and retrieval backed by SQLite FTS5 (B3.2)."""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

_FTS5_RESERVED: frozenset[str] = frozenset({"and", "or", "not", "near"})
_STOPWORDS: frozenset[str] = frozenset(
    {
        "the",
        "and",
        "for",
        "with",
        "from",
        "this",
        "that",
        "these",
        "those",
        "have",
        "has",
        "had",
        "how",
        "can",
        "you",
        "your",
        "our",
        "are",
        "was",
        "were",
        "will",
        "would",
        "should",
        "could",
        "please",
        "what",
        "when",
        "where",
        "which",
        "about",
        "into",
        "over",
        "under",
        "just",
        "also",
        "need",
        "want",
        "help",
        "tell",
        "show",
        "make",
        "give",
    }
)
_WORD_RE = re.compile(r"[A-Za-z0-9]{3,}")
_FRONTMATTER_RE = re.compile(r"^---\s*\n(.*?)\n---\s*\n?(.*)$", re.DOTALL)


@dataclass
class SkillDocument:
    """Parsed SKILL.md operational playbook."""

    name: str
    description: str
    path: Path
    body: str
    tags: list[str] = field(default_factory=list)

    def searchable_content(self) -> str:
        tag_str = " ".join(self.tags)
        return f"{self.name} {self.description} {tag_str}\n{self.body}".strip()


def sanitize_fts5_query(raw_text: str, *, max_terms: int = 12) -> str:
    """Convert arbitrary user prompt text into a syntax-safe SQLite FTS5 MATCH query."""
    tokens: list[str] = []
    seen: set[str] = set()
    for match in _WORD_RE.finditer(raw_text):
        word = match.group(0).lower()
        if word in _FTS5_RESERVED or word in _STOPWORDS:
            continue
        if word in seen:
            continue
        seen.add(word)
        tokens.append(word)
        if len(tokens) >= max_terms:
            break
    if not tokens:
        return ""
    return " OR ".join(f'"{t}"*' for t in tokens)


def parse_skill_markdown(path: Path) -> SkillDocument:
    """Parse a SKILL.md file with optional YAML frontmatter."""
    raw = path.read_text(encoding="utf-8", errors="replace").strip()
    name = path.parent.name
    description = ""
    tags: list[str] = []
    body = raw

    match = _FRONTMATTER_RE.match(raw)
    if match:
        frontmatter, body = match.group(1), match.group(2).strip()
        for line in frontmatter.splitlines():
            if ":" not in line:
                continue
            key, val = line.split(":", 1)
            k = key.strip().lower()
            v = val.strip().strip('"').strip("'")
            if k == "name" and v:
                name = v
            elif k == "description" and v:
                description = v
            elif k == "tags":
                cleaned = v.strip("[]")
                tags = [t.strip().strip('"').strip("'") for t in cleaned.split(",") if t.strip()]

    return SkillDocument(
        name=name,
        description=description,
        path=path,
        body=body,
        tags=tags,
    )


def default_skill_dirs(home_dir: Path, workspace_root: Path) -> list[Path]:
    """Return deduplicated candidate directories containing SKILL.md playbooks."""
    repo_root = Path(__file__).resolve().parents[2]
    raw_dirs = [
        workspace_root / "skills",
        repo_root / "skills",
        home_dir / "skills",
    ]
    unique: list[Path] = []
    seen: set[Path] = set()
    for d in raw_dirs:
        try:
            resolved = d.resolve()
        except OSError:
            resolved = d
        if resolved not in seen:
            seen.add(resolved)
            unique.append(resolved)
    return unique


class SkillManager:
    """Discovers SKILL.md files, syncs them to SQLite FTS5, and retrieves relevant playbooks on demand."""

    def __init__(self, memory: Any, skill_dirs: list[Path]) -> None:
        self.memory = memory
        self.skill_dirs = skill_dirs
        self._mtimes: dict[Path, int] = {}
        self._docs_by_name: dict[str, SkillDocument] = {}

    def sync_index(self) -> int:
        """Scan configured skill directories and index new or updated SKILL.md files into FTS5."""
        indexed = 0
        index_fn = getattr(self.memory, "index_skill", None)
        for directory in self.skill_dirs:
            if not directory.exists() or not directory.is_dir():
                continue
            for skill_file in sorted(directory.rglob("SKILL.md")):
                try:
                    mtime_ns = skill_file.stat().st_mtime_ns
                except OSError:
                    continue
                if self._mtimes.get(skill_file) == mtime_ns:
                    continue
                doc = parse_skill_markdown(skill_file)
                self._mtimes[skill_file] = mtime_ns
                self._docs_by_name[doc.name.lower()] = doc
                if callable(index_fn):
                    index_fn(doc.name, str(doc.path), doc.searchable_content())
                indexed += 1
        return indexed

    def list_skill_names(self) -> list[str]:
        self.sync_index()
        return sorted(doc.name for doc in self._docs_by_name.values())

    def retrieve_for_prompt(self, prompt: str, *, limit: int = 2) -> list[SkillDocument]:
        """Retrieve the most relevant SKILL.md playbooks for a prompt using SQLite FTS5."""
        self.sync_index()
        if not self._docs_by_name:
            return []

        fts_query = sanitize_fts5_query(prompt)
        if not fts_query:
            return []

        search_fn = getattr(self.memory, "search_skills", None)
        if not callable(search_fn):
            return []

        try:
            hits = search_fn(fts_query, limit=limit)
        except Exception:
            return []

        results: list[SkillDocument] = []
        seen: set[str] = set()
        for hit in hits:
            name = str(hit.get("skill_name", "")).lower()
            if name in seen:
                continue
            doc = self._docs_by_name.get(name)
            if doc is not None:
                seen.add(name)
                results.append(doc)
        return results

    def get_by_name_or_search(self, query_or_name: str, *, limit: int = 2) -> list[SkillDocument]:
        """Load a playbook by exact skill name or fall back to SQLite FTS5 search."""
        self.sync_index()
        exact = self._docs_by_name.get(query_or_name.strip().lower())
        if exact is not None:
            return [exact]
        return self.retrieve_for_prompt(query_or_name, limit=limit)
