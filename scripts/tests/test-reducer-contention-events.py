"""Contract tests for the reducer contention Go event verifier."""

import importlib.util
import io
import json
from pathlib import Path
import shutil
import sys
import tempfile
import unittest


LIB = Path(__file__).parents[1] / "lib" / "reducer_contention_events.py"


def load(path: Path, register: bool = False):
    """Load one lib module by path; register it so the validator imports it."""
    spec = importlib.util.spec_from_file_location(path.stem, path)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    if register:
        sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


MODULE = load(LIB, register=True)
# #11252, #11696: the owner-job split and the shard balance cases sit beside the
# validator to keep this file under the cap.
TwoJobSplitTest = load(LIB.with_name("reducer_contention_split_cases.py")).build(MODULE)
SHARDS = load(LIB.with_name("reducer_contention_shards.py"), register=True)
ShardPartitionTest = load(LIB.with_name("reducer_contention_shard_cases.py")).build(MODULE, SHARDS)


class EventProofTest(unittest.TestCase):
    """A selected proof must run once and pass in its intended package."""

    def test_pass_then_missing_skip_duplicate_and_wrong_package_fail(self) -> None:
        package = "github.com/eshu-hq/eshu/go/internal/query"
        proof = "TestStoryLive"
        good = [
            {"Action": "run", "Package": package, "Test": proof},
            {"Action": "pass", "Package": package, "Test": proof},
            {"Action": "pass", "Package": package},
        ]
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "events.json"
            for events, passes in (
                (good, True),
                (good[1:], False),
                ([good[0], {**good[1], "Action": "skip"}, good[2]], False),
                (good + [good[1]], False),
                ([{**event, "Package": package + "x"} for event in good], False),
                (good[:-1], False),
                (good + [{"Action": "skip", "Package": package, "Test": proof + "/child"}], False),
                (good + [{"Action": "fail", "Package": package, "Test": proof + "/child"}], False),
            ):
                path.write_text("".join(json.dumps(event) + "\n" for event in events))
                with self.subTest(events=events):
                    self.assertEqual(
                        MODULE.verify_events(path, package, {proof}, io.StringIO()),
                        passes,
                    )
            path.write_text("".join(json.dumps(event) + "\n" for event in good) + "{")
            self.assertFalse(MODULE.verify_events(path, package, {proof}, io.StringIO()))

    def test_inventory_reads_source_and_selector(self) -> None:
        """A copied declaration cannot conceal a new or unselected test."""
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "go/internal/storage/postgres/readiness/wait/proof_live_test.go"
            source.parent.mkdir(parents=True)
            source.write_text("package wait\nfunc TestWaitLive(t *testing.T) {}\n")
            workflow = root / MODULE.WORKFLOW
            workflow.parent.mkdir(parents=True)
            repo_root = Path(__file__).resolve().parents[2]
            actual_workflow = (repo_root / MODULE.WORKFLOW).read_text()
            inventory = {
                "go/internal/storage/postgres/readiness/wait/proof_live_test.go": {
                    "package": "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/wait",
                    "tests": ["TestWaitLive"],
                }
            }
            wait_pkg = "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/wait"
            wait_dyn = (
                '          selector="$(python3 ../scripts/lib/reducer_contention_shards.py --selector --step \'Run readiness wait ledger proofs\')"\n'
                '          go test ./internal/storage/postgres/readiness/wait/ -run "${selector}" -json -race -count=1 -timeout 120s | tee "${RUNNER_TEMP}/contention-readiness_wait.jsonl"\n'
                f'          python3 ../scripts/lib/reducer_contention_events.py --events "${{RUNNER_TEMP}}/contention-readiness_wait.jsonl" --package {wait_pkg} --select "${{selector}}"'
            )
            wait_lit = (
                '          go test ./internal/storage/postgres/readiness/wait/ -run \'^TestWaitLive$\' -json -race -count=1 -timeout 120s | tee "${RUNNER_TEMP}/contention-readiness_wait.jsonl"\n'
                f'          python3 ../scripts/lib/reducer_contention_events.py --events "${{RUNNER_TEMP}}/contention-readiness_wait.jsonl" --package {wait_pkg} --select \'^TestWaitLive$\''
            )
            self.assertIn(wait_dyn, actual_workflow)
            fixture_inv = {k: v for k, v in MODULE.load_inventory().items() if v["package"] != wait_pkg}
            fixture_inv.update(inventory)
            for rel in fixture_inv:
                if rel not in inventory:
                    dst = root / rel
                    dst.parent.mkdir(parents=True, exist_ok=True)
                    shutil.copyfile(repo_root / rel, dst)
            workflow.write_text(actual_workflow.replace(wait_dyn, wait_lit, 1))
            MODULE.verify_inventory(root, fixture_inv)
            source.write_text(source.read_text() + "func TestNewLive(t *testing.T) {}\n")
            with self.assertRaisesRegex(ValueError, "source Test inventory changed"):
                MODULE.verify_inventory(root, fixture_inv)
            fixture_inv["go/internal/storage/postgres/readiness/wait/proof_live_test.go"]["tests"] = ["TestNewLive", "TestWaitLive"]
            with self.assertRaisesRegex(ValueError, "unselected tests"):
                MODULE.verify_inventory(root, fixture_inv)
            fixture_inv["go/internal/storage/postgres/readiness/wait/proof_live_test.go"]["tests"] = ["TestWaitLive"]
            source.write_text("package wait\nfunc TestWaitLive(t *testing.T) {}\n")
            valid_workflow = workflow.read_text()
            workflow.write_text(valid_workflow.replace('python3 ../scripts/lib/reducer_contention_events.py --events "${RUNNER_TEMP}/contention-readiness_wait.jsonl"', "echo event verifier removed", 1))
            with self.assertRaisesRegex(ValueError, "missing event verifier"):
                MODULE.verify_inventory(root, fixture_inv)
            workflow.write_text(valid_workflow.replace("go test ./internal/storage/postgres/readiness/wait/", "# go test ./internal/storage/postgres/readiness/wait/", 1))
            with self.assertRaisesRegex(ValueError, "fail-closed"):
                MODULE.verify_inventory(root, fixture_inv)

    def test_second_postgres_step_covers_by_union(self) -> None:
        """A proof selected only by the stress step stays enrolled."""
        package = "github.com/eshu-hq/eshu/go/internal/storage/postgres"

        def proof_step(name: str, relative: str, expression: str, events: str) -> str:
            selected = "github.com/eshu-hq/eshu/go/" + relative[2:].rstrip("/")
            return (
                f"      - name: {name}\n"
                "        working-directory: go\n"
                "        env:\n"
                '          ESHU_X: "1"\n'
                "        run: |\n"
                "          set -o pipefail\n"
                f"          go test {relative} -run '{expression}' -json -race "
                '-count=1 -timeout 10s -v | tee "${RUNNER_TEMP}/' + events + '.jsonl"\n'
                "          python3 ../scripts/lib/reducer_contention_events.py "
                f'--events "${{RUNNER_TEMP}}/{events}.jsonl" --package {selected} '
                f"--select '{expression}'\n"
            )

        def job(job_id: str, steps: str) -> str:
            return (
                f"  {job_id}:\n"
                f"{MODULE.EXPECTED_OWNER_IF}\n"
                "    name: gate\n"
                "    runs-on: ubuntu-24.04\n"
                "    timeout-minutes: 45\n"
                "    services:\n"
                "      postgres:\n"
                "        image: fixture\n"
                "    steps:\n" + steps
            )

        contract = "      - name: Verify contention runner contract\n        run: |\n" + "".join(
            f"          {command}\n" for command in MODULE.CONTRACT_COMMANDS
        )
        subpkg_specs = (
            ("Run readiness wait ledger proofs", "readiness/wait", "wait", "TestWaitLive", "contention-readiness_wait"),
            ("Run workflow control contention proofs", "workflow/control", "control", "TestControlLive", "contention-workflow_control"),
            ("Run supply fan-out package proofs", "supply/fanout", "fanout", "TestFanoutPackageLive", "contention-supply_fanout"),
            ("Run supply evidence package proofs", "supply/evidence", "evidence", "TestEvidencePackageLive", "contention-supply_evidence"),
            ("Run supply advisory package proofs", "supply/advisory", "advisory", "TestAdvisoryPackageLive", "contention-supply_advisory"),
            ("Run projector queue contention proofs", "queue/projector", "projector", "TestProjectorQueueLive", "contention-queue_projector"),
            ("Run reducer queue contention proofs", "queue/reducer", "reducer", "TestReducerQueueLive", "contention-queue_reducer"),
            ("Run shared intents package proofs", "intents", "intents", "TestIntentsLive", "contention-intents"),
            ("Run status store package proofs", "status/store", "store", "TestStatusStoreLive", "contention-status_store"),
            ("Run generation retention package proofs", "retention/generation", "generation", "TestGenerationLive", "contention-generation_retention"),
            ("Run supply winners package proofs", "supply/winners", "winners", "TestWinnersLive", "contention-supply_winners"),
            ("Run ingestion package proofs", "ingestion", "ingestion", "TestIngestionLive", "contention-ingestion"),
            ("Run liveness package proofs", "liveness", "liveness", "TestLivenessLive", "contention-liveness"),
            ("Run facts store package proofs", "facts/store", "store", "TestFactsStoreLive", "contention-facts_store"),
        )
        workflow = (
            "name: fixture\n"
            "on: push\n"
            "concurrency: {}\n"
            "permissions: {}\n"
            "jobs:\n"
            + job(
                "contention-gate",
                contract
                + proof_step("Run reducer contention gate", "./internal/storage/postgres/", "^(TestMainLive)$", "contention-storage_postgres")
                + "".join(
                    proof_step(step_name, f"./internal/storage/postgres/{subpkg}/", f"^({test_name})$", events)
                    for step_name, subpkg, _, test_name, events in subpkg_specs
                ),
            )
            + job(
                "contention-gate-storage-b",
                proof_step("Run supply-chain and holder fan-out proofs", "./internal/storage/postgres/", "^(TestSecondHalfLive)$", "contention-storage_postgres_supply_chain")
                + proof_step("Run fan-out stress proof", "./internal/storage/postgres/supply/fanout/", "^(TestStressLive)$", "contention-storage_postgres_stress"),
            )
            + job(
                "contention-gate-storage-c",
                proof_step("Run storage contention shard 3 proofs", "./internal/storage/postgres/", "^(TestThirdShardLive)$", "contention-storage_postgres_shard3"),
            )
            + job(
                "contention-gate-storage-d",
                proof_step("Run storage contention shard 4 proofs", "./internal/storage/postgres/", "^(TestFourthShardLive)$", "contention-storage_postgres_shard4"),
            )
        )
        stress_verifier = (
            "python3 ../scripts/lib/reducer_contention_events.py "
            '--events "${RUNNER_TEMP}/contention-storage_postgres_stress.jsonl" '
            f"--package {package}/supply/fanout --select '^(TestStressLive)$'"
        )
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            path = root / MODULE.WORKFLOW
            path.parent.mkdir(parents=True)
            path.write_text(workflow)
            sources = {
                "go/internal/storage/postgres/proof_live_test.go": (
                    "package postgres\n"
                    "func TestMainLive(t *testing.T) {}\n"
                    "func TestSecondHalfLive(t *testing.T) {}\n"
                    "func TestThirdShardLive(t *testing.T) {}\n"
                    "func TestFourthShardLive(t *testing.T) {}\n"
                ),
            }
            inventory = {
                "go/internal/storage/postgres/proof_live_test.go": {
                    "package": package,
                    "tests": ["TestFourthShardLive", "TestMainLive", "TestSecondHalfLive", "TestThirdShardLive"],
                },
            }
            for _, subpkg, pkg_name, test_name, _ in subpkg_specs:
                rel = f"go/internal/storage/postgres/{subpkg}/proof_live_test.go"
                extra = "func TestStressLive(t *testing.T) {}\n" if subpkg == "supply/fanout" else ""
                tests_list = sorted([test_name, "TestStressLive"]) if subpkg == "supply/fanout" else [test_name]
                sources[rel] = f"package {pkg_name}\nfunc {test_name}(t *testing.T) {{}}\n{extra}"
                inventory[rel] = {"package": f"{package}/{subpkg}", "tests": tests_list}
            for relative, body in sources.items():
                target = root / relative
                target.parent.mkdir(parents=True)
                target.write_text(body)
            MODULE.verify_inventory(root, inventory)
            path.write_text(
                path.read_text().replace("^(TestStressLive)$", "^(TestNothingLive)$")
            )
            with self.assertRaisesRegex(ValueError, "unselected tests.*TestStressLive"):
                MODULE.verify_inventory(root, inventory)
            path.write_text(
                workflow.replace(stress_verifier, "          echo event verifier removed", 1)
            )
            with self.assertRaisesRegex(ValueError, "missing event verifier"):
                MODULE.verify_inventory(root, inventory)

    def test_workflow_control_package_enrolled_and_captured(self) -> None:
        """Workflow/control contention proofs stay enrolled and capturable."""
        package = "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
        self.assertEqual(
            MODULE.PROOF_STEPS[package],
            ("Run workflow control contention proofs",),
        )
        line = (
            "go test ./internal/storage/postgres/workflow/control/ "
            "-run '^(TestSourceBackpressureConsultUsesClaimableSourceIndexAndMatchesLegacy)$' "
            "-json -race -count=1 -timeout 600s | tee \"${RUNNER_TEMP}/contention-workflow_control.jsonl\""
        )
        match = MODULE.GO_CAPTURE.match(line)
        self.assertIsNotNone(match)
        assert match is not None
        self.assertEqual(match.group(1), "./internal/storage/postgres/workflow/control/")
        inventory = MODULE.load_inventory()
        control_entries = {
            path: entry for path, entry in inventory.items()
            if entry.get("package") == package
        }
        self.assertTrue(control_entries)
        self.assertIn(
            "go/internal/storage/postgres/workflow/control/source_backpressure_consult_index_live_test.go",
            control_entries,
        )

    def test_ci_wiring_selects_harness_changes(self) -> None:
        """Scheduled contention workflow stays declared in ci-gates and runs its contract self-tests."""
        root = Path(__file__).resolve().parents[2]
        fragment = (root / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text()
        self.assertIn("file: postgres-and-concurrency.yml", fragment)
        workflow = (root / MODULE.WORKFLOW).read_text()
        for command in (
            "python3 scripts/tests/test-reducer-contention-events.py",
            "python3 scripts/tests/test-reducer-contention-ledger-policy.py",
            "python3 scripts/lib/reducer_contention_events.py",
            "bash scripts/verify/live-tests-ledger.sh",
        ):
            with self.subTest(command=command):
                self.assertIn(command, workflow)

    def test_proof_steps_cannot_be_disabled_or_suppress_failure(self) -> None:
        """The real workflow must run and fail closed for every enrolled package."""
        repo = Path(__file__).resolve().parents[2]
        inventory = MODULE.load_inventory()
        original = (repo / MODULE.WORKFLOW).read_text()

        def change_step(name: str, before: str, after: str) -> str:
            """Mutate one named Actions step while preserving every other step."""
            marker = f"      - name: {name}\n"
            start = original.index(marker)
            next_step = original.find("      - name:", start + len(marker))
            end = len(original) if next_step < 0 else next_step
            block = original[start:end]
            self.assertIn(before, block)
            return original[:start] + block.replace(before, after, 1) + original[end:]

        proof_steps = (
            "Run reducer contention gate",
            "Run readiness wait ledger proofs",
            "Run supply-chain and holder fan-out proofs",
            "Run fan-out stress proof",
            "Run storage contention shard 3 proofs",
            "Run storage contention shard 4 proofs",
        )
        contract = "Verify contention runner contract"
        # Proof steps run unconditionally: disabling one means adding a guard.
        mutations: list[tuple[str, str]] = []
        for name in (*proof_steps, contract):
            header = f"      - name: {name}\n"
            mutations.append((f"disabled {name}", change_step(name, header, header + "        if: ${{ false }}\n")))
            mutations.append((f"continued {name}", change_step(name, header, header + "        continue-on-error: true\n")))
            for spelling in (
                "continue-on-error : true",
                "'continue-on-error': true",
                '"continue-on-error": true',
                "if : ${{ false }}",
                "'if': ${{ false }}",
                "shell : bash {0} || true",
            ):
                mutations.append((f"alternate {name} {spelling}", change_step(name, header, header + f"        {spelling}\n")))
            mutations.append((f"folded condition {name}", change_step(name, header, header + "        if : >-\n          ${{ false }}\n")))
        job = "  contention-gate:\n"
        self.assertIn(job, original)
        mutations.extend(
            (
                ("disabled job", original.replace(job, job + "    if: ${{ false }}\n", 1)),
                ("continued job", original.replace(job, job + "    continue-on-error: true\n", 1)),
                ("duplicate job", original + "\n" + original[original.index(job):]),
                (
                    "needs smuggled into job",
                    original.replace(
                        job, job + "    needs: [other]\n", 1
                    ),
                ),
                (
                    "suppressing job shell",
                    original.replace(
                        job,
                        job + "    defaults:\n      run:\n        shell: bash {0} || true\n",
                        1,
                    ),
                ),
                (
                    "suppressing workflow shell",
                    original.replace(
                        "jobs:\n",
                        "defaults:\n  run:\n    shell: bash {0} || true\n\njobs:\n",
                        1,
                    ),
                ),
            )
        )
        for spelling in (
            "continue-on-error : true",
            "'continue-on-error': true",
            '"continue-on-error": true',
            "if : ${{ false }}",
            "'if': ${{ false }}",
            "defaults :",
        ):
            mutations.append(
                (f"alternate job {spelling}", original.replace(job, job + f"    {spelling}\n", 1))
            )
        mutations.append(
            (
                "alternate workflow defaults",
                original.replace(
                    "jobs:\n",
                    "defaults :\n  run:\n    shell: bash {0} || true\n\njobs:\n",
                    1,
                ),
            )
        )
        anchor = "      - name: Checkout repository\n"
        self.assertIn(anchor, original)
        alias_workflow = original.replace(
            anchor,
            anchor + "        env: &soft_failure\n          continue-on-error: true\n",
            1,
        )
        mutations.append(
            (
                "merged step failure suppression",
                alias_workflow.replace(
                    f"      - name: {proof_steps[1]}\n",
                    f"      - name: {proof_steps[1]}\n"
                    + "        <<: *soft_failure\n",
                    1,
                ),
            )
        )
        mutations.append(
            (
                "suppressing step shell",
                change_step(
                    proof_steps[1],
                    f"      - name: {proof_steps[1]}\n",
                    f"      - name: {proof_steps[1]}\n        shell: bash {{0}} || true\n",
                ),
            )
        )
        mutations.append(
            (
                "suppressed contract command",
                change_step(
                    contract,
                    "          bash scripts/verify/live-tests-ledger.sh\n",
                    "          bash scripts/verify/live-tests-ledger.sh || true\n",
                ),
            )
        )
        verifier = '--package github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/wait --select "${selector}"\n'
        mutations.append(("suppressed verifier", change_step(proof_steps[1], verifier, verifier.rstrip("\n") + " || true\n")))
        mutations.append(("mismatched dynamic selector step", change_step(proof_steps[1], "--selector --step 'Run readiness wait ledger proofs'", "--selector --step 'Run workflow control contention proofs'")))
        mutations.append(
            (
                "suppressed shell",
                change_step(
                    proof_steps[1],
                    "          set -o pipefail\n",
                    "          set +e\n          set -o pipefail\n",
                ),
            )
        )

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            workflow = root / MODULE.WORKFLOW
            workflow.parent.mkdir(parents=True)
            for relative in inventory:
                target = root / relative
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(repo / relative, target)
            workflow.write_text(original)
            MODULE.verify_inventory(root, inventory)
            for label, mutated in mutations:
                with self.subTest(label=label):
                    workflow.write_text(mutated)
                    with self.assertRaisesRegex(
                        ValueError, "inactive|fail-closed|missing event verifier"
                    ):
                        MODULE.verify_inventory(root, inventory)


class CgoEnvAllowlistTest(unittest.TestCase):
    """#9066: the owned-workflow grammars allow exactly one reviewed env stanza."""

    STANZA = 'env:\n  CGO_CFLAGS: "-O2 -g -std=gnu17"\n'

    def test_only_the_reviewed_env_stanza_is_allowed(self) -> None:
        root = Path(__file__).resolve().parents[2]
        text = (root / MODULE.WORKFLOW).read_text(encoding="utf-8")
        self.assertIn(self.STANZA, text)
        MODULE.workflow_steps(text)
        for label, stanza in (
            ("other key", 'env:\n  OTHER: "1"\n'),
            ("other value", 'env:\n  CGO_CFLAGS: "-O3"\n'),
            ("extra key", self.STANZA + '  BASH_ENV: "/tmp/x"\n'),
        ):
            with self.subTest(label=label):
                with self.assertRaisesRegex(ValueError, "fail-closed|noncanonical"):
                    MODULE.workflow_steps(text.replace(self.STANZA, stanza, 1))
        self.assertEqual(MODULE.without_cgo_env("name: x\n" + self.STANZA + "\njobs:\n"),
                         "name: x\njobs:\n")

    def test_unscoped_workflow_dispatch_if_is_rejected(self) -> None:
        root = Path(__file__).resolve().parents[2]
        text = (root / MODULE.WORKFLOW).read_text(encoding="utf-8")
        unscoped = (
            "    if: ${{ (github.event_name == 'schedule' && github.event.schedule == '45 2 * * *') "
            "|| github.event_name == 'workflow_dispatch' }}"
        )
        self.assertIn(MODULE.EXPECTED_OWNER_IF, text)
        for label, mutated in (
            ("unscoped dispatch", text.replace(MODULE.EXPECTED_OWNER_IF, unscoped, 1)),
            ("deleted if line", text.replace(MODULE.EXPECTED_OWNER_IF + "\n", "", 1)),
        ):
            with self.subTest(label=label):
                with self.assertRaisesRegex(ValueError, "inactive or non-fail-closed contention owner job"):
                    MODULE.workflow_steps(mutated)


if __name__ == "__main__":
    unittest.main()
