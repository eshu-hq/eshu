# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Reads the deleted scoped AGENTS.md corpus from git and splits it into blocks.

A block is one list item or paragraph with its whitespace normalised.
"""

from __future__ import annotations

import hashlib
import os
import re
import subprocess
from typing import NamedTuple

# The sole parent of 4818aa17ee, the commit that deleted the scoped files.
REVISION = "98decc023d09206cd924409fd8a0874c3176a358"
CORPUS_SIZE = 1321
CORPUS_RE = re.compile(r"^(go|sdk)/(.+/)?AGENTS\.md$")
CLUSTER_MIN_FILES = 5

_ITEM_RE = re.compile(r"\s*([-*]|\d+\.)\s")
_IMPORT_RE = re.compile(
    r"\b(import(s|ed|ing|er|ers|able)?|depend(s|ed|ing|ency|encies|ent|ents)?)\b", re.I)
# Deliberately broad: a block this misses is disposed no-prohibition-word
# without review, so over-matching is the safe direction.
_PROHIBIT_RE = re.compile(
    r"\b(not|never|no|nothing|none|only|without|cannot|forbid(s|den|ding)?|"
    r"prohibit(s|ed)?|avoid|ban(s|ned)?|free|stdlib-only|leaf|instead|rather|"
    r"stays?|must|keep)\b|n't\b", re.I)
_NAV_HEADING_RE = re.compile(r"read (these )?first|read order|start here|see also|related", re.I)


class Block(NamedTuple):
    """One corpus block."""

    path: str
    line: int
    text: str
    heading: str

    @property
    def directory(self) -> str:
        """Returns the repo-relative directory of the block's file."""
        return os.path.dirname(self.path)


def parse_sections(text: str) -> list[tuple[int, str, str]]:
    """Returns (first line, normalised text, heading) for every block."""
    out: list[tuple[int, str, str]] = []
    current: list[str] = []
    start, heading = 0, ""

    def flush() -> None:
        if current:
            joined = " ".join(part.strip() for part in current)
            out.append((start, re.sub(r"\s+", " ", joined), heading))
            current.clear()

    for number, raw in enumerate(text.split("\n"), 1):
        line = raw.rstrip("\r")
        if not line.strip() or line.startswith("#"):
            flush()
            if line.startswith("#"):
                heading = line.lstrip("#").strip()
            continue
        if _ITEM_RE.match(line):
            flush()
        if not current:
            start = number
        current.append(line)
    flush()
    return out


def parse_blocks(text: str) -> list[tuple[int, str]]:
    """Returns (first line, normalised text) for every block."""
    return [(line, block) for line, block, _ in parse_sections(text)]


def is_import_block(text: str) -> bool:
    """Reports whether text names an import or a dependency."""
    return bool(_IMPORT_RE.search(text))


def has_prohibition(text: str) -> bool:
    """Reports whether text carries a prohibition word."""
    return bool(_PROHIBIT_RE.search(text))


def is_nav(block: Block) -> bool:
    """Reports whether block is a reading-list item."""
    return bool(_NAV_HEADING_RE.search(block.heading) and _ITEM_RE.match(block.text))


def block_id(text: str) -> str:
    """Returns the stable identifier of a block text or cluster key."""
    return hashlib.sha1(text.encode("utf-8")).hexdigest()[:10]


def mask(text: str, path: str) -> str:
    """Returns the cluster key: code spans and own directory names masked."""
    key = re.sub(r"`[^`]*`", "`X`", text)
    names = {part for part in os.path.dirname(path).split("/")[-2:] if len(part) > 2}
    for name in sorted(names, key=len, reverse=True):
        key = re.sub(r"(?i)\b" + re.escape(name) + r"\b", "PKG", key)
    # Templated AWS rules name their service in prose, in a form the directory
    # name does not always match ("Route 53 Resolver" under route53resolver).
    key = re.sub(r"\bKeep [A-Z0-9][^`.;]{0,60}? (API|metadata) (access|calls) behind\b",
                 r"Keep SVC \1 \2 behind", key)
    return re.sub(r"\s+", " ", key)


def load(root: str, revision: str, expected: int) -> list[Block]:
    """Returns every block of the corpus at revision.

    Raises:
        RuntimeError: the revision is unreadable (a shallow clone) or the
            corpus does not hold the expected number of files.
    """
    listing = _git(root, "ls-tree", "-r", "--name-only", revision).decode("utf-8")
    paths = sorted(p for p in listing.splitlines() if CORPUS_RE.match(p))
    if len(paths) != expected:
        raise RuntimeError(f"corpus at {revision} holds {len(paths)} files, want {expected}")
    request = "".join(f"{revision}:{p}\n" for p in paths).encode("utf-8")
    stream = _git(root, "cat-file", "--batch", stdin=request)
    blocks, offset = [], 0
    for path in paths:
        end = stream.index(b"\n", offset)
        header = stream[offset:end].split()
        if len(header) != 3:
            raise RuntimeError(f"cannot read {path} at {revision}")
        size = int(header[2])
        body = stream[end + 1:end + 1 + size].decode("utf-8")
        offset = end + 2 + size
        blocks.extend(Block(path, line, text, heading) for line, text, heading in parse_sections(body))
    return blocks


def clusters(blocks: list[Block]) -> dict[str, list[Block]]:
    """Returns cluster key to members for keys present in enough files."""
    grouped: dict[str, list[Block]] = {}
    for block in blocks:
        grouped.setdefault(mask(block.text, block.path), []).append(block)
    return {
        key: members for key, members in grouped.items()
        if len({m.path for m in members}) >= CLUSTER_MIN_FILES
    }


def _git(root: str, *args: str, stdin: bytes | None = None) -> bytes:
    proc = subprocess.run(["git", *args], cwd=root, input=stdin, capture_output=True, check=False)
    if proc.returncode != 0:
        message = proc.stderr.decode("utf-8", "replace").strip()
        raise RuntimeError(f"git {args[0]} failed (a shallow clone lacks {REVISION}): {message}")
    return proc.stdout
