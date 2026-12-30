#!/usr/bin/env python3
"""Verify source enrollment and Go events for scheduled PostgreSQL proofs."""

import argparse
import json
import os
from pathlib import Path
import re
import sys

from postgres_scheduled_contract import (
    ADMIN_ENVS, DATABASES, DSNS, IMAGE, MIN_GROUP_COUNTS, PACKAGES, PR_PATHS,
    GROUP_LABELS, QUEUE_GROUP_TIMEOUTS, READINESS_GROUPS,
    STORAGE_GROUPS,
)
from postgres_scheduled_actions import (
    BULK_ACTION, READINESS_ACTION, STORAGE_ACTION, expand_action,
    expand_actions as expand_reviewed_actions,
)
from postgres_scheduled_artifacts import assemble_proof_bundle, verify_artifact_sources
from reducer_contention_events import verify_events as verify_go_events
from postgres_scheduled_fragments import load_inventory as load_fragments, inventory_digest
from postgres_scheduled_manifest import build_manifest as build_source_bound_manifest
from postgres_scheduled_matrix import (
    root_storage_groups, verify_aggregate_bundle, verify_leg_uploads,
    verify_root_storage_builds,
)
from postgres_scheduled_workflow import (
    JOB_ORDER, LEG_JOBS, SERVICE_JOBS, job_blocks, named_step,
    verify_canonical_workflow, verify_proof_step_exact, verify_setup_steps,
    verify_trigger as verify_workflow_trigger,
)


INVENTORY = Path(__file__).with_name("postgres_scheduled_inventory.json")
WORKFLOW = Path(".github/workflows/live-postgres.yml")
FRAGMENT = Path("specs/ci/pr-workflows.d/live-postgres.yml")
TEST_PATTERN = re.compile(r"^func (Test\w+)\(", re.MULTILINE)
GROUP_TIMEOUTS = {
    # About 2x the slowest -race run (462 s, #11185). The group runs first in
    # its leg, so a hang still hits this before the 40 min job cap.
    "claim": "15m",
    "secret_lines": "8m",
    "ack_family": "10m",
    "crossplane": "7m",
    "infra_inventory": "7m",
    "freshness_links_scale": "30m",
    "freshness_links_a": "10m",
    "freshness_links_b": "10m",
    # #12599: the old single readiness group reached 718.6s of this 12m timeout
    # (job 150312492808) and timed out on a slower runner (job 150329962057).
    # Each half now runs ~340s (50% headroom) with the timeout unchanged, so a
    # hang still fails fast. Add a third group before either half passes ~430s.
    "readiness_a": "12m",
    "readiness_b": "12m",
    # #12593: readiness_c (QA-shape 84.10 s, family 26.65 s baselines) keeps
    # the halves' 12m; fanout gains the 185.63 s correlation-reopen cost
    # proof, so 15m keeps about 2x headroom inside the 40 min job cap.
    "readiness_c": "12m",
    "fanout": "15m",
    # #12614: the scaled trust-chain proof (1M decoy rows) adds ~91 s under
    # -race locally to a group that ran 96.8 s hosted (job 150580764822);
    # projected hosted 213-279 s. 10m keeps about 2x headroom and still fires
    # before the 40 min job cap, since this group runs last in its leg.
    # Split the scaled proof into its own group if the first hosted run with
    # it exceeds 300 s, or later before this group passes 360 s (60% of 600 s).
    "disposable_storage": "10m",
}
GROUP_TIMEOUTS.update(QUEUE_GROUP_TIMEOUTS)


def expand_bulk_action(workflow: str, action: str) -> str:
    """Expand only the bulk composite."""
    return expand_action(workflow, action, "bulk")


def expand_actions(workflow: str, root: Path) -> str:
    """Expand every reviewed composite into the workflow."""
    return expand_reviewed_actions(workflow, root)


def group_selector(inventory: dict[str, dict[str, object]], group: str) -> str:
    """Return the exact anchored Go -run selector for one enrolled group."""
    if group not in PACKAGES:
        raise ValueError(f"unknown scheduled PostgreSQL group: {group}")
    raw = [
        name for row in inventory.values() if row.get("group") == group
        for name in row.get("tests", [])
    ]
    if not raw:
        raise ValueError(f"no enrolled tests for group: {group}")
    for name in raw:
        if not isinstance(name, str) or not re.fullmatch(r"Test\w+", name):
            raise ValueError(f"invalid test identifier in group {group}: {name!r}")
    tests = sorted(set(raw))
    if len(tests) != len(raw):
        raise ValueError(f"duplicate test identifier in group: {group}")
    return "^(" + "|".join(tests) + ")$"


def verify_trigger(workflow: str, inventory: dict[str, dict[str, object]], fragment: str) -> None:
    """Verify the canonical scheduled and narrow PR trigger."""
    verify_canonical_workflow(workflow)
    verify_workflow_trigger(workflow, inventory, PR_PATHS, fragment)


def load_inventory(path: Path = INVENTORY) -> dict[str, dict[str, object]]:
    """Load the reviewed exact file and test inventory."""
    return load_fragments(path)


def verify_inventory(root: Path, inventory: dict[str, dict[str, object]]) -> None:
    """Reject source, schedule, backend, selector, or event-check drift."""
    workflow = (root / WORKFLOW).read_text(encoding="utf-8")
    if "--local-simulation" in workflow or "--allow-local-simulation" in workflow:
        raise ValueError("local simulation cannot appear in hosted workflow")
    expanded = expand_actions(workflow, root)
    verify_trigger(expanded, inventory, (root / FRAGMENT).read_text(encoding="utf-8"))
    if IMAGE not in expanded or "postgres:latest" in expanded:
        raise ValueError("pinned PostgreSQL backend missing")
    blocks = job_blocks(expanded)
    if [job for job in blocks if job in JOB_ORDER] != list(JOB_ORDER):
        raise ValueError("hosted proof legs differ from reviewed matrix")
    for job in SERVICE_JOBS:
        if blocks[job].count(IMAGE) != 1:
            raise ValueError(f"pinned PostgreSQL service must appear once: {job}")
    if IMAGE in blocks["scheduled-aggregate"]:
        raise ValueError("aggregate job must not run a database service")
    setup_steps = re.split(r"(?m)^      - name:", blocks["scheduled-setup"])
    aggregate_steps = re.split(r"(?m)^      - name:", blocks["scheduled-aggregate"])
    verify_setup_steps(setup_steps)
    for group, package in PACKAGES.items():
        # Packages in the nested go/tools module (#13507) run from go/tools,
        # one level deeper than parent-module packages run from go/.
        if "/go/tools/" in package:
            package_path = "./" + package.split("/go/tools/", 1)[1]
            scripts_prefix = "../../scripts"
            git_prefix = "../.."
        else:
            package_path = "./" + package.split("/go/", 1)[1]
            scripts_prefix = "../scripts"
            git_prefix = ".."
        timeout = GROUP_TIMEOUTS.get(group, "6m")
        arguments = (
            " -args -containerimage-bootstrap=1"
            " -containerimage-database=eshu_containerimage_scheduled"
            if group == "containerimage" else ""
        )
        selector_line = (
            f'selector="$(python3 {scripts_prefix}/lib/postgres_scheduled_runner.py '
            f'--selector --group {group})"'
        )
        pattern = re.compile(
            r"(?m)^\s*" + re.escape(selector_line) + r"\n\s*"
            r"go test -json -race -count=1 -timeout="
            + timeout + " "
            + re.escape(package_path)
            + r' -run "\$\{selector\}"' + re.escape(arguments)
            + r" \| tee \"\$\{RUNNER_TEMP\}/"
            + re.escape(group)
            + r"\.jsonl\"$"
        )
        leg_steps = [
            step
            for job in LEG_JOBS
            for step in re.split(r"(?m)^      - name:", blocks[job])
            if pattern.search(step)
        ]
        if len(leg_steps) != 1:
            raise ValueError(f"missing or duplicate selector for {group}")
        step = leg_steps[0]
        group_selector(inventory, group)
        if group in DSNS:
            if step.count(f"{DSNS[group]}: postgres://") != 1:
                raise ValueError(f"missing or duplicate DSN for {group}")
            dsn = (
                "postgres://eshu:change-me@localhost:15432/"
                f"{DATABASES[group]}?sslmode=disable"
            )
            if step.count(f"{DSNS[group]}: {dsn}") != 1:
                raise ValueError(f"wrong fresh database for {group}")
            extras = {
                "ack_family": ("ESHU_POSTGRES_DSN",),
                "claim": ("ESHU_POSTGRES_DSN", "ESHU_REDUCER_FAIRNESS_PROOF_DSN", "ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN"),
                "fanout": ("ESHU_REDUCER_FAIRNESS_PROOF_DSN", "ESHU_CORRELATION_REOPEN_COST_PROOF_DSN"),
                "readiness_a": ("ESHU_POSTGRES_DSN", "ESHU_DEFERRED_PARTITION_PROOF_DSN"),
                "readiness_b": ("ESHU_POSTGRES_DSN", "ESHU_DEFERRED_PARTITION_PROOF_DSN"),
                "readiness_c": ("ESHU_POSTGRES_DSN", "ESHU_DEFERRED_PARTITION_PROOF_DSN", "ESHU_RELATIONSHIP_FAMILY_INDEX_PROOF_DSN"),
            }
            for _new, _donor in (("ack_family_reducer", "ack_family"), ("claim_projector", "claim"), ("claim_reducer", "claim"),
                                 ("fanout_reducer", "fanout"), ("fanout_ingestion", "fanout"),
                                 ("readiness_a_queue", "readiness_a"), ("readiness_b_queue", "readiness_b"),
                                 ("readiness_a_ingestion", "readiness_a"), ("readiness_b_ingestion", "readiness_b"),
                                 ("readiness_a_ownedpackage", "readiness_a"), ("readiness_a_relationship", "readiness_a")):
                extras[_new] = extras[_donor]
            for name in extras.get(group, ()):
                if step.count(f"{name}: {dsn}") != 1:
                    raise ValueError(f"secondary DSN differs for {group}")
            if group == "search" and step.count('ESHU_SEARCH_INDEX_PARTITION_LIVE: "1"') != 1:
                raise ValueError("search partition opt-in missing")
            if group == "freshness_links_a":
                if step.count('          ESHU_7127_W11_COST: "1"') != 1:
                    raise ValueError("missing freshness cost opt-in for chunk A")
            if group == "freshness_links_scale":
                for line in (
                    'ESHU_7127_W11_COST: "1"',
                    "ESHU_RETENTION_TIMING_DSN: postgres://eshu:change-me@localhost:15432/"
                    "eshu_freshness_scheduled?sslmode=disable",
                    'ESHU_RETENTION_TIMING_MODE: "run"',
                    'ESHU_RETENTION_TIMING_FIXTURES: "link"',
                    'ESHU_RETENTION_TIMING_FIXTURE: "link"',
                    "ESHU_CHANGED_SINCE_LINK_SCALE_DSN: postgres://eshu:change-me@localhost:15432/"
                    "eshu_freshness_scale?sslmode=disable",
                    'ESHU_CHANGED_SINCE_LINK_SCALE_BASE_REF: "HEAD"',
                    'ESHU_CHANGED_SINCE_LINK_SCALE_ROUNDS: "1"',
                    'ESHU_CHANGED_SINCE_LINK_SCALE_VALID_ROUNDS: "1"',
                    'ESHU_CHANGED_SINCE_LINK_SCALE_DEADLINE: "30m"',
                    'ESHU_CHANGED_SINCE_LINK_SCALE_PROOF: "p3"',
                    "ESHU_RETENTION_TIMING_MODE=build go test -race -count=1 "
                    "-timeout=10m ./internal/storage/postgres/freshness/links "
                    "-run '^TestRetentionTimingP8$'",
                ):
                    if step.count(f"          {line}") != 1:
                        raise ValueError(f"missing freshness links fixture pin: {line}")
                if step.count("internal/storage/postgres/freshness/links/testdata/7127-link-writer-fixture.sql") != 1:
                    raise ValueError("missing freshness links scale fixture load")
        else:
            for prefix in ADMIN_ENVS[group]:
                dsn = (
                    f"{prefix}_DSN: postgres://eshu:change-me@localhost:15432/"
                    "postgres?sslmode=disable"
                )
                if step.count(dsn) != 1 or step.count(f'{prefix}_DISPOSABLE: "1"') != 1:
                    raise ValueError(f"missing admin DSN or disposable opt-in for {group}")
        verifier = (
            f"python3 {scripts_prefix}/lib/postgres_scheduled_runner.py --events "
            f'"${{RUNNER_TEMP}}/{group}.jsonl" --group {group}'
        )
        if len(re.findall(r"(?m)^          " + re.escape(verifier) + r"$", step)) != 1:
            raise ValueError(f"missing event verifier for {group}")
        if len(re.findall(r"(?m)^          set -euo pipefail$", step)) != 1:
            raise ValueError(f"missing fail-closed shell for {group}")
        if (step.count('          effective_config="$(go env GOFLAGS GOWORK)"') != 2 or
                step.count('          test -z "$effective_config"') != 2 or
                step.count(f'          proof_status="$(git -C {git_prefix} status --porcelain --untracked-files=all)"') != 2 or
                step.count('          test -z "$proof_status"') != 2):
            raise ValueError(f"reviewed source guard missing for {group}")
        if re.search(r"(?m)^\s*if:", step):
            raise ValueError(f"conditional proof step for {group}")
        verify_proof_step_exact(
            group, step, package_path, timeout, arguments,
            DSNS, DATABASES, ADMIN_ENVS,
        )
    scheduled_text = "".join(blocks[job] for job in JOB_ORDER)
    if scheduled_text.count("set -euo pipefail") != len(PACKAGES) + 1:
        raise ValueError("every scheduled package step requires fail-closed shell")
    all_steps = re.split(r"(?m)^      - name:", expanded)
    for group, database in DATABASES.items():
        label = GROUP_LABELS.get(group, group)
        create_index, create_step = named_step(all_steps, f"Create fresh {label} database")
        expected_create = (
            '        run: docker exec "${{ job.services.postgres.id }}" '
            'psql -v ON_ERROR_STOP=1 -U eshu -d postgres '
            f"-c 'CREATE DATABASE {database}'"
        )
        dsn = f"{DSNS[group]}: postgres://eshu:change-me@localhost:15432/{database}?sslmode=disable"
        create_lines = [
            line for line in create_step.splitlines()
            if line.strip() and not line.lstrip().startswith("#")
        ]
        if (create_lines != [f" Create fresh {label} database", expected_create]
                or expanded.count(f"-c 'CREATE DATABASE {database}'") != 1
                or expanded.count(dsn) != 1):
            raise ValueError(f"fresh database and DSN mismatch for {group}")
        run_name = {"infra_inventory": "Run infra inventory proofs",
                    "ack_family": "Run ACK and completion proofs"}.get(
                        group, f"Run {label} proofs")
        run_index, _ = named_step(all_steps, run_name)
        if create_index >= run_index:
            raise ValueError(f"fresh database is not created before {group}")

    for relative, row in inventory.items():
        group, package, tests = row.get("group"), row.get("package"), row.get("tests")
        if group not in PACKAGES or package != PACKAGES[group]:
            raise ValueError(f"wrong inventory group or package: {relative}")
        if not isinstance(tests, list) or not tests or tests != sorted(set(tests)):
            raise ValueError(f"invalid inventory tests: {relative}")
        if package != "github.com/eshu-hq/eshu/" + relative.rsplit("/", 1)[0]:
            raise ValueError(f"wrong source package: {relative}")
        source = (root / relative).read_text(encoding="utf-8")
        actual = sorted(TEST_PATTERN.findall(source))
        if actual != tests:
            raise ValueError(f"source Test inventory changed: {relative}")
    for group, (min_files, min_tests) in MIN_GROUP_COUNTS.items():
        rows = [row for row in inventory.values() if row.get("group") == group]
        if len(rows) < min_files or sum(len(row.get("tests", [])) for row in rows) < min_tests:
            raise ValueError(f"scheduled proof enrollment shrank below floor for {group}")
    verify_leg_uploads(blocks)
    verify_root_storage_builds(blocks)
    verify_aggregate_bundle(aggregate_steps)


def verify_events(path: Path, package: str, expected: set[str]) -> bool:
    """Require each enrolled test and the package to run and pass once."""
    return verify_go_events(path, package, expected, sys.stderr)


def build_manifest(
    inventory: dict[str, dict[str, object]], event: str, run_id: str,
    run_attempt: str, run_url: str, reviewed_head_sha: str,
    checkout_sha: str, backend_identity: str, event_sha: str | None = None,
    source_root: Path | None = None,
    local_simulation: bool = False,
) -> dict[str, object]:
    """Describe one hosted attempt using the enrolled source contract."""
    return build_source_bound_manifest(
        inventory, event, run_id, run_attempt, run_url,
        reviewed_head_sha, checkout_sha, backend_identity,
        event_sha, source_root, local_simulation,
        inventory_path=INVENTORY, packages=PACKAGES, image=IMAGE,
    )


def verify_hosted_environment(manifest: dict[str, object]) -> None:
    """Bind hosted proof metadata to the current GitHub Actions attempt."""
    if os.environ.get("GITHUB_ACTIONS") != "true":
        return
    if os.environ.get("GITHUB_REPOSITORY") != "eshu-hq/eshu":
        raise ValueError("hosted repository differs from proof manifest")
    for field, variable, label in (
        ("event", "GITHUB_EVENT_NAME", "event"),
        ("run_id", "GITHUB_RUN_ID", "run ID"),
        ("checkout_sha", "GITHUB_SHA", "checkout SHA"),
        ("event_sha", "GITHUB_SHA", "event SHA"),
    ):
        if str(manifest.get(field)) != os.environ.get(variable):
            raise ValueError(f"hosted {label} differs from current GitHub run")
    current_attempt = os.environ.get("GITHUB_RUN_ATTEMPT", "")
    manifest_attempt = manifest.get("run_attempt")
    if (not current_attempt.isdecimal() or int(current_attempt) < 1
            or not isinstance(manifest_attempt, int)
            or manifest_attempt < 1 or manifest_attempt > int(current_attempt)):
        raise ValueError("hosted run attempt differs from current GitHub run")
    if manifest.get("event") == "pull_request":
        event_path = os.environ.get("GITHUB_EVENT_PATH")
        if not event_path:
            raise ValueError("hosted pull request event path missing")
        event = json.loads(Path(event_path).read_text(encoding="utf-8"))
        pull_request = event.get("pull_request") if isinstance(event, dict) else None
        head = pull_request.get("head") if isinstance(pull_request, dict) else None
        expected_head = head.get("sha") if isinstance(head, dict) else None
        if manifest.get("reviewed_head_sha") != expected_head:
            raise ValueError("hosted reviewed head SHA differs from pull request")


def verify_proof_bundle(
    bundle: Path, inventory: dict[str, dict[str, object]],
    source_root: Path | None = None,
    allow_local_simulation: bool = False,
) -> None:
    """Require a matching manifest and every strict Go event stream."""
    manifest_path = bundle / "manifest.json"
    if not manifest_path.is_file():
        raise ValueError("missing hosted proof manifest")
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    if not isinstance(manifest, dict):
        raise ValueError("invalid hosted proof manifest")
    origin = manifest.get("proof_origin")
    if origin not in {"hosted", "local_simulation"}:
        raise ValueError("invalid proof origin")
    if origin == "local_simulation" and not allow_local_simulation:
        raise ValueError("local simulation is not hosted proof")
    if allow_local_simulation and os.environ.get("GITHUB_ACTIONS") == "true":
        raise ValueError("local simulation cannot pass in GitHub Actions")
    expected = build_manifest(
        inventory=inventory,
        event=manifest.get("event"),
        run_id=manifest.get("run_id"),
        run_attempt=str(manifest.get("run_attempt", "")),
        run_url=manifest.get("run_url"),
        reviewed_head_sha=manifest.get("reviewed_head_sha"),
        checkout_sha=manifest.get("checkout_sha"),
        event_sha=manifest.get("event_sha"),
        backend_identity=manifest.get("postgres_identity"),
        source_root=source_root,
        local_simulation=origin == "local_simulation",
    )
    if manifest.get("inventory_sha256") != expected["inventory_sha256"]:
        raise ValueError("hosted proof inventory checksum mismatch")
    if manifest.get("source_sha256") != expected["source_sha256"]:
        raise ValueError("hosted proof source checksum mismatch")
    if manifest != expected:
        raise ValueError("hosted proof manifest differs from expected run")
    verify_hosted_environment(manifest)
    if os.environ.get("GITHUB_ACTIONS") == "true":
        verify_artifact_sources(
            bundle, manifest, int(os.environ["GITHUB_RUN_ATTEMPT"]))
    for group, package in PACKAGES.items():
        path = bundle / f"{group}.jsonl"
        if not path.is_file():
            raise ValueError(f"missing hosted event stream: {group}")
        tests = {
            test for row in inventory.values() if row["group"] == group
            for test in row["tests"]
        }
        if not verify_events(path, package, tests):
            raise ValueError(f"invalid hosted event stream: {group}")


def main() -> int:
    """Check the committed inventory, then optionally one Go event stream."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo-root", type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument("--events", type=Path)
    parser.add_argument("--selector", action="store_true")
    parser.add_argument("--group", choices=tuple(PACKAGES))
    parser.add_argument("--write-manifest", type=Path)
    parser.add_argument("--verify-proof-bundle", type=Path)
    parser.add_argument("--assemble-proof-streams", type=Path)
    parser.add_argument("--output-proof-bundle", type=Path)
    parser.add_argument("--event")
    parser.add_argument("--run-id")
    parser.add_argument("--run-attempt")
    parser.add_argument("--run-url")
    parser.add_argument("--reviewed-head-sha")
    parser.add_argument("--checkout-sha")
    parser.add_argument("--event-sha")
    parser.add_argument("--backend-identity")
    parser.add_argument("--local-simulation", action="store_true")
    parser.add_argument("--allow-local-simulation", action="store_true")
    arguments = parser.parse_args()
    try:
        inventory = load_inventory()
        if arguments.selector:
            if any((
                arguments.events, arguments.write_manifest,
                arguments.verify_proof_bundle, arguments.assemble_proof_streams,
            )):
                parser.error("--selector cannot be combined with other action flags")
            if arguments.group is None:
                parser.error("--group is required with --selector")
            print(group_selector(inventory, arguments.group))
            return 0
        verify_inventory(arguments.repo_root, inventory)
        if arguments.write_manifest:
            if os.environ.get("GITHUB_ACTIONS") == "true":
                if arguments.local_simulation:
                    raise ValueError("local simulation cannot run in GitHub Actions")
            elif not arguments.local_simulation:
                raise ValueError("local manifest writer requires --local-simulation")
            manifest = build_manifest(
                inventory, arguments.event, arguments.run_id,
                arguments.run_attempt, arguments.run_url,
                arguments.reviewed_head_sha, arguments.checkout_sha,
                arguments.backend_identity, arguments.event_sha,
                arguments.repo_root, arguments.local_simulation,
            )
            arguments.write_manifest.write_text(
                json.dumps(manifest, sort_keys=True, indent=2) + "\n",
                encoding="utf-8",
            )
            return 0
        if arguments.verify_proof_bundle:
            verify_proof_bundle(
                arguments.verify_proof_bundle, inventory, arguments.repo_root,
                arguments.allow_local_simulation,
            )
            label = (
                "local simulated" if arguments.allow_local_simulation else "hosted"
            )
            print(f"scheduled PostgreSQL {label} proof bundle verified")
            return 0
        if arguments.assemble_proof_streams:
            if not arguments.output_proof_bundle:
                parser.error("--output-proof-bundle is required with --assemble-proof-streams")
            assemble_proof_bundle(
                arguments.assemble_proof_streams, arguments.output_proof_bundle,
                os.environ.get("GITHUB_RUN_ID", ""),
                int(os.environ.get("GITHUB_RUN_ATTEMPT", "0")),
            )
            return 0
        if arguments.events is None:
            print(f"scheduled PostgreSQL inventory: {len(inventory)} files verified")
            return 0
        if arguments.group is None:
            parser.error("--group is required with --events")
        expected = {
            name for row in inventory.values() if row["group"] == arguments.group
            for name in row["tests"]
        }
        return 0 if verify_events(arguments.events, PACKAGES[arguments.group], expected) else 1
    except (OSError, ValueError, re.error, json.JSONDecodeError) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
