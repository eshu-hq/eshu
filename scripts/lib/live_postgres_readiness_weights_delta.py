#!/usr/bin/env python3
"""Base commit and base drift for the per-change weights gate (#10171).

``wt.delta_errors`` needs the drift of the commit a change starts from. This
module picks that commit and measures its drift from its own plan and weights,
so no list of grandfathered tests is kept anywhere. Every failure to find or
read the base raises ``BaseUnavailable``: the gate never falls back to the
whole-plan pool or to ``HEAD~1``, because either would pass or fail a change
for debt it did not write.
"""

from __future__ import annotations

from dataclasses import dataclass
import io
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
from typing import Mapping, TextIO

import live_postgres_readiness_weights as wt

OVERRIDE_ENV = "ESHU_READINESS_DRIFT_BASE"
RESULTS_SCRIPT = "scripts/lib/live_postgres_readiness_results.py"
ARCHIVE_PATHS = ("scripts/lib", "specs/generated/live-postgres-readiness-weights.v2.json",
                 "specs/live-postgres-readiness-weights.v2.json",
                 "specs/generated/live-postgres-readiness-weights.v1.json",
                 "specs/live-postgres-readiness-weights.v1.json")
WEIGHTS_V2 = "specs/generated/live-postgres-readiness-weights.v2.json"
LEGACY_WEIGHTS_V2 = "specs/live-postgres-readiness-weights.v2.json"
WEIGHTS_V1 = "specs/generated/live-postgres-readiness-weights.v1.json"
LEGACY_WEIGHTS_V1 = "specs/live-postgres-readiness-weights.v1.json"
LIST_TIMEOUT_SECONDS = 120
NO_CHANGE_NOTICE = "no change measured (base == HEAD)"


class BaseUnavailable(Exception):
    """The change's base commit, plan, or weights could not be read."""


@dataclass(frozen=True)
class Base:
    """The commit a change is measured against and how it was chosen."""

    commit: str
    how: str


def _git(repo: Path, *args: str) -> subprocess.CompletedProcess[str]:
    """Run git in ``repo`` without raising on a non-zero exit."""
    return subprocess.run(["git", "-C", str(repo), *args], text=True,
                          capture_output=True, check=False)


def _commit(repo: Path, rev: str) -> str | None:
    """Resolve ``rev`` to a commit id, or None when it names no commit here."""
    proc = _git(repo, "rev-parse", "--verify", "--quiet", f"{rev}^{{commit}}")
    return proc.stdout.strip() if proc.returncode == 0 and proc.stdout.strip() else None


def _first_parent(repo: Path) -> str | None:
    """Return HEAD's first parent when its object is present."""
    proc = _git(repo, "rev-list", "--parents", "-n", "1", "HEAD")
    fields = proc.stdout.split() if proc.returncode == 0 else []
    return _commit(repo, fields[1]) if len(fields) > 1 else None


def _is_merge_commit(repo: Path) -> bool:
    """Report whether HEAD has two parents in this clone."""
    proc = _git(repo, "rev-list", "--parents", "-n", "1", "HEAD")
    return proc.returncode == 0 and len(proc.stdout.split()) == 3


def resolve_base(repo: Path, env: Mapping[str, str]) -> Base:
    """Pick the commit this change is measured against.

    Order: the ``ESHU_READINESS_DRIFT_BASE`` override; the first parent of a
    pull-request merge ref, which is the base branch as GitHub combined it and
    does not move when the base branch does; the previous commit on a push
    event; the merge base with ``origin/main`` for a local branch.

    Raises:
        BaseUnavailable: No base can be read, for example a depth-1 checkout.
    """
    override = env.get(OVERRIDE_ENV, "")
    if override:
        commit = _commit(repo, override)
        if commit is None:
            raise BaseUnavailable(f"{OVERRIDE_ENV}={override!r} names no commit in this clone")
        return Base(commit, f"{OVERRIDE_ENV}")
    event = env.get("GITHUB_EVENT_NAME", "")
    if event == "pull_request" and _is_merge_commit(repo):
        parent = _first_parent(repo)
        if parent:
            return Base(parent, "first parent of the pull-request merge ref")
    if event == "push":
        parent = _first_parent(repo)
        if parent:
            return Base(parent, "previous commit of the push")
    if event in ("pull_request", "push"):
        # A CI checkout that lost its parents must not fall through to a
        # merge base with a ref that happens to equal HEAD: that reads as an
        # empty change and passes every PR.
        raise BaseUnavailable(
            f"the {event} checkout has no parent commit to measure this change against "
            f"(the hermetic job needs fetch-depth: 2; set {OVERRIDE_ENV} to override)")
    merge_base = _git(repo, "merge-base", "origin/main", "HEAD")
    if merge_base.returncode == 0 and merge_base.stdout.strip():
        return Base(merge_base.stdout.strip(), "merge base with origin/main")
    raise BaseUnavailable(
        "no base commit to measure this change against: the clone has neither the merge "
        "ref's parents nor origin/main (CI checkouts need fetch-depth: 2; locally run "
        f"git fetch origin main or set {OVERRIDE_ENV})")


def _extract(repo: Path, commit: str, target: Path) -> None:
    """Extract the planner inputs of ``commit`` into ``target``."""
    present = [path for path in ARCHIVE_PATHS
               if _git(repo, "cat-file", "-e", f"{commit}:{path}").returncode == 0]
    proc = subprocess.run(["git", "-C", str(repo), "archive", "--format=tar", commit,
                           *present], capture_output=True, check=False)
    if proc.returncode != 0:
        raise BaseUnavailable(f"cannot read the weights and planner at {commit}: "
                              f"{proc.stderr.decode(errors='replace').strip()}")
    with tarfile.open(fileobj=io.BytesIO(proc.stdout)) as archive:
        archive.extractall(target, filter="data")


def _plan(root: Path, commit: str) -> list[str]:
    """Run the base's own ``list-packages`` and flatten it to plan lines."""
    proc = subprocess.run([sys.executable, str(root / RESULTS_SCRIPT), "list-packages"],
                          cwd=root, text=True, capture_output=True, check=False,
                          timeout=LIST_TIMEOUT_SECONDS)
    if proc.returncode != 0:
        raise BaseUnavailable(f"list-packages failed at {commit} (exit {proc.returncode}): "
                              f"{proc.stderr.strip()}")
    runs = []
    for row in proc.stdout.splitlines():
        fields = row.split("\t")
        if len(fields) != 3:
            raise BaseUnavailable(f"malformed list-packages row at {commit}: {row!r}")
        runs.extend(f"{fields[0]}|{test}" for test in fields[2].split(" "))
    if not runs:
        raise BaseUnavailable(f"list-packages printed no tests at {commit}")
    return runs


def _history_weights(path: Path) -> wt.Weights | wt.WeightsV2:
    """Load another commit's weights, tolerating its retired shard count.

    Drift measurement only reads the file's test key set, so the
    history-tolerant v2 parse (every other check unchanged) is the right
    tool for a base that predates the active count. Anything else malformed
    still raises ValueError for the caller to refuse.
    """
    import json

    import live_postgres_readiness_v2 as v2

    try:
        return wt.load_weights(path)
    except ValueError:
        # Mirror the loader's v1/v2 sibling preference: the base's own
        # count lives in its v2 file when one exists.
        target = path.with_name(path.name[:-8] + ".v2.json") if path.name.endswith(".v1.json") else path
        candidate = target if target.exists() else path
        parsed = json.loads(candidate.read_text(encoding="utf-8"),
                            object_pairs_hook=wt._unique_object,
                            parse_constant=wt._reject_constant)
        if isinstance(parsed, dict) and parsed.get("schema_version") == 2:
            return v2.weights_from_json(parsed, history=True)
        raise


def load_base_drift(repo: Path, commit: str) -> wt.Drift:
    """Measure the drift of ``commit``'s plan against ``commit``'s weights.

    Raises:
        BaseUnavailable: The commit lacks a readable plan or weights file.
    """
    with tempfile.TemporaryDirectory(prefix="readiness-drift-base-") as tmp:
        root = Path(tmp)
        _extract(repo, commit, root)
        weights_path = next((root / rel for rel in (
            WEIGHTS_V2, LEGACY_WEIGHTS_V2, WEIGHTS_V1, LEGACY_WEIGHTS_V1)
            if (root / rel).exists()), None)
        if weights_path is None:
            raise BaseUnavailable(f"{WEIGHTS_V2} is absent at {commit}: no weights to measure")
        try:
            weights = _history_weights(weights_path)
            return wt.drift_report(_plan(root, commit), weights)
        except ValueError as error:
            raise BaseUnavailable(f"weights or plan at {commit} are unusable: {error}")


def emit_no_change_notice(base: Base, environ: Mapping[str, str], stream: TextIO) -> None:
    """Write an operator notice when the resolved base equals HEAD.

    unittest prints its progress dots to the same stream with no trailing
    newline, and the Actions runner reads a workflow command only at the start
    of a line. The leading newline matches ``wt.emit_pool_signal`` so the
    notice is never swallowed by those dots.
    """
    marker = ("::notice title=readiness weights delta::"
              if environ.get("GITHUB_ACTIONS") == "true" else "note: ")
    print(f"\n{marker}{NO_CHANGE_NOTICE}: {base.how} {base.commit}", file=stream)


def check_change_drift(repo: Path, drift: wt.Drift, environ: Mapping[str, str],
                       stream: TextIO) -> tuple[Base, list[str]]:
    """Measure ``drift`` against its resolved base commit and emit operator signals.

    When the resolved base is ``HEAD`` itself (for example on a scheduled run
    on ``main``), no delta is measured; this still checks ``drift`` against
    ``base`` so uncommitted local edits cannot slip through, emits an explicit
    ``no change measured (base == HEAD)`` notice when the delta passes, and
    still runs ``wt.pool_signal`` / ``wt.emit_pool_signal`` against ``HEAD``.
    """
    base = resolve_base(repo, environ)
    errors = wt.delta_errors(drift, load_base_drift(repo, base.commit))
    if errors:
        return base, errors
    head = _commit(repo, "HEAD")
    if head is not None and base.commit == head:
        emit_no_change_notice(base, environ, stream)
    signal = wt.pool_signal(drift)
    if signal:
        wt.emit_pool_signal(signal, environ, stream)
    return base, errors
