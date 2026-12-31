"""Matrix-shape tests for the sharded PostgreSQL scheduled live proofs."""

import importlib.util
import re
import sys
from pathlib import Path
import unittest


ROOT = Path(__file__).resolve().parents[2]
LIBRARY = ROOT / "scripts/lib/postgres_scheduled_runner.py"
sys.path.insert(0, str(LIBRARY.parent))
SPEC = importlib.util.spec_from_file_location("postgres_scheduled_runner", LIBRARY)
assert SPEC and SPEC.loader
MODULE = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = MODULE
SPEC.loader.exec_module(MODULE)
import postgres_scheduled_workflow as WORKFLOW_CONTRACT  # noqa: E402


class ScheduledMatrixTest(unittest.TestCase):
    """The sharded legs select disjoint groups and reunite in the aggregate."""

    def test_matrix_legs_own_disjoint_group_streams(self) -> None:
        workflow = (ROOT / MODULE.WORKFLOW).read_text()
        jobs = [job for job in re.findall(
            r"(?m)^  ([a-z][a-z0-9-]*):\n", workflow.split("\njobs:\n", 1)[1]
        ) if job.startswith("scheduled-")]
        self.assertEqual(jobs, [
            "scheduled-setup",
            "scheduled-freshness-scale",
            "scheduled-freshness-a",
            "scheduled-freshness-b",
            "scheduled-ack",
            "scheduled-bulk",
            "scheduled-storage",
            "scheduled-readiness",
            "scheduled-aggregate",
        ])
        for group in (
            "freshness_links_scale", "freshness_links_a", "freshness_links_b",
        ):
            self.assertIn(f"${{{{ runner.temp }}}}/{group}.jsonl", workflow)
        self.assertIn("merge-multiple: false", workflow)
        self.assertIn(
            "needs: [scheduled-setup, scheduled-freshness-scale, "
            "scheduled-freshness-a, scheduled-freshness-b, scheduled-ack, "
            "scheduled-bulk, scheduled-storage, scheduled-readiness]",
            workflow,
        )
        inventory = MODULE.load_inventory()
        MODULE.verify_inventory(ROOT, inventory)

    def test_root_storage_build_runs_only_in_ack_storage_and_readiness_legs(self) -> None:
        """#9488: the root storage -race test build stays off the bulk leg.

        The first family to test ./internal/storage/postgres pays its -race
        test build, measured at 11 to 21 minutes. In the bulk leg that build
        put the job at its 40-minute cap, so every root-package family runs in
        the storage or readiness leg, and no fourth job may pay the build again.
        """
        workflow = (ROOT / MODULE.WORKFLOW).read_text()
        expanded = MODULE.expand_actions(workflow, ROOT)
        blocks = MODULE.job_blocks(expanded)
        MODULE.verify_root_storage_builds(blocks)
        root_package = "github.com/eshu-hq/eshu/go/internal/storage/postgres"
        self.assertEqual(
            MODULE.root_storage_groups(blocks["scheduled-storage"]),
            sorted(
                group for group in MODULE.STORAGE_GROUPS
                if MODULE.PACKAGES[group]
                == "github.com/eshu-hq/eshu/go/internal/storage/postgres"))
        self.assertEqual(
            MODULE.root_storage_groups(blocks["scheduled-readiness"]),
            ["readiness_a", "readiness_b", "readiness_c"])
        self.assertEqual(MODULE.root_storage_groups(blocks["scheduled-bulk"]), [])
        seeded = dict(blocks)
        seeded["scheduled-bulk"] = blocks["scheduled-bulk"] + (
            "          go test -json -race -count=1 -timeout=6m "
            "./internal/storage/postgres -run '^(TestSeeded)$' "
            "| tee \"${RUNNER_TEMP}/seeded.jsonl\"\n")
        with self.assertRaisesRegex(ValueError, "root storage -race build"):
            MODULE.verify_root_storage_builds(seeded)

    def test_aggregate_needs_and_pr_plan_name_every_leg(self) -> None:
        """A leg left out of the aggregate needs or the PR plan jobs fails."""
        workflow = (ROOT / MODULE.WORKFLOW).read_text()
        expanded = MODULE.expand_actions(workflow, ROOT)
        fragment = (ROOT / MODULE.FRAGMENT).read_text()
        inventory = MODULE.load_inventory()
        MODULE.verify_trigger(expanded, inventory, fragment)
        needs = next(line for line in expanded.splitlines()
                     if line.startswith("    needs: [scheduled-"))
        for job in MODULE.JOB_ORDER[:-1]:
            with self.subTest(needs=job):
                names = needs.removeprefix("    needs: [").removesuffix("]").split(", ")
                self.assertIn(job, names)
                dropped = "    needs: [" + ", ".join(
                    name for name in names if name != job) + "]"
                with self.assertRaisesRegex(ValueError, "aggregate fan-in"):
                    MODULE.verify_trigger(
                        expanded.replace(needs, dropped, 1), inventory, fragment)
            with self.subTest(plan_jobs=job):
                entry = f"  - {job}\n"
                self.assertEqual(fragment.count(entry), 1)
                with self.assertRaisesRegex(ValueError, "PR paths"):
                    MODULE.verify_trigger(
                        expanded, inventory, fragment.replace(entry, "", 1))

    def test_ack_leg_cap_matches_the_storage_leg(self) -> None:
        """#9488: ACK pays the same root storage -race build as the storage leg.

        ACK took 17.0, 24.9 and 26.2 min against its 30-min cap on main
        2026-10-27, main 2026-10-28 and PR #9483. Its test time is about 5 min;
        the rest is the build that also sits on scheduled-storage and
        scheduled-readiness, so all three legs carry the same 40-minute kill
        limit.
        """
        blocks = MODULE.job_blocks((ROOT / MODULE.WORKFLOW).read_text())
        for job in ("scheduled-ack", "scheduled-storage", "scheduled-readiness"):
            with self.subTest(job=job):
                self.assertEqual(WORKFLOW_CONTRACT.JOB_TIMEOUTS[job], "40")
                self.assertIn("    timeout-minutes: 40\n", blocks[job])

    def test_readiness_legs_split_the_storage_leg_group(self) -> None:
        """#12599: readiness ran 604-718s in one 12m group and one 40m job.

        The single readiness group took 718.6s of its 720s go test timeout on
        the slowest hosted run, and the scheduled-storage job 39m23s of its 40m
        cap. The group now runs as two ~340s halves in its own leg, each under
        the unchanged 12m timeout, and the storage leg no longer carries it.
        #12593 added readiness_c, a small third group in the same leg (two
        proof files, two tests), so the balance and floor checks below pin
        the two halves and the leg total separately.
        """
        self.assertEqual(
            MODULE.READINESS_GROUPS,
            ("readiness_a", "readiness_b", "readiness_c",
         "readiness_a_queue", "readiness_b_queue",
             "readiness_a_generation", "readiness_b_generation",
             "readiness_b_facts_impact", "readiness_b_supply_winners",
             "readiness_a_ingestion", "readiness_b_ingestion",
             "readiness_a_ownedpackage", "readiness_a_relationship",
             "readiness_a_cloudevidence", "readiness_b_clouddrift",
             "readiness_b_freshness", "readiness_b_liveness",
             "readiness_facts_store"))
        self.assertNotIn("readiness", MODULE.PACKAGES)
        self.assertNotIn("readiness", MODULE.GROUP_TIMEOUTS)
        for group in MODULE.READINESS_GROUPS:
            self.assertNotIn(group, MODULE.STORAGE_GROUPS)
            self.assertEqual(MODULE.GROUP_TIMEOUTS[group], "12m")
        inventory = MODULE.load_inventory()
        counts = {
            group: sum(len(row["tests"]) for row in inventory.values()
                       if row["group"] == group)
            for group in MODULE.READINESS_GROUPS
        }
        # Disjoint selectors that together keep every previously enrolled test.
        selected = [
            set(MODULE.group_selector(inventory, group)[2:-2].split("|"))
            for group in MODULE.READINESS_GROUPS
        ]
        for left in range(len(selected)):
            for right in range(left + 1, len(selected)):
                self.assertEqual(selected[left] & selected[right], set())
        self.assertEqual([len(s) for s in selected], list(counts.values()))
        # Growth-tolerant loss check: enrolling a readiness test must not need
        # a count edit here, but dropping one must fail. 99 is the enrolled
        # total when #12599 landed (98 before #12596 added the SSM host test);
        # #12593 added readiness_c's two tests, raising the total to 101.
        # Raise the floor with each enrollment; lower it only when a live test
        # is deliberately deleted.
        self.assertGreaterEqual(sum(counts.values()), 101, counts)
        for group, count in counts.items():
            self.assertGreater(count, 0, f"{group} selects no tests")
        # The 2:1 bound is on the two halves' test counts, not seconds: tests
        # are uneven (one takes 81s), so counts only approximate the halves'
        # wall times. A split past 2:1 has stopped spreading the 12m budget;
        # move files or add a third group. readiness_c is the #12593 third
        # group, not a half, so it stays outside this balance bound; its two
        # enrolled tests are pinned by the floor above instead.
        halves = (counts["readiness_a"], counts["readiness_b"])
        self.assertLessEqual(max(halves), 2 * min(halves), counts)
        self.assertEqual(counts["readiness_c"], 1, counts)
        workflow = (ROOT / MODULE.WORKFLOW).read_text()
        blocks = MODULE.job_blocks(MODULE.expand_actions(workflow, ROOT))
        for step in (
            "Create fresh readiness A database", "Run readiness A proofs",
            "Create fresh readiness B database", "Run readiness B proofs",
            "Create fresh readiness C database", "Run readiness C proofs",
            "Upload readiness proof streams",
        ):
            self.assertIn(f"- name: {step}\n", blocks["scheduled-readiness"])
            self.assertNotIn(f"- name: {step}\n", blocks["scheduled-storage"])
        self.assertNotIn("--group readiness", blocks["scheduled-storage"])

    def test_single_package_steps_reject_p1_build_serialization(self) -> None:
        """#12005: single-package go test steps must not pass -p=1.

        Passing -p=1 to a single-package go test invocation does not change
        test-level parallelism (-parallel controls that) and serializes cold
        -race/cgo compilation to 1 core instead of GOMAXPROCS.
        """
        workflow = (ROOT / MODULE.WORKFLOW).read_text()
        expanded = MODULE.expand_actions(workflow, ROOT)
        self.assertNotIn("-p=1", expanded)
        blocks = MODULE.job_blocks(expanded)
        claim_step = next(
            step
            for step in re.split(r"(?m)^      - name:", blocks["scheduled-storage"])
            if "--group claim" in step
        )
        WORKFLOW_CONTRACT.verify_proof_step_exact(
            "claim", claim_step, "./internal/storage/postgres", "15m", "",
            MODULE.DSNS, MODULE.DATABASES, MODULE.ADMIN_ENVS,
        )
        seeded_claim = claim_step.replace(
            "go test -json -race -count=1",
            "go test -json -race -p=1 -count=1",
            1,
        )
        self.assertNotEqual(seeded_claim, claim_step)
        with self.assertRaisesRegex(ValueError, "non-fail-closed proof step command body"):
            WORKFLOW_CONTRACT.verify_proof_step_exact(
                "claim", seeded_claim, "./internal/storage/postgres", "15m", "",
                MODULE.DSNS, MODULE.DATABASES, MODULE.ADMIN_ENVS,
            )
        scale_step = next(
            step
            for step in re.split(r"(?m)^      - name:", blocks["scheduled-freshness-scale"])
            if "--group freshness_links_scale" in step
        )
        WORKFLOW_CONTRACT.verify_proof_step_exact(
            "freshness_links_scale", scale_step,
            "./internal/storage/postgres/freshness/links", "30m", "",
            MODULE.DSNS, MODULE.DATABASES, MODULE.ADMIN_ENVS,
        )
        seeded_preamble = scale_step.replace(
            "ESHU_RETENTION_TIMING_MODE=build go test -race -count=1",
            "ESHU_RETENTION_TIMING_MODE=build go test -race -p=1 -count=1",
            1,
        )
        self.assertNotEqual(seeded_preamble, scale_step)
        with self.assertRaisesRegex(ValueError, "non-fail-closed proof step command body"):
            WORKFLOW_CONTRACT.verify_proof_step_exact(
                "freshness_links_scale", seeded_preamble,
                "./internal/storage/postgres/freshness/links", "30m", "",
                MODULE.DSNS, MODULE.DATABASES, MODULE.ADMIN_ENVS,
            )


if __name__ == "__main__":
    unittest.main()
