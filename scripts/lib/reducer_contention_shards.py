#!/usr/bin/env python3
"""Partition the storage/postgres contention suite into balanced CI shards
and emit dynamic `-run` / `--select` selectors for every contention gate step.

The single source of truth for storage/postgres shard assignment is
`reducer_contention_shards.json`, and for subpackage test enrollment is
`reducer_contention_inventory.json`. Workflow steps read their selector at
runtime via:

    python3 ../scripts/lib/reducer_contention_shards.py --selector --step '<step>'

Rebalance the shard file deterministically with:

    python3 scripts/lib/reducer_contention_shards.py --rebalance --write
"""

import argparse
import json
from pathlib import Path
import re
import sys

SHARD_FILE = Path(__file__).with_name("reducer_contention_shards.json")
WORKFLOW = Path(".github/workflows/postgres-and-concurrency.yml")
INVENTORY = Path(__file__).with_name("reducer_contention_inventory.json")
PACKAGE = "github.com/eshu-hq/eshu/go/internal/storage/postgres"
RUN_FLAG = re.compile(r"(?<=-run ')[^']+(?=')")
SELECT_FLAG = re.compile(r"(?<=--select ')[^']+(?=')")
TIMEOUT_FLAG = re.compile(r"(?<=-timeout )[0-9]+(?=s )")

STRESS_STEP = "Run fan-out stress proof"
STRESS_TEST = "TestFanOutRaceConcurrentStressLive"

STEP_PACKAGES: dict[str, str] = {
    "Run projector queue contention proofs": f"{PACKAGE}/queue/projector",
    "Run reducer queue contention proofs": f"{PACKAGE}/queue/reducer",
    "Run readiness wait ledger proofs": f"{PACKAGE}/readiness/wait",
    "Run workflow control contention proofs": f"{PACKAGE}/workflow/control",
    "Run supply fan-out package proofs": f"{PACKAGE}/supply/fanout",
    STRESS_STEP: f"{PACKAGE}/supply/fanout",
    "Run supply evidence package proofs": f"{PACKAGE}/supply/evidence",
    "Run supply advisory package proofs": f"{PACKAGE}/supply/advisory",
    "Run shared intents package proofs": f"{PACKAGE}/intents",
    "Run status store package proofs": f"{PACKAGE}/status/store",
    "Run generation retention package proofs": f"{PACKAGE}/retention/generation",
    "Run supply winners package proofs": f"{PACKAGE}/supply/winners",
    "Run ingestion package proofs": f"{PACKAGE}/ingestion",
    "Run liveness package proofs": f"{PACKAGE}/liveness",
    "Run facts store package proofs": f"{PACKAGE}/facts/store",
}

# Non-inventory or cross-enrolled proofs that relocated out of root
# storage/postgres into their owning subpackages and remain pinned by Go
# enrollment guards in reducer-contention-gate.
STEP_EXTRA_PATTERNS: dict[str, tuple[str, ...]] = {
    "Run shared intents package proofs": (
        "TestCoveredByEmittedFullSuccessorShapesAgainstPostgres",
        "TestSupersededGenerationIDsAgainstPostgres",
        "TestSupersededGenerationIDsDefersToInFlightProducersAgainstPostgres",
        "TestSupersededGenerationIDsDefersToPhaseRepairRowsAgainstPostgres",
    ),
    "Run reducer queue contention proofs": (
        "TestReducerClaimFencedSiblingBecomesClaimableAfterAck",
        "TestReducerContentionGateCrossScopeReadinessConvergesAtTheElapsedBound",
        "TestReducerContentionGateCrossScopeReadinessDeferralKeepsItsAttemptBudget",
        "TestReducerQueueAckBatchFencesSupersededClaimLive",
    ),
    "Run supply winners package proofs": (
        "TestPendingSentinelStaysStickyLive",
        "TestReopenShadowCountsWouldSkipButStillReopensLive",
        "TestReopenShadowFailClosedMatrixLive",
        "TestReopenUnionsStampOnSucceededHolderLive",
        "TestScopePassStateWatermarkIsGenerationBoundLive",
        "TestSupplyChainImpactWinnersEnrichmentCarry11466Live",
        "TestSupplyChainImpactWinnersEnrichmentCarryConcurrent11466Live",
    ),
    # Wave 4B: these proofs left root storage/postgres with FactStore. The
    # facts/store contention step selects inventory rows plus these names.
    "Run facts store package proofs": (
        "TestReducerContentionGateActiveCodeCallSymbolLoaderAheadManifestKeepsProducer",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderAnchorsComposerKeys",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderAnchorsPackageKeys",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderCrossRepository",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderDirtyNonProducerStaysGated",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderIgnoresVendoredManifests",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderKeepsNpmAndComposerNamesApart",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesPHPFunctionKeys",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesPHPInstanceKeys",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesStaticMemberKeys",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderSkipsFixturePackageManifests",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderSkipsScanForUnpublishedComposerPackage",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderSkipsScanForVendoredOnlyPackage",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderSkipsScanWithoutProducer",
        "TestReducerContentionGateActiveCodeCallSymbolLoaderSupersedeThenDeltaHole",
        "TestReducerContentionGateContentFilesBackfillAttributesOnlyCleanScopes",
        "TestReducerContentionGateContentGenerationTagActivatedTagReadsClean",
        "TestReducerContentionGateContentGenerationTagAheadWriteReadsDirty",
        "TestReducerContentionGateContentGenerationTagDangledAndNullTagReadDirty",
        "TestReducerContentionGateContentGenerationTagGoModDirtLegs",
        "TestReducerContentionGateContentGenerationTagManifestLessScopeWithSignalReadsDirty",
        "TestReducerContentionGateContentWriterBlankGenerationStoresNull",
        "TestReducerContentionGateContentWriterStampsGenerationTag",
        "TestReducerContentionGateManifestLessDirtyRuleKeepsEveryScopeThatCanNeedAProducer",
        "TestReducerContentionGateManifestLessDirtyRuleMatchesUncoveredProjectionWriters",
        "TestReducerContentionGateManifestLessDirtyRuleNaiveRuleLosesTheHole",
        "TestReducerContentionGateManifestLessDirtyRuleReturnsTheSameDefinitions",
        "TestReducerContentionGateManifestLessDirtyRuleSeededRedGreen",
        "TestStatusActiveFactWorkItemsCTEUsesGenerationIndex",
    ),
}


def split_alternatives(expression: str) -> list[str]:
    """Split a `^(a|b|c)` filter into its top-level alternatives."""
    if not (expression.startswith("^(") and expression.endswith(")")):
        raise ValueError(f"filter is not of the form ^(...): {expression[:40]}")
    depth = 0
    current = ""
    alternatives: list[str] = []
    for char in expression[2:-1]:
        depth += char == "("
        depth -= char == ")"
        if depth < 0:
            raise ValueError("unbalanced group in filter")
        if char == "|" and depth == 0:
            alternatives.append(current)
            current = ""
        else:
            current += char
    if depth != 0:
        raise ValueError("unbalanced group in filter")
    alternatives.append(current)
    return alternatives


def render_filter(patterns: list[str]) -> str:
    """Return the `-run` and `--select` expression for one shard."""
    if not patterns:
        raise ValueError("shard filter cannot be empty")
    return "^(" + "|".join(patterns) + ")"


def load_shards(path: Path = SHARD_FILE) -> dict:
    """Read the reviewed shard file."""
    data = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(data.get("shards"), list) or not data["shards"]:
        raise ValueError("shard file needs a nonempty shards list")
    return data


def step_selector(
    step: str,
    *,
    root: Path | None = None,
    inventory: dict[str, dict[str, object]] | None = None,
    data: dict | None = None,
) -> str:
    """Return the exact `-run` / `--select` regex for one workflow proof step."""
    shard_data = data if data is not None else load_shards()
    for shard in shard_data["shards"]:
        if shard["step"] == step:
            return render_filter([alt["pattern"] for alt in shard["alternatives"]])
    if step == STRESS_STEP:
        return f"^({STRESS_TEST})$"
    if step not in STEP_PACKAGES:
        raise ValueError(f"unknown contention step: {step}")
    package = STEP_PACKAGES[step]
    if inventory is None:
        inv_path = (root / "scripts/lib" / INVENTORY.name) if root is not None else INVENTORY
        inventory = json.loads(inv_path.read_text(encoding="utf-8"))
    tests = {
        name
        for row in inventory.values()
        if row.get("package") == package
        for name in row.get("tests", [])
    }
    if step == "Run supply fan-out package proofs":
        tests.discard(STRESS_TEST)
    tests.update(STEP_EXTRA_PATTERNS.get(step, ()))
    if not tests:
        raise ValueError(f"no tests selected for contention step: {step}")
    return "^(" + "|".join(sorted(tests)) + ")$"


def dump_shards(data: dict) -> str:
    """Serialize the shard file with one alternative per line, deterministically."""
    head = {key: value for key, value in data.items() if key != "shards"}
    lines = ["{"]
    for key, value in head.items():
        lines.append(f"  {json.dumps(key)}: {json.dumps(value)},")
    lines.append('  "shards": [')
    for number, shard in enumerate(data["shards"]):
        lines.append("    {")
        for key, value in shard.items():
            if key != "alternatives":
                lines.append(f"      {json.dumps(key)}: {json.dumps(value)},")
        lines.append('      "alternatives": [')
        alts = [f"        {json.dumps(alt)}" for alt in shard["alternatives"]]
        lines.append(",\n".join(alts))
        lines.append("      ]")
        lines.append("    }" + ("," if number + 1 < len(data["shards"]) else ""))
    lines += ["  ]", "}", ""]
    return "\n".join(lines)


def shard_seconds(shard: dict) -> float:
    """Return the measured seconds a shard's alternatives sum to."""
    return round(sum(alt["seconds"] for alt in shard["alternatives"]), 1)


def overlap_groups(patterns: list[str], test_names: list[str]) -> list[list[int]]:
    """Group alternative indexes that select a common test name."""
    parent = list(range(len(patterns)))

    def find(index: int) -> int:
        while parent[index] != index:
            parent[index] = parent[parent[index]]
            index = parent[index]
        return index

    compiled = [re.compile("^(?:" + pattern + ")") for pattern in patterns]
    for name in test_names:
        hits = [i for i, rx in enumerate(compiled) if rx.search(name)]
        for other in hits[1:]:
            parent[find(other)] = find(hits[0])
    groups: dict[int, list[int]] = {}
    for index in range(len(patterns)):
        groups.setdefault(find(index), []).append(index)
    return sorted(groups.values(), key=min)


def partition(seconds: list[float], groups: list[list[int]], count: int) -> list[list[int]]:
    """Assign alternative groups to `count` shards, longest first onto the lightest."""
    weight = lambda group: sum(seconds[i] for i in group)  # noqa: E731
    shards: list[list[int]] = [[] for _ in range(count)]
    totals = [0.0] * count
    for group in sorted(groups, key=lambda g: (-weight(g), min(g))):
        target = min(range(count), key=lambda s: (totals[s], s))
        shards[target].extend(group)
        totals[target] += weight(group)
    return [sorted(shard) for shard in shards]


def rebalance(data: dict, test_names: list[str]) -> dict:
    """Return the shard file with its alternatives repartitioned by the rule."""
    alts = sorted(
        (alt for shard in data["shards"] for alt in shard["alternatives"]),
        key=lambda alt: alt["pattern"],
    )
    patterns = [alt["pattern"] for alt in alts]
    if len(set(patterns)) != len(patterns):
        raise ValueError("duplicate shard alternative")
    groups = overlap_groups(patterns, test_names)
    placed = partition([alt["seconds"] for alt in alts], groups, len(data["shards"]))
    result = json.loads(json.dumps(data))
    for shard, indexes in zip(result["shards"], placed):
        shard["alternatives"] = [alts[i] for i in indexes]
    return result


def step_block(workflow: str, step: str) -> re.Match[str]:
    """Locate one named workflow step's text."""
    pattern = re.compile(
        rf"(?ms)^      - name: {re.escape(step)}\n.*?(?=^      - name: |^  [A-Za-z][\w-]*:\n|\Z)"
    )
    matches = list(pattern.finditer(workflow))
    if len(matches) != 1:
        raise ValueError(f"expected one workflow step named {step}, found {len(matches)}")
    return matches[0]


def rewrite_workflow(workflow: str, data: dict) -> str:
    """Render every shard's timeout (and any legacy inline filters) into its step."""
    for shard in data["shards"]:
        match = step_block(workflow, shard["step"])
        block = match.group(0)
        if '-run "${selector}"' not in block:
            filter_text = render_filter([alt["pattern"] for alt in shard["alternatives"]])
            for flag in (RUN_FLAG, SELECT_FLAG):
                if len(flag.findall(block)) != 1:
                    raise ValueError(f"step {shard['step']} needs one {flag.pattern} filter")
                block = flag.sub(lambda _: filter_text, block, count=1)
        block = TIMEOUT_FLAG.sub(lambda _: str(data["timeout_seconds"]), block, count=1)
        workflow = workflow[: match.start()] + block + workflow[match.end():]
    return workflow


REQUIRED_ROOT_SHARD_ENV_KEYS: tuple[str, ...] = (
    "ESHU_POSTGRES_DSN",
    "ESHU_POSTGRES_DISPOSABLE",
    "ESHU_REQUIRE_ACTIVE_WORK_PROJECTION_PROOF",
    "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN",
    "ESHU_PROJECTOR_SUPERSESSION_PROOF_DISPOSABLE",
    "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE",
    "ESHU_GENERATION_LIVENESS_PROOF_DSN",
    "ESHU_REDUCER_ACK_RECLAIM_PROOF_DSN",
    "ESHU_REDUCER_ACK_RECLAIM_PROOF_DISPOSABLE",
    "ESHU_SUPERSEDED_GENERATION_PROOF_DSN",
    "ESHU_POSTGRES_TEST_DSN",
    "ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF",
    "ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN",
    "ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE",
    "ESHU_REQUIRE_ACCEPTANCE_MONOTONIC_PROOF",
    "ESHU_REQUIRE_SERVICE_LINEAGE_SCOPE_PROOF",
    "ESHU_REQUIRE_RETENTION_MIGRATED_SCHEMA_PROOF",
)

TEST_FUNC_PATTERN = re.compile(r"^func (Test\w+)\(", re.MULTILINE)


def verify_root_shard_envs(steps: dict[str, str], shard_data: dict) -> None:
    """Require every root storage shard step to set all proof DSN/disposable env vars."""
    for shard in shard_data["shards"]:
        step_name = shard["step"]
        body = steps.get(step_name, "")
        present = set(re.findall(r"(?m)^          (ESHU_[A-Z0-9_]+): .+$", body))
        missing = [key for key in REQUIRED_ROOT_SHARD_ENV_KEYS if key not in present]
        if missing:
            raise ValueError(
                f"{step_name}: missing required proof env key(s): {missing}"
            )


def verify_step_extra_patterns(
    root: Path, extra_patterns: dict[str, tuple[str, ...]] | None = None
) -> None:
    """Fail closed if any STEP_EXTRA_PATTERNS test name no longer exists in its Go package."""
    patterns_by_step = STEP_EXTRA_PATTERNS if extra_patterns is None else extra_patterns
    prefix = "github.com/eshu-hq/eshu/"
    for step_name, names in patterns_by_step.items():
        package = STEP_PACKAGES.get(step_name)
        if not package or not package.startswith(prefix):
            raise ValueError(f"unknown step in STEP_EXTRA_PATTERNS: {step_name}")
        pkg_dir = root / package[len(prefix):]
        if not pkg_dir.is_dir():
            continue
        actual = {
            name
            for path in pkg_dir.glob("*_test.go")
            for name in TEST_FUNC_PATTERN.findall(path.read_text(encoding="utf-8"))
        }
        stale = [name for name in names if name not in actual]
        if stale:
            raise ValueError(
                f"{step_name}: stale STEP_EXTRA_PATTERNS test(s) missing from {package}: {stale}"
            )


def inventory_tests(root: Path) -> list[str]:
    """Return every enrolled storage/postgres test name."""
    inventory = json.loads((root / "scripts/lib" / INVENTORY.name).read_text())
    return sorted(
        name
        for row in inventory.values()
        if row["package"] == PACKAGE
        for name in row["tests"]
    )


def main() -> int:
    """Rebalance shards, update workflow timeouts, or print one step selector."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--repo-root", type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument("--rebalance", action="store_true", help="repartition the shard file")
    parser.add_argument("--write", action="store_true", help="render workflow timeouts/filters")
    parser.add_argument("--selector", action="store_true", help="print the -run selector for --step")
    parser.add_argument("--step", help="workflow step name for --selector")
    args = parser.parse_args()
    if args.selector:
        if args.rebalance or args.write or not args.step:
            parser.error("--selector requires --step and cannot combine with --rebalance/--write")
        print(step_selector(args.step, root=args.repo_root))
        return 0
    if not (args.rebalance or args.write):
        parser.error("pass --selector --step STEP, --rebalance, --write, or both")
    data = load_shards()
    if args.rebalance:
        data = rebalance(data, inventory_tests(args.repo_root))
        SHARD_FILE.write_text(dump_shards(data), encoding="utf-8")
    if args.write:
        path = args.repo_root / WORKFLOW
        path.write_text(rewrite_workflow(path.read_text(encoding="utf-8"), data), encoding="utf-8")
    for shard in data["shards"]:
        print(f"{shard['step']}: {len(shard['alternatives'])} alternatives, {shard_seconds(shard)} s")
    return 0


if __name__ == "__main__":
    sys.exit(main())
