"""Shared fixtures for replay-tier enrollment tests."""

from __future__ import annotations

from pathlib import Path
import shutil


ROOT = Path(__file__).resolve().parents[2]


def copy_route_sources(destination: Path) -> None:
    """Copy the production route inputs for controlled mutations."""
    for name in (".github/workflows/ci.yml",
                 ".github/workflows/postgres-and-concurrency.yml",
                 ".github/workflows/e2e-integration.yml",
                 "specs/ci/pr-workflows.d/postgres-and-concurrency.yml",
                 "specs/ci/pr-workflows.d/e2e-integration.yml",
                 "specs/ci/gates.d/gates-15.yaml",
                 "specs/ci/gates.d/gates-09.yaml", "scripts/dev/pre-pr.sh"):
        target = destination / name
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(ROOT / name, target)
    shutil.copytree(ROOT / "specs/ci/live-tests.d", destination / "specs/ci/live-tests.d")
