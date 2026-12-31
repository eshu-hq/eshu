"""Check active replay workflow and registry routes."""

from __future__ import annotations

from fnmatch import fnmatchcase
from pathlib import Path
import re

from replay_tier_routes_templates import (
    REGISTRY_GATE_CONTROL_LINES,
    WORKFLOW_CONTROL_LINES,
)


ROUTED_PATHS = (
    "scripts/lib/replay_tier_enrollment.py",
    "scripts/lib/replay_tier_routes.py",
    "scripts/lib/replay_tier_routes_templates.py",
    "scripts/lib/replay_tier_inventory.json",
    "scripts/tests/test-replay-tier-enrollment.py",
    "scripts/tests/test-replay-tier-source-integrity.py",
    "scripts/tests/test-replay-tier-ledger-policy.py",
    "scripts/lib/verify-live-tests-ledger.py",
    "specs/live-tests.v1.yaml",
    "specs/ci/live-tests.d/**",
    "specs/ci/gates.d/gates-15.yaml",
    "specs/ci/gates.d/gates-09.yaml",
    ".github/workflows/live-backend-tests.yml",
    ".github/workflows/golden-corpus-gate.yml",
)

INDEPENDENT_SUBJECTS = (
    "scripts/verify-replay-tier.sh",
    "scripts/lib/replay_tier_enrollment.py",
    "scripts/lib/replay_tier_routes.py",
    "scripts/lib/replay_tier_inventory.json",
    "scripts/tests/test-replay-tier-source-integrity.py",
)


# The replay-tier job runs the plan-selected `if` and the gate row is ci-heavy
# and blocking on Neo4j (#10223). The owner order (2026-11-05, #7331) that
# switched the NornicDB legs off no longer covers this job.
# The reviewed workflow and gate use a literal YAML subset. Compare every active
# control line, then validate the one variable paths/triggers sequence separately.


# A fixed reviewed selector keeps the ci/live-tests.d/ branch open for every
# current and future fragment, not merely the fragment used in one fixture.
PREPR_SELECTOR = (
    r"^(go/cmd/(ingester|projector)/"
    r"|go/internal/(replay|reducer|storage/cypher"
    r"|projector|graph|runtime)/"
    r"|go/tools/internal/replay/"
    r"|testdata/cassettes/(replayoffline|replaydelta)/"
    r"|scripts/(verify-replay-tier|tests/test-verify-replay-tier)\.sh"
    r"|scripts/dev/pre-pr\.sh|scripts/ci/install-apt-packages\.sh"
    r"|\.github/workflows/(replay|live-backend-tests|golden-corpus-gate)\.yml"
    r"|scripts/lib/(replay_tier_|verify-live-tests-ledger\.py)"
    r"|scripts/tests/test-replay-tier-.*\.py"
    r"|specs/(live-tests\.v1\.yaml|ci/live-tests\.d/)"
    r"|specs/ci/gates\.d/gates-(09|15)\.yaml)"
)


def _control_lines_without_sequence(lines: list[tuple[int, str]],
                                    key: str, indent: int,
                                    label: str) -> list[str]:
    """Keep every active control line outside one validated literal sequence."""
    indexes = [index for index, (depth, content) in enumerate(lines)
               if depth == indent and content == key + ":"]
    if len(indexes) != 1:
        raise ValueError(f"{label} needs one literal {key} sequence")
    start = indexes[0] + 1
    end = next((index for index in range(start, len(lines))
                if lines[index][0] <= indent), len(lines))
    return [" " * depth + content for index, (depth, content) in enumerate(lines)
            if not start <= index < end]


def _filter_sequence(lines: list[tuple[int, str]], key: str) -> list[tuple[int, str]]:
    """Return one dorny filter's entry lines from the changes job."""
    starts = [index for index, line in enumerate(lines) if line == (12, key + ":")]
    if len(starts) != 1:
        raise ValueError(f"workflow needs one literal {key} filter sequence")
    start = starts[0] + 1
    end = next((index for index in range(start, len(lines))
                if lines[index][0] <= 12), len(lines))
    return lines[start:end]


def verify_workflow_liveness(workflow: str) -> set[str]:
    """Require the callable replay job to execute every reviewed proof step.

    Consolidated in replay.yml (#13612): the former verify-replay-tier push
    paths are the changes job's dorny `tier` filter; the coverage lane's
    filter sequence is likewise excluded from the control lines and
    validated by its own gate contract.
    """
    lines = _active_lines(workflow, "workflow")
    _reject_quoted_workflow_keys(lines)
    excluded: set[int] = set()
    tier_entries: list[tuple[int, str]] = []
    for key in ("coverage", "tier"):
        starts = [index for index, line in enumerate(lines) if line == (12, key + ":")]
        entries = _filter_sequence(lines, key)
        excluded.update(range(starts[0] + 1, starts[0] + 1 + len(entries)))
        if key == "tier":
            tier_entries = entries
    controls = [" " * depth + content
                for index, (depth, content) in enumerate(lines)
                if index not in excluded]
    if controls != WORKFLOW_CONTROL_LINES:
        raise ValueError("workflow has unsupported active YAML controls")
    return _paths(tier_entries, 14, "'", "workflow tier filter paths")


def _active_lines(source: str, label: str) -> list[tuple[int, str]]:
    """Keep active YAML lines and reject ambiguous tab indentation."""
    active = []
    for line in source.splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        prefix = line[:len(line) - len(line.lstrip())]
        if any(character != " " for character in prefix):
            raise ValueError(f"{label} uses unsupported indentation")
        active.append((len(prefix), line.strip()))
    return active


def _reject_quoted_workflow_keys(lines: list[tuple[int, str]]) -> None:
    """Reject quoted mapping keys outside the reviewed workflow subset."""
    for _, content in lines:
        if re.match(r"^(['\"])[^'\"]+\1\s*:", content):
            raise ValueError("workflow uses unsupported quoted mapping key")


def _only_block(lines: list[tuple[int, str]], key: str, indent: int,
                label: str) -> list[tuple[int, str]]:
    """Return the one block for an active mapping key at its exact depth."""
    matches = [index for index, (depth, content) in enumerate(lines)
               if depth == indent
               and content.split(":", 1)[0].strip("\"'") == key]
    if len(matches) != 1 or lines[matches[0]][1] != key + ":":
        raise ValueError(f"{label} needs one active {key} mapping")
    start = matches[0] + 1
    end = next((index for index in range(start, len(lines))
                if lines[index][0] <= indent), len(lines))
    return lines[start:end]


def _paths(lines: list[tuple[int, str]], indent: int, quote: str,
           label: str) -> set[str]:
    """Read only literal paths in the selected YAML sequence."""
    paths = set()
    pattern = re.compile(r"- " + re.escape(quote) + r"([^" + re.escape(quote)
                         + r"]+)" + re.escape(quote))
    for depth, content in lines:
        match = pattern.fullmatch(content)
        if depth != indent or match is None or match.group(1) in paths:
            raise ValueError(f"{label} has an ambiguous path sequence")
        paths.add(match.group(1))
    if not paths:
        raise ValueError(f"{label} has no active paths")
    return paths


def _fragment_path_entries(fragment: str, filename: str) -> tuple[set[str], set[str]]:
    """Split one frozen fragment paths sequence into positives and narrowings.

    Narrowings (dorny `!` entries) are permitted only in
    live-backend-tests.yml, whose enrollment demands source-subset coverage
    rather than exact trigger equality: the positives still prove every
    replay source starts the workflow. replay.yml keeps the
    strict positive-only shape its equality contract requires.
    """
    lines = _active_lines(fragment, "workflow fragment")
    _reject_quoted_workflow_keys(lines)
    starts = [index for index, line in enumerate(lines) if line == (2, "paths:")]
    ends = [index for index, line in enumerate(lines) if line == (2, "jobs:")]
    if len(starts) != 1 or len(ends) != 1 or ends[0] <= starts[0]:
        raise ValueError("workflow fragment needs one paths sequence before jobs")
    paths = lines[starts[0] + 1:ends[0]]
    positives: set[str] = set()
    narrowed: set[str] = set()
    for depth, content in paths:
        match = re.fullmatch(r"- ([A-Za-z0-9_./*?-]+)", content)
        carveout = re.fullmatch(r"- '!([A-Za-z0-9_./*?-]+)'", content)
        # A leading `*` is a YAML alias, so the live fragment quotes its
        # repo-wide Go positive (#12585). Only that one reviewed literal
        # loads as a quoted positive; any other quoted entry is ambiguous.
        quoted = re.fullmatch(r"- '(\*\*/\*\.go)'", content)
        if (carveout is not None or quoted is not None) and filename != "live-backend-tests.yml":
            carveout = quoted = None
        if quoted is not None:
            match = quoted
        if carveout is not None:
            entry, target = carveout.group(1), narrowed
        elif match is not None:
            entry, target = match.group(1), positives
        else:
            raise ValueError("workflow fragment has an ambiguous path sequence")
        if depth != 2 or entry in positives or entry in narrowed:
            raise ValueError("workflow fragment has an ambiguous path sequence")
        target.add(entry)
    if not positives:
        raise ValueError("workflow fragment has no active paths")
    return positives, narrowed


def workflow_paths(fragment: str, filename: str) -> set[str]:
    """Read frozen synchronize paths from one validated callable fragment."""
    lines = _active_lines(fragment, "workflow fragment")
    _reject_quoted_workflow_keys(lines)
    starts = [index for index, line in enumerate(lines) if line == (2, "paths:")]
    ends = [index for index, line in enumerate(lines) if line == (2, "jobs:")]
    if len(starts) != 1 or len(ends) != 1 or ends[0] <= starts[0]:
        raise ValueError("workflow fragment needs one paths sequence before jobs")
    controls = [" " * depth + content for index, (depth, content) in enumerate(lines)
                if not starts[0] < index < ends[0]]
    name = ("Replay" if filename == "replay.yml"
            else "Live Backend Tests")
    jobs = (["changes", "coverage-gate", "replay-tier"] if filename == "replay.yml"
            else ["live-backend", "live-backend-shards", "static-mirror"])
    expected = ["schema_version: 1", "workflows:", f"- file: {filename}",
                f"  name: {name}", "  synchronize: true", "  branches:",
                "  - main", "  paths:", "  jobs:",
                *(f"  - {job}" for job in jobs), "  job_names:"]
    if filename == "replay.yml":
        expected.extend(("    changes: Detect replay changes",
                         "    coverage-gate: coverage-gate (blocking)",
                         "    replay-tier: Offline replay tier vs real Neo4j"))
    else:
        expected.extend(("    live-backend: live-backend (nornicdb and neo4j)",
                         "    live-backend-shards: live-backend shard (${{ matrix.shard }}/4)",
                         "    static-mirror: static-mirror (ledger and runner probes)"))
    if controls != expected:
        raise ValueError("workflow fragment has unsupported active YAML controls")
    selected, _ = _fragment_path_entries(fragment, filename)
    return selected


def workflow_negations(fragment: str, filename: str) -> set[str]:
    """Return the reviewed scheduling narrowings excluded from enrollment."""
    _, narrowed = _fragment_path_entries(fragment, filename)
    return narrowed


def _reject_shadowed_carveout(narrowed: set[str], required: set[str]) -> None:
    """Reject narrowings beyond the reviewed docs carve-out.

    Only the `!**/*.md` scheduling narrowing is reviewed: prose never feeds
    replay sources. A future narrowing needs its own review, and a replay
    source that ever ends in `.md` must fail loudly instead of being
    silently shadowed by the carve-out.
    """
    if narrowed - {"**/*.md"}:
        raise ValueError("independent workflow narrows replay sources "
                         "beyond the reviewed docs carve-out")
    if any(source.endswith(".md") for source in required):
        raise ValueError("independent workflow docs carve-out "
                         "shadows a replay source")


def replay_gate_triggers(registry: str) -> set[str]:
    """Read effective replay-tier triggers in the supported registry shape."""
    lines = _active_lines(registry, "registry")
    if [content for depth, content in lines if depth == 0] != [
        "version: v1", "gates:"
    ]:
        raise ValueError("registry has unsupported root controls")
    gates = _only_block(lines, "gates", 0, "registry")
    if any(depth == 2 and re.fullmatch(
        r"- id: [a-z][a-z0-9-]*(?: #.*)?", content
    ) is None for depth, content in gates):
        raise ValueError("registry has unsupported gate entries")
    matches = [index for index, (depth, content) in enumerate(gates)
               if depth == 2 and content.startswith("- id:")
               and content.partition(":")[2].split(" #", 1)[0]
               .strip().strip("\"'") == "replay-tier"]
    if len(matches) != 1:
        raise ValueError("registry needs one replay-tier gate")
    start = matches[0] + 1
    end = next((index for index in range(start, len(gates))
                if gates[index][0] <= 2), len(gates))
    gate = gates[start:end]
    if any(content.startswith("<<:") for _, content in gate):
        raise ValueError("registry replay-tier uses unsupported YAML merge")
    triggers = _only_block(gate, "triggers", 4, "registry")
    paths = _paths(triggers, 6, '"', "registry replay-tier.triggers")
    controls = _control_lines_without_sequence(
        [gates[matches[0]], *gate], "triggers", 4, "registry"
    )
    if controls != REGISTRY_GATE_CONTROL_LINES:
        raise ValueError("registry replay-tier has unsupported active YAML controls")
    return paths


def _prepr_selector(prepr: str) -> re.Pattern[str]:
    """Extract the one active replay command's literal path regex."""
    lines = prepr.splitlines()
    starts = [index for index, line in enumerate(lines)
              if re.fullmatch(r"[ \t]*run_or_defer replay-tier \\", line)]
    if len(starts) != 1 or starts[0] + 3 >= len(lines):
        raise ValueError("pre-pr needs one active replay-tier command")
    index = starts[0]
    functions = [position for position, line in enumerate(lines)
                 if line == "step_live() {"]
    calls = [position for position, line in enumerate(lines)
             if line == 'run_step "path-triggered live lane" step_live']
    if len(functions) != 1 or len(calls) != 1:
        raise ValueError("pre-pr no longer invokes its live lane")
    end = next((position for position in range(functions[0] + 1, len(lines))
                if lines[position] == "}"), -1)
    if not functions[0] < index < end < calls[0]:
        raise ValueError("pre-pr replay command is outside the live lane")
    selector = re.fullmatch(r"[ \t]*'([^']+)' \\", lines[index + 1])
    if (selector is None
            or re.fullmatch(r"[ \t]*'docker info' \\", lines[index + 2]) is None
            or re.fullmatch(r'[ \t]*bash "\$\{repo_root\}/scripts/verify-replay-tier\.sh" \|\| rc=1',
                            lines[index + 3]) is None):
        raise ValueError("pre-pr replay-tier command has unsupported arguments")
    if selector.group(1) != PREPR_SELECTOR:
        raise ValueError("pre-pr replay-tier selector differs from reviewed coverage")
    try:
        return re.compile(selector.group(1))
    except re.error as error:
        raise ValueError("pre-pr replay-tier selector is invalid") from error


def _require_caller(root: Path, filename: str) -> None:
    """Require the trusted planner to route the callable workflow on PRs."""
    stem = filename.removesuffix(".yml")
    lines = _active_lines((root / ".github/workflows/test.yml").read_text(), "caller")
    callers = [content for depth, content in lines
               if depth == 2 and content.startswith(f"call-{stem}:")]
    if len(callers) != 1:
        raise ValueError(f"workflow caller missing or duplicated: {filename}")
    template = (
        'call-STEM: {needs: [pr-plan], if: "${{ github.event_name == \'pull_request\' && needs.pr-p'
        "lan.result == 'success' && needs.pr-plan.outputs.mode != 'reuse' && contains(fromJSON(ne"
        'eds.pr-plan.outputs.workflows || \'[]\'), \'FILE\') }}", uses: ./.github/workflows/FILE, per'
        'missions: {contents: read}, with: {plan_jobs: "${{ toJSON(fromJSON(needs.pr-plan.outputs'
        '.jobs)[\'FILE\']) }}", plan_gates: "${{ needs.pr-plan.outputs.gates }}", plan_mode: "${{ n'
        'eeds.pr-plan.outputs.mode }}"}}'
    )
    expected = template.replace("STEM", stem).replace("FILE", filename)
    if callers[0] != expected:
        raise ValueError(f"workflow caller does not route validated plan: {filename}")



def verify_independent_static_mirror(root: Path) -> None:
    """Require replay source edits to select an active independent ledger read."""
    workflow = (root / ".github/workflows/live-backend-tests.yml").read_text()
    lines = _active_lines(workflow, "independent workflow")
    _reject_quoted_workflow_keys(lines)
    events = _only_block(lines, "on", 0, "independent workflow")
    _only_block(events, "workflow_call", 2, "independent workflow")
    if any(depth == 2 and content.startswith("pull_request:") for depth, content in events):
        raise ValueError("independent workflow still has direct PR scheduling")
    fragment = (root / "specs/ci/pr-workflows.d/live-backend-tests.yml").read_text()
    paths = workflow_paths(fragment, "live-backend-tests.yml")
    _require_caller(root, "live-backend-tests.yml")
    required = set(INDEPENDENT_SUBJECTS) | {
        ".github/workflows/live-backend-tests.yml", "specs/ci/gates.d/gates-09.yaml"
    }
    if not required <= paths:
        raise ValueError("independent workflow does not select replay proof sources")
    _reject_shadowed_carveout(
        workflow_negations(fragment, "live-backend-tests.yml"), required)

    jobs = _only_block(lines, "jobs", 0, "independent workflow")
    job = _only_block(jobs, "static-mirror", 2, "independent workflow")
    job_keys = [content.split(":", 1)[0] for depth, content in job if depth == 4]
    if job_keys != ["if", "name", "runs-on", "timeout-minutes", "steps"]:
        raise ValueError("independent workflow static mirror is disabled or changed")
    if (4, "if: ${{ github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'static-mirror') }}") not in job or (
            4, "name: static-mirror (ledger and runner probes)") not in job:
        raise ValueError("independent workflow static mirror is not selected")
    steps = _only_block(job, "steps", 4, "independent workflow")
    starts = [index for index, line in enumerate(steps)
              if line == (6, "- name: Validate the live-test ledger")]
    if len(starts) != 1:
        raise ValueError("independent workflow ledger step is missing")
    end = next((index for index in range(starts[0] + 1, len(steps))
                if steps[index][0] <= 6), len(steps))
    if steps[starts[0]:end] != [
        (6, "- name: Validate the live-test ledger"),
        (8, "run: bash scripts/verify-live-tests-ledger.sh"),
    ]:
        raise ValueError("independent workflow ledger step is inactive")

    registry = (root / "specs/ci/gates.d/gates-09.yaml").read_text()
    registry_lines = _active_lines(registry, "independent registry")
    if [content for depth, content in registry_lines if depth == 0] != [
        "version: v1", "gates:"
    ]:
        raise ValueError("independent registry has unsupported root controls")
    gates = _only_block(registry_lines, "gates", 0, "independent registry")
    starts = [index for index, line in enumerate(gates)
              if line == (2, "- id: live-backend-static-mirror")]
    if len(starts) != 1:
        raise ValueError("independent registry static mirror is missing")
    end = next((index for index in range(starts[0] + 1, len(gates))
                if gates[index][0] <= 2), len(gates))
    gate = gates[starts[0]:end]
    keys = [content.split(":", 1)[0] for depth, content in gate if depth == 4]
    if keys != ["name", "category", "layer", "purpose", "tier", "blocking",
                "triggers", "local", "ci", "requirements", "ci_only_reason"]:
        raise ValueError("independent registry static mirror controls changed")
    if (4, "tier: pre-pr") not in gate or (4, "blocking: true") not in gate:
        raise ValueError("independent registry static mirror is not blocking")
    triggers = _paths(_only_block(gate, "triggers", 4, "independent registry"),
                      6, '"', "independent registry triggers")
    if not required <= triggers:
        raise ValueError("independent registry does not select replay proof sources")
    local = _only_block(gate, "local", 4, "independent registry")
    if [content for depth, content in local if depth == 6 and content.startswith("command:")] != [
        'command: "bash scripts/verify-live-tests-ledger.sh"'
    ]:
        raise ValueError("independent registry does not run the ledger")
    ci = _only_block(gate, "ci", 4, "independent registry")
    if ci != [(6, "workflow: live-backend-tests.yml"),
              (6, 'job: "static-mirror (ledger and runner probes)"')]:
        raise ValueError("independent registry does not own the static mirror job")


def verify_routes(root: Path) -> None:
    """Require metadata-only PRs to select the existing blocking replay job."""
    verify_independent_static_mirror(root)
    workflow = (root / ".github/workflows/replay.yml").read_text()
    push_triggers = verify_workflow_liveness(workflow)
    registry = (root / "specs/ci/gates.d/gates-15.yaml").read_text()
    prepr = (root / "scripts/dev/pre-pr.sh").read_text()
    fragment = (root / "specs/ci/pr-workflows.d/replay.yml").read_text()
    workflow_triggers = workflow_paths(fragment, "replay.yml")
    _require_caller(root, "replay.yml")
    registry_triggers = replay_gate_triggers(registry)
    selector = _prepr_selector(prepr)
    # The consolidated fragment also enrolls the coverage lane, so the tier
    # equality is registry == tier filter, with both inside the fragment.
    if push_triggers != registry_triggers or not registry_triggers <= workflow_triggers:
        raise ValueError("replay registry and workflow trigger sets differ")
    for path in ROUTED_PATHS:
        if not any(fnmatchcase(path, trigger) for trigger in workflow_triggers):
            raise ValueError(f"workflow lacks replay metadata trigger: {path}")
        if path == "specs/ci/live-tests.d/**":
            fragments = list((root / "specs/ci/live-tests.d").glob("**/*.yaml"))
            if not fragments:
                raise ValueError("pre-pr has no live-test fragments to check")
            samples = {item.relative_to(root).as_posix() for item in fragments}
            samples.update(("specs/ci/live-tests.d/live-tests-99.yaml",
                            "specs/ci/live-tests.d/future/live-tests-99.yaml"))
        else:
            samples = {path}
        for sample in samples:
            if selector.match(sample) is None:
                raise ValueError(f"pre-pr lacks replay metadata trigger: {sample}")
