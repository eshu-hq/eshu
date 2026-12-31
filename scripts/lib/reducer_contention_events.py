#!/usr/bin/env python3
"""Check source enrollment and Go JSON events for contention ledger proofs."""

import argparse
import json
from pathlib import Path
import re
import sys
from typing import TextIO

sys.path.insert(0, str(Path(__file__).resolve().parent))
import reducer_contention_shards as shards  # noqa: E402


INVENTORY = Path(__file__).with_name("reducer_contention_inventory.json")
PACKAGE = "github.com/eshu-hq/eshu/go/internal/storage/postgres"
WORKFLOW = Path(".github/workflows/postgres-and-concurrency.yml")
TEST_PATTERN = re.compile(r"^func (Test\w+)\(", re.MULTILINE)
# #11252: the storage/postgres suite outgrew one job's 45 minutes, so the gate
# is split across jobs; #11696 made it three and #11867 added a fourth shard
# when enrolling the uniform-hot drain proofs so every shard stays inside the
# 55% budget share under the 1.7x runner-speed spread. Every job is an owner
# job: each is parsed with the same fail-closed grammar and its steps join one
# name space (a step name may appear once).
OWNER_JOB_IDS = (
    "contention-gate",
    "contention-gate-storage-b",
    "contention-gate-storage-c",
    "contention-gate-storage-d",
)
OWNER_JOB = {
    job_id: re.compile(
        rf"(?ms)^  {re.escape(job_id)}:\n(?P<body>.*?)(?=^  [A-Za-z][\w-]*:\n|\Z)"
    )
    for job_id in OWNER_JOB_IDS
}
STEP_NAME = re.compile(r"(?m)^      - name: ([^\n]+)\n")
PROOF_STEPS = {
    "github.com/eshu-hq/eshu/go/internal/storage/postgres": (
        "Run reducer contention gate",
        "Run supply-chain and holder fan-out proofs",
        "Run storage contention shard 3 proofs",
        "Run storage contention shard 4 proofs",
    ),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector": ("Run projector queue contention proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer": ("Run reducer queue contention proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/wait": ("Run readiness wait ledger proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control": ("Run workflow control contention proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout": (
        "Run supply fan-out package proofs",
        "Run fan-out stress proof",
    ),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence": ("Run supply evidence package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/advisory": ("Run supply advisory package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents": ("Run shared intents package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store": ("Run status store package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation": ("Run generation retention package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners": ("Run supply winners package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion": ("Run ingestion package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness": ("Run liveness package proofs",),
    "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store": ("Run facts store package proofs",),
}
SUITE_SHARDS = {
    "github.com/eshu-hq/eshu/go/internal/storage/postgres": (0, 1, 2, 3),
}
MAX_STEP_TIMEOUT_SECONDS = 1400
CONTRACT_STEP = "Verify contention runner contract"
_PKG_RE = r"(\./internal/(?:storage/postgres/workflow/control|storage/postgres/intents|storage/postgres/liveness|storage/postgres/facts/store|storage/postgres/status/store|storage/postgres/retention/generation|storage/postgres/supply/winners|storage/postgres/supply/fanout|storage/postgres/supply/evidence|storage/postgres/supply/advisory|storage/postgres/readiness/wait|storage/postgres/queue/(?:projector|reducer)|storage/postgres/ingestion|storage/postgres|query)/)"
GO_CAPTURE = re.compile(
    rf"^go test {_PKG_RE} "
    r"-run '([^']+)' -json -race -count=1 -timeout ([0-9]+)s(?: -v)? "
    r'\| tee "(\$\{RUNNER_TEMP\}/contention-[\w-]+\.jsonl)"$'
)
DYNAMIC_SELECTOR = re.compile(
    r'^selector="\$\(python3 \.\./scripts/lib/reducer_contention_shards\.py '
    r"--selector --step '([^']+)'\)\"$"
)
DYNAMIC_GO_CAPTURE = re.compile(
    rf"^go test {_PKG_RE} "
    r'-run "\$\{selector\}" -json -race -count=1 -timeout ([0-9]+)s(?: -v)? '
    r'\| tee "(\$\{RUNNER_TEMP\}/contention-[\w-]+\.jsonl)"$'
)
CONTRACT_COMMANDS = (
    "python3 scripts/lib/reducer_contention_events.py",
    "python3 scripts/tests/test-reducer-contention-events.py",
    "python3 scripts/tests/test-reducer-contention-ledger-policy.py",
    "python3 scripts/tests/test-reducer-contention-shard-cases.py",
    "python3 scripts/tests/test-reducer-contention-split-cases.py",
    "bash scripts/verify/live-tests-ledger.sh",
)
ROOT_KEYS = frozenset({"name", "on", "concurrency", "permissions", "jobs"})
JOB_KEYS = frozenset({"if", "name", "runs-on", "timeout-minutes", "services", "steps"})
EXPECTED_OWNER_IF = (
    "    if: ${{ (github.event_name == 'schedule' && github.event.schedule == '45 2 * * *') "
    "|| (github.event_name == 'workflow_dispatch' && (inputs.task == 'all' || inputs.task == 'contention')) }}"
)
# #9066: every workflow that compiles Go carries this reviewed workflow-level
# env stanza (CGO_CFLAGS plus pinned CI image digests in consolidated
# postgres-and-concurrency.yml). None of these keys change job activation, so
# the owned-workflow grammar drops only reviewed keys before checking the rest.
# Any unexpected env key still fails closed.
REVIEWED_ENV_LINE = re.compile(
    r'^(?:  CGO_CFLAGS: "-O2 -g -std=gnu17"|'
    r'  ESHU_CI_IMAGES: "1"|'
    r'  (?:POSTGRES|NEO4J|ESHU_[A-Z0-9_]+)_IMAGE: ghcr\.io/eshu-hq/[^\s]+)$'
)
ENV_BLOCK = re.compile(r"(?m)^(?:#.*\n)*env:\n((?:  [^\n]*\n)+)(?:\n|(?=\S))")


def without_cgo_env(workflow: str) -> str:
    """Return the workflow without the reviewed CGO_CFLAGS/CI-image env stanza."""
    match = ENV_BLOCK.search(workflow)
    if match is None:
        return workflow
    lines = [line for line in match.group(1).splitlines() if line.strip() and not line.lstrip().startswith("#")]
    if not lines or not all(REVIEWED_ENV_LINE.fullmatch(line) for line in lines):
        return workflow
    return workflow[:match.start()] + workflow[match.end():]


def canonical_keys(text: str, indent: int, allowed: frozenset[str]) -> dict[str, str]:
    """Accept only literal mapping keys at one workflow indentation level.

    This is the owned workflow's restricted YAML grammar. An alternate YAML
    spelling or merge key could change activation without matching a text probe.
    """
    entries: dict[str, str] = {}
    for line in text.splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        depth = len(line) - len(line.lstrip(" "))
        if depth != indent:
            continue
        match = re.fullmatch(rf" {{{indent}}}([a-z][a-z-]*):(?: .*)?", line)
        if match is None or match.group(1) not in allowed or match.group(1) in entries:
            raise ValueError(f"non-fail-closed workflow key: {line}")
        entries[match.group(1)] = line
    return entries


def load_inventory(path: Path = INVENTORY) -> dict[str, dict[str, object]]:
    """Read the reviewed file and test enrollment."""
    value = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(value, dict) or not value:
        raise ValueError("contention inventory must be a nonempty mapping")
    return value


def workflow_steps(workflow: str) -> dict[str, str]:
    """Read both owner jobs and reject enclosing skip or failure suppression."""
    workflow = without_cgo_env(workflow)
    root = canonical_keys(workflow, 0, ROOT_KEYS)
    if set(root) != ROOT_KEYS or root["jobs"] != "jobs:":
        raise ValueError("inactive contention owner job: noncanonical root")
    job_ids = [
        line for line in workflow.split("\njobs:\n", 1)[1].splitlines()
        if line.startswith("  ") and not line.startswith("   ")
        and line.strip() and not line.lstrip().startswith("#")
    ]
    owner_lines = [f"  {job_id}:" for job_id in OWNER_JOB_IDS]
    found_owners = [line for line in job_ids if line in owner_lines]
    if found_owners != owner_lines:
        raise ValueError("inactive contention owner job: noncanonical jobs")
    if len(re.findall(r"(?m)^jobs:$", workflow)) != 1:
        raise ValueError("inactive contention owner job: missing job")
    steps: dict[str, str] = {}
    for job_id in OWNER_JOB_IDS:
        jobs = list(OWNER_JOB[job_id].finditer(workflow))
        if len(jobs) != 1:
            raise ValueError("inactive contention owner job: missing job")
        body = jobs[0].group("body")
        job_keys = canonical_keys(body, 4, JOB_KEYS)
        required_job_keys = JOB_KEYS - {"if"}
        if (not required_job_keys.issubset(set(job_keys))
                or ("if" in job_keys and job_keys["if"] != EXPECTED_OWNER_IF)
                or job_keys["services"] != "    services:"
                or job_keys["steps"] != "    steps:"):
            raise ValueError("inactive or non-fail-closed contention owner job")
        step_list = body.split("    steps:\n", 1)[1]
        for line in step_list.splitlines():
            if (line.startswith("      ") and not line.startswith("       ")
                    and line.strip() and not line.lstrip().startswith("#")
                    and STEP_NAME.fullmatch(line + "\n") is None):
                raise ValueError(f"non-fail-closed contention step header: {line}")
        matches = list(STEP_NAME.finditer(body))
        for index, match in enumerate(matches):
            name = match.group(1)
            if name in steps:
                raise ValueError(f"duplicate contention step: {name}")
            end = matches[index + 1].start() if index + 1 < len(matches) else len(body)
            steps[name] = body[match.start():end]
    return steps


def active_commands(steps: dict[str, str], name: str) -> list[str]:
    """Require an unconditional, failing Actions step with literal shell commands."""
    step = steps.get(name, "")
    allowed = frozenset({"run"}) if name == CONTRACT_STEP else frozenset(
        {"working-directory", "env", "run"}
    )
    keys = canonical_keys(step, 8, allowed)
    if set(keys) != allowed or ("env" in keys and keys["env"] != "        env:"):
        raise ValueError(f"non-fail-closed contention step properties: {name}")
    if "working-directory" in keys and keys["working-directory"] != "        working-directory: go":
        raise ValueError(f"non-fail-closed contention step directory: {name}")
    if re.search(r"(?m)^        if:", step):
        raise ValueError(f"inactive contention step: {name}")
    if re.search(r"(?m)^        (?:continue-on-error|shell):", step):
        raise ValueError(f"non-fail-closed contention step: {name}")
    run = re.search(r"(?m)^        run: \|\n", step)
    if run is None:
        raise ValueError(f"non-fail-closed contention step body: {name}")
    before_run = step[:run.start()]
    for line in before_run.splitlines():
        if (line.startswith("          ") and not line.startswith("           ")
                and line.strip() and not line.lstrip().startswith("#")
                and re.fullmatch(r"          ESHU_[A-Z0-9_]+: .+", line) is None):
            raise ValueError(f"non-fail-closed contention step environment: {name}")
    lines = step[run.end():].rstrip("\n").splitlines()
    if not lines or any(not line.startswith("          ") for line in lines):
        raise ValueError(f"non-fail-closed contention step body: {name}")
    return [line[10:] for line in lines]


def _parse_proof_commands(
    commands: list[str], name: str, package: str,
    inventory: dict[str, dict[str, object]], shard_data: dict | None = None,
) -> tuple[str, int]:
    """Validate one proof step's commands and return (selector_regex, timeout_s)."""
    if len(commands) == 4 and commands[0] == "set -o pipefail":
        sel_match = DYNAMIC_SELECTOR.fullmatch(commands[1])
        capture = DYNAMIC_GO_CAPTURE.fullmatch(commands[2])
        if sel_match is None or capture is None or sel_match.group(1) != name:
            raise ValueError(f"non-fail-closed Go event capture for {package}")
        relative_package, timeout, events = capture.groups()
        expression = shards.step_selector(name, inventory=inventory, data=shard_data)
        expected_verifier = (
            "python3 ../scripts/lib/reducer_contention_events.py "
            f'--events "{events}" --package {package} --select "${{selector}}"'
        )
        actual_verifier = commands[3]
    elif len(commands) == 3 and commands[0] == "set -o pipefail":
        capture = GO_CAPTURE.fullmatch(commands[1])
        if capture is None:
            raise ValueError(f"non-fail-closed Go event capture for {package}")
        relative_package, expression, timeout, events = capture.groups()
        expected_verifier = (
            "python3 ../scripts/lib/reducer_contention_events.py "
            f'--events "{events}" --package {package} '
            f"--select '{expression}'"
        )
        actual_verifier = commands[2]
    else:
        raise ValueError(f"non-fail-closed Go event capture for {package}")
    if int(timeout) > MAX_STEP_TIMEOUT_SECONDS:
        raise ValueError(
            f"step timeout {timeout}s exceeds the {MAX_STEP_TIMEOUT_SECONDS}s "
            f"bound for {package}"
        )
    selected_package = "github.com/eshu-hq/eshu/go/" + relative_package[2:].rstrip("/")
    if selected_package != package:
        raise ValueError(f"no workflow selector for {package}")
    if actual_verifier != expected_verifier:
        raise ValueError(f"missing event verifier for {package}")
    return expression, int(timeout)


def verify_inventory(
    root: Path, inventory: dict[str, dict[str, object]], shard_data: dict | None = None
) -> None:
    """Reject source or workflow drift from the reviewed enrollment."""
    workflow = (root / WORKFLOW).read_text(encoding="utf-8")
    steps = workflow_steps(workflow)
    if tuple(active_commands(steps, CONTRACT_STEP)) != CONTRACT_COMMANDS:
        raise ValueError("non-fail-closed contention runner contract")
    selectors: dict[str, list[re.Pattern[str]]] = {}
    for package, names in PROOF_STEPS.items():
        owned: list[re.Pattern[str]] = []
        for name in names:
            commands = active_commands(steps, name)
            expression, _ = _parse_proof_commands(commands, name, package, inventory, shard_data)
            owned.append(re.compile(expression))
        selectors[package] = owned
    suite = SUITE_SHARDS.get("github.com/eshu-hq/eshu/go/internal/storage/postgres")
    if suite is not None:
        # #11252, #11696: the shards of the storage/postgres suite partition one
        # filter. A proof selected by two shards would run twice on two runners
        # and inflate both budgets, so no two shards may overlap. Only the tests
        # in the contention inventory are checked, not every test function in the
        # package; the ledger policy keeps new live proofs in the inventory.
        owners = selectors["github.com/eshu-hq/eshu/go/internal/storage/postgres"]
        both = sorted(
            name
            for row in inventory.values()
            if row["package"] == "github.com/eshu-hq/eshu/go/internal/storage/postgres"
            for name in row["tests"]
            if sum(1 for index in suite if owners[index].search(name)) > 1
        )
        if both:
            raise ValueError(f"selected by more than one shard of the storage suite: {both}")
    for relative, row in inventory.items():
        package = row["package"]
        tests = row["tests"]
        if (
            not isinstance(package, str)
            or not isinstance(tests, list)
            or not tests
            or not all(isinstance(name, str) and name.startswith("Test") for name in tests)
            or len(set(tests)) != len(tests)
        ):
            raise ValueError(f"invalid inventory row: {relative}")
        expected_package = "github.com/eshu-hq/eshu/" + relative.rsplit("/", 1)[0]
        if package != expected_package:
            raise ValueError(f"wrong inventory package for {relative}: {package}")
        source = (root / relative).read_text(encoding="utf-8")
        actual = sorted(TEST_PATTERN.findall(source))
        if actual != tests or len(actual) != len(set(actual)):
            raise ValueError(f"source Test inventory changed: {relative}: {actual} != {tests}")
        if package not in selectors:
            raise ValueError(f"no workflow selector for {package}")
        missing = [
            name
            for name in tests
            if not any(selector.search(name) for selector in selectors[package])
        ]
        if missing:
            raise ValueError(f"unselected tests in {relative}: {missing}")


def verify_shards(
    root: Path, inventory: dict[str, dict[str, object]], data: dict | None = None
) -> None:
    """Require workflow shard filters, timeouts, required envs, and extra patterns to match."""
    data = data if data is not None else shards.load_shards()
    steps = workflow_steps((root / WORKFLOW).read_text(encoding="utf-8"))
    shards.verify_root_shard_envs(steps, data)
    shards.verify_step_extra_patterns(root)
    timeout = data["timeout_seconds"]
    if not isinstance(timeout, int) or timeout > MAX_STEP_TIMEOUT_SECONDS:
        raise ValueError(f"shard timeout {timeout} exceeds the {MAX_STEP_TIMEOUT_SECONDS}s bound")
    if len(data["shards"]) != len(SUITE_SHARDS[PACKAGE]):
        raise ValueError("shard file and SUITE_SHARDS disagree on the shard count")
    root_pg_dir = root / "go/internal/storage/postgres"
    root_pg_tests: set[str] | None = None
    if root_pg_dir.is_dir():
        root_pg_tests = {
            name
            for path in root_pg_dir.glob("*_test.go")
            for name in TEST_PATTERN.findall(path.read_text(encoding="utf-8"))
        }
    seen: set[str] = set()
    for shard, index in zip(data["shards"], SUITE_SHARDS[PACKAGE]):
        if shard["step"] != PROOF_STEPS[PACKAGE][index]:
            raise ValueError(f"shard step {shard['step']} is not the enrolled step")
        patterns = [alt["pattern"] for alt in shard["alternatives"]]
        if seen & set(patterns):
            raise ValueError(f"alternative in two shards: {sorted(seen & set(patterns))}")
        seen.update(patterns)
        if root_pg_tests is not None:
            stale = [
                pat for pat in patterns
                if not any(re.search("^(?:" + pat + ")", t) for t in root_pg_tests)
            ]
            if stale:
                raise ValueError(f"stale shard alternative(s) match no root storage/postgres Go test: {stale}")
        used = shards.shard_seconds(shard)
        limit = data["budget_fraction"] * timeout
        if used > limit:
            raise ValueError(
                f"{shard['step']}: {used} s exceeds the budget {limit:.1f} s "
                f"({data['budget_fraction']} of {timeout} s); run "
                "python3 scripts/lib/reducer_contention_shards.py --rebalance --write"
            )
        expression, workflow_timeout = shards_command(steps, shard["step"], inventory, data)
        if expression != shards.render_filter(patterns) or workflow_timeout != timeout:
            raise ValueError(
                f"{shard['step']}: workflow filter or -timeout drifts from the shard "
                "file; run python3 scripts/lib/reducer_contention_shards.py --write"
            )
        rx = re.compile(expression)
        if not any(
            rx.search(t)
            for row in inventory.values()
            if row["package"] == PACKAGE
            for t in row["tests"]
        ):
            raise ValueError(f"{shard['step']}: selects zero enrolled inventory tests")


def shards_command(
    steps: dict[str, str], name: str,
    inventory: dict[str, dict[str, object]], data: dict,
) -> tuple[str, int]:
    """Return (expression, timeout_seconds) of one shard step."""
    commands = active_commands(steps, name)
    return _parse_proof_commands(commands, name, PACKAGE, inventory, data)


def verify_events(
    path: Path, package: str, expected: set[str], output: TextIO
) -> bool:
    """Require one run and pass for every enrolled test and the real package."""
    runs = {name: 0 for name in expected}
    terminals: dict[str, list[str]] = {name: [] for name in expected}
    package_terminals: list[str] = []
    errors: list[str] = []
    try:
        with path.open(encoding="utf-8") as stream:
            for number, line in enumerate(stream, 1):
                try:
                    event = json.loads(line)
                except json.JSONDecodeError as error:
                    errors.append(f"malformed JSON at line {number}: {error}")
                    break
                if not isinstance(event, dict):
                    errors.append(f"non-object JSON at line {number}")
                    break
                action = event.get("Action")
                name = event.get("Test")
                if event.get("Package") != package:
                    errors.append(f"wrong package at line {number}: {event.get('Package')}")
                    continue
                if action == "fail":
                    errors.append(f"failed event at line {number}: {name or package}")
                if name is None:
                    if action in {"pass", "fail", "skip"}:
                        package_terminals.append(action)
                    continue
                if not isinstance(name, str):
                    errors.append(f"invalid test name at line {number}")
                    continue
                parent = name.split("/", 1)[0]
                if parent not in expected:
                    continue
                if action == "skip":
                    errors.append(f"skipped enrolled test or subtest: {name}")
                if name != parent:
                    continue
                if action == "run":
                    runs[parent] += 1
                elif action in {"pass", "fail", "skip"}:
                    terminals[parent].append(action)
    except OSError as error:
        errors.append(f"cannot read event stream: {error}")
    for name in sorted(expected):
        if runs[name] != 1 or terminals[name] != ["pass"]:
            errors.append(
                f"{name}: run={runs[name]}, terminal={terminals[name]}; expected one pass"
            )
    if package_terminals != ["pass"]:
        errors.append(f"package terminal={package_terminals}; expected one pass")
    for error in errors:
        print(error, file=output)
    if not errors:
        print(f"contention events: {package}: {len(expected)} proofs PASS", file=output)
    return not errors


def main() -> int:
    """Verify the source inventory or a package's captured Go test events."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo-root", type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument("--events", type=Path)
    parser.add_argument("--package")
    parser.add_argument("--select")
    args = parser.parse_args()
    try:
        inventory = load_inventory()
        verify_inventory(args.repo_root, inventory)
        verify_shards(args.repo_root, inventory)
        if args.events is None:
            print(f"contention inventory: {len(inventory)} files verified")
            return 0
        if not args.package:
            parser.error("--package is required with --events")
        if not args.select:
            parser.error("--select is required with --events")
        selector = re.compile(args.select)
        expected = {
            name
            for row in inventory.values()
            if row["package"] == args.package
            for name in row["tests"]
            if selector.search(name)
        }
        if not expected:
            raise ValueError(f"no enrolled tests for {args.package}")
        return 0 if verify_events(args.events, args.package, expected, sys.stderr) else 1
    except (OSError, ValueError, re.error) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
