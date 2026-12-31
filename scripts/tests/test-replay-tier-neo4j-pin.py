#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Pin the replay tier, B-7 gate, and Compose default to one Neo4j digest.

This is the static mirror of the Go lockstep test for issue #10309. It runs
inside scripts/tests/test-verify-replay-tier.sh, which the replay-tier CI job runs
without an eshu-deploy checkout, so the Compose side is only checked live
when ESHU_DEPLOY_CHECKOUT is set. Mutant cases always run on parsed text,
including a synthetic Compose document, so every side stays proven.
"""

from __future__ import annotations

import os
from pathlib import Path
import re
import sys
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/lib"))

from replay_tier_routes import (  # noqa: E402
    _prepr_selector,
    replay_gate_triggers,
    verify_workflow_liveness,
    workflow_paths,
)

GOLDEN_WORKFLOW = ".github/workflows/golden-corpus-gate.yml"
COMPOSE_REL = Path("compose/docker-compose.neo4j.yml")

TIER_PATTERN = re.compile(
    r'^NEO4J_IMAGE="([^"\s]+)"[ \t]*(?:#.*)?$', re.MULTILINE)
GATE_PATTERN = re.compile(
    r"^[ \t]+NEO4J_IMAGE:[ \t]*(\S+)[ \t]*(?:#.*)?$", re.MULTILINE)
COMPOSE_PATTERN = re.compile(
    r"^[ \t]+image:[ \t]*\$\{NEO4J_IMAGE:-([^}\s]+)\}[ \t]*(?:#.*)?$",
    re.MULTILINE)
DIGEST_PATTERN = re.compile(r"^[^@\s]+@sha256:([0-9a-f]{64})$")


def extract_pin(label: str, content: str, pattern: re.Pattern[str]) -> str:
    """Return the one active Neo4j pin in a source document."""
    matches = pattern.findall(content)
    if len(matches) != 1:
        raise ValueError(
            f"{label} carries {len(matches)} active NEO4J_IMAGE pins, "
            "want exactly 1")
    return matches[0]


def digest_of(label: str, ref: str) -> str:
    """Return the 64-hex sha256 digest of an image ref or raise."""
    match = DIGEST_PATTERN.match(ref)
    if match is None:
        raise ValueError(f"{label} image {ref!r} has no full 64-hex "
                         "sha256 digest")
    return match.group(1)


def validate_lockstep(tier_ref: str, gate_ref: str,
                      compose_ref: str | None) -> None:
    """Check tier == B-7 whole-string and digest equality across sides."""
    if tier_ref != gate_ref:
        raise ValueError(
            f"replay tier NEO4J_IMAGE {tier_ref!r} differs from "
            f"golden-corpus-gate NEO4J_IMAGE {gate_ref!r}")
    digest = digest_of("replay tier scripts/verify/replay-tier.sh", tier_ref)
    digest_of(GOLDEN_WORKFLOW, gate_ref)
    if compose_ref is not None:
        compose_digest = digest_of(
            "compose/docker-compose.neo4j.yml default", compose_ref)
        if compose_digest != digest:
            raise ValueError(
                "compose/docker-compose.neo4j.yml default image "
                f"{compose_ref!r} digest sha256:{compose_digest} differs "
                f"from replay tier digest sha256:{digest}")


def require_golden_wired(trigger_sets: dict[str, set[str]],
                         selector: re.Pattern[str]) -> None:
    """Require the B-7 workflow to re-select the replay tier everywhere."""
    for label, triggers in trigger_sets.items():
        if GOLDEN_WORKFLOW not in triggers:
            raise ValueError(f"{label} does not trigger on {GOLDEN_WORKFLOW}")
    if selector.match(GOLDEN_WORKFLOW) is None:
        raise ValueError("scripts/dev/pre-pr.sh replay-tier selector does "
                         f"not match {GOLDEN_WORKFLOW}")


def live_trigger_sets(root: Path) -> tuple[dict[str, set[str]], re.Pattern[str]]:
    """Read the live replay-tier trigger sets with the production parsers."""
    workflow = (root / ".github/workflows/replay.yml").read_text()
    registry = (root / "specs/ci/gates.d/gates-15.yaml").read_text()
    fragment = (root / "specs/ci/pr-workflows.d/replay.yml"
                ).read_text()
    prepr = (root / "scripts/dev/pre-pr.sh").read_text()
    sets = {
        ".github/workflows/replay.yml tier filter paths":
            verify_workflow_liveness(workflow),
        "specs/ci/gates.d/gates-15.yaml replay-tier triggers":
            replay_gate_triggers(registry),
        "specs/ci/pr-workflows.d/replay.yml paths":
            workflow_paths(fragment, "replay.yml"),
    }
    return sets, _prepr_selector(prepr)


def live_compose_ref() -> str | None:
    """Read the Compose Neo4j default when a deploy checkout is available."""
    checkout = os.environ.get("ESHU_DEPLOY_CHECKOUT", "")
    if not checkout:
        print("SKIP compose side: ESHU_DEPLOY_CHECKOUT is unset, so the "
              "compose digest is proven by go/internal/invariants/deploycontract under "
              "test.yml, not by this replay-tier mirror.")
        return None
    content = (Path(checkout) / COMPOSE_REL).read_text()
    return extract_pin("compose/docker-compose.neo4j.yml", content,
                       COMPOSE_PATTERN)


class Neo4jPinLockstepTest(unittest.TestCase):
    """Live pins plus standing mutants for every side of the lockstep."""

    GOOD_DIGEST = (
        "eabfbb042bdaca2fd5e1950db1329b22c794eee80f0eacc4e7a729d44b2e863f")
    GOOD = f"ghcr.io/eshu-hq/ci-neo4j-community@sha256:{GOOD_DIGEST}"
    OTHER = "a" * 64
    COMPOSE = f"neo4j:2026-community@sha256:{GOOD_DIGEST}"

    def compose_text(self, ref: str) -> str:
        """Build a synthetic Compose document carrying one Neo4j default."""
        return f"services:\n  neo4j:\n    image: ${{NEO4J_IMAGE:-{ref}}}\n"

    def test_live_pins_in_lockstep_and_trigger_wiring(self) -> None:
        """The committed tier, B-7, and wired triggers hold one digest."""
        tier = extract_pin(
            "scripts/verify/replay-tier.sh",
            (ROOT / "scripts/verify/replay-tier.sh").read_text(),
            TIER_PATTERN)
        gate = extract_pin(
            GOLDEN_WORKFLOW, (ROOT / GOLDEN_WORKFLOW).read_text(),
            GATE_PATTERN)
        validate_lockstep(tier, gate, live_compose_ref())
        trigger_sets, selector = live_trigger_sets(ROOT)
        require_golden_wired(trigger_sets, selector)

    @staticmethod
    def _flip_digest(digest: str) -> str:
        """Return a distinct valid 64-hex digest derived from a live pin."""
        return ("b" if digest[0] == "a" else "a") + digest[1:]

    def test_tier_digest_perturbed_fails(self) -> None:
        tier_src = (ROOT / "scripts/verify/replay-tier.sh").read_text()
        live_tier = extract_pin("tier", tier_src, TIER_PATTERN)
        live_digest = digest_of("live tier", live_tier)
        mutated = tier_src.replace(live_digest, self._flip_digest(live_digest), 1)
        self.assertNotEqual(mutated, tier_src)
        bad_tier = extract_pin("tier", mutated, TIER_PATTERN)
        gate = extract_pin(
            GOLDEN_WORKFLOW, (ROOT / GOLDEN_WORKFLOW).read_text(),
            GATE_PATTERN)
        live_compose = f"neo4j:2026-community@sha256:{live_digest}"
        with self.assertRaisesRegex(ValueError, "differs from golden-corpus-gate"):
            validate_lockstep(bad_tier, gate, live_compose)

    def test_gate_digest_perturbed_fails(self) -> None:
        tier = extract_pin(
            "tier", (ROOT / "scripts/verify/replay-tier.sh").read_text(),
            TIER_PATTERN)
        gate_src = (ROOT / GOLDEN_WORKFLOW).read_text()
        live_gate = extract_pin("gate", gate_src, GATE_PATTERN)
        live_digest = digest_of("live gate", live_gate)
        mutated = gate_src.replace(live_digest, self._flip_digest(live_digest), 1)
        self.assertNotEqual(mutated, gate_src)
        bad_gate = extract_pin("gate", mutated, GATE_PATTERN)
        live_compose = f"neo4j:2026-community@sha256:{live_digest}"
        with self.assertRaisesRegex(ValueError, "differs from golden-corpus-gate"):
            validate_lockstep(tier, bad_gate, live_compose)

    def test_tier_repository_differs_from_gate_fails(self) -> None:
        bad = self.GOOD.replace("ci-neo4j-community", "other-neo4j")
        with self.assertRaisesRegex(ValueError, "differs from"):
            validate_lockstep(bad, self.GOOD, self.COMPOSE)

    def test_tag_only_and_empty_repo_refs_fail(self) -> None:
        for bad in ("ghcr.io/eshu-hq/ci-neo4j-community:latest",
                    f"@sha256:{self.GOOD_DIGEST}"):
            with self.assertRaisesRegex(ValueError, "no full 64-hex"):
                validate_lockstep(bad, bad, self.COMPOSE)

    def test_commented_out_and_trailing_pins_fail(self) -> None:
        for label, doc, pattern in (
            ("tier comment", f'# NEO4J_IMAGE="{self.GOOD}"\n', TIER_PATTERN),
            ("tier same-line override",
             f'NEO4J_IMAGE="{self.GOOD}"; NEO4J_IMAGE="neo4j:latest"\n',
             TIER_PATTERN),
            ("gate comment", f"  # NEO4J_IMAGE: {self.GOOD}\n", GATE_PATTERN),
            ("gate trailing token",
             f"  NEO4J_IMAGE: {self.GOOD} extra\n", GATE_PATTERN),
            ("compose comment only",
             f"services:\n  neo4j:\n    # image: ${{NEO4J_IMAGE:-{self.COMPOSE}}}\n",
             COMPOSE_PATTERN),
            ("compose comment + unpinned active",
             f"services:\n  neo4j:\n    # image: ${{NEO4J_IMAGE:-{self.COMPOSE}}}\n"
             "    image: neo4j:latest\n",
             COMPOSE_PATTERN),
        ):
            with self.subTest(label=label):
                with self.assertRaisesRegex(ValueError, "active NEO4J_IMAGE pins"):
                    extract_pin(label, doc, pattern)

    def test_compose_default_digest_perturbed_fails(self) -> None:
        bad_ref = extract_pin(
            "compose fixture", self.compose_text(
                f"neo4j:2026-community@sha256:{self.OTHER}"),
            COMPOSE_PATTERN)
        validate_lockstep(  # Control: the clean synthetic pair passes.
            self.GOOD, self.GOOD,
            extract_pin("compose fixture", self.compose_text(self.COMPOSE),
                        COMPOSE_PATTERN))
        with self.assertRaisesRegex(ValueError, "compose.*differs"):
            validate_lockstep(self.GOOD, self.GOOD, bad_ref)

    def test_removed_trigger_wiring_fails(self) -> None:
        wf = (ROOT / ".github/workflows/replay.yml").read_text()
        reg = (ROOT / "specs/ci/gates.d/gates-15.yaml").read_text()
        frag = (ROOT / "specs/ci/pr-workflows.d/replay.yml").read_text()
        prepr = (ROOT / "scripts/dev/pre-pr.sh").read_text()
        live_sets, live_sel = live_trigger_sets(ROOT)
        head, marker, tail = wf.partition("            tier:\n")
        self.assertTrue(marker)
        with self.assertRaisesRegex(ValueError, "does not trigger"):
            require_golden_wired(
                {"workflow": verify_workflow_liveness(
                    head + marker + tail.replace(f"              - '{GOLDEN_WORKFLOW}'\n", "", 1))},
                live_sel)
        with self.assertRaisesRegex(ValueError, "does not trigger"):
            require_golden_wired(
                {"registry": replay_gate_triggers(
                    reg.replace(f'      - "{GOLDEN_WORKFLOW}"\n', "", 1))},
                live_sel)
        with self.assertRaisesRegex(ValueError, "does not trigger"):
            require_golden_wired(
                {"fragment": workflow_paths(
                    frag.replace(f"  - {GOLDEN_WORKFLOW}\n", "", 1),
                    "replay.yml")},
                live_sel)
        prefix, marker, suffix = prepr.partition("run_or_defer replay-tier ")
        self.assertTrue(marker)
        mutated_suffix = suffix.replace("|golden-corpus-gate", "", 1)
        self.assertNotEqual(mutated_suffix, suffix)
        with self.assertRaisesRegex(ValueError, "pre-pr replay-tier selector"):
            _prepr_selector(prefix + marker + mutated_suffix)
        with self.assertRaisesRegex(ValueError, "selector does not match"):
            require_golden_wired(live_sets, re.compile(r"^scripts/only\.sh"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
