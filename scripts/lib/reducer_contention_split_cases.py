"""Cases for the owner-job split of the reducer contention gate (#11252, #11696, #11867)."""

from pathlib import Path
import shutil
import tempfile
import unittest


def build(module):
    """Return the TestCase bound to the loaded reducer_contention_events module."""

    class TwoJobSplitTest(unittest.TestCase):
        """The storage/postgres suite runs as four owner jobs that must stay disjoint."""

        repo = Path(__file__).resolve().parents[2]
        job_b = "  contention-gate-storage-b:\n"

        def check(self, mutate, expected: str) -> None:
            """Apply mutate to the real workflow and require verify_inventory to refuse."""
            inventory = module.load_inventory()
            original = (self.repo / module.WORKFLOW).read_text()
            with tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                workflow = root / module.WORKFLOW
                workflow.parent.mkdir(parents=True)
                for relative in inventory:
                    target = root / relative
                    target.parent.mkdir(parents=True, exist_ok=True)
                    shutil.copyfile(self.repo / relative, target)
                workflow.write_text(original)
                module.verify_inventory(root, inventory)  # GREEN: the real workflow
                workflow.write_text(mutate(original))
                with self.assertRaisesRegex(ValueError, expected):
                    module.verify_inventory(root, inventory)

        def test_shards_must_not_overlap(self) -> None:
            """RED: a proof selected by two shards would run twice on two runners."""
            import copy

            inventory = module.load_inventory()
            data = copy.deepcopy(module.shards.load_shards())
            dup = data["shards"][0]["alternatives"][0]
            data["shards"][1]["alternatives"].append(copy.deepcopy(dup))
            with self.assertRaisesRegex(ValueError, "more than one shard"):
                module.verify_inventory(self.repo, inventory, shard_data=data)

        def test_a_proof_dropped_from_its_shard_is_refused(self) -> None:
            """RED: removing a proof's alternative from the shard that selects it loses it."""
            import copy

            inventory = module.load_inventory()
            for pattern, expected in (
                ("TestReducerContentionGate|TestUncoveredProjectionWritersLive", "unselected tests|cannot be empty"),
                ("TestCrossScopeCompletionCICDBoundedAndRecovery11966Live", "unselected tests"),
                ("TestServiceMaterializationActiveIndexReplayConvergesLive", "unselected tests"),
            ):
                data = copy.deepcopy(module.shards.load_shards())
                removed = False
                for shard in data["shards"]:
                    before = len(shard["alternatives"])
                    shard["alternatives"] = [a for a in shard["alternatives"] if a["pattern"] != pattern]
                    if len(shard["alternatives"]) < before:
                        removed = True
                self.assertTrue(removed, f"pattern {pattern} not found in shards")
                with self.assertRaisesRegex(ValueError, expected):
                    module.verify_inventory(self.repo, inventory, shard_data=data)

        def test_a_step_timeout_above_the_bound_is_refused(self) -> None:
            """RED: a cap of 85000 s defeats the job-cap arithmetic; GREEN is the real cap."""
            self.check(
                lambda text: text.replace(
                    f"-timeout {module.MAX_STEP_TIMEOUT_SECONDS}s", "-timeout 85000s", 1
                ),
                f"exceeds the {module.MAX_STEP_TIMEOUT_SECONDS}s bound",
            )

        def test_root_shard_missing_supersession_env_is_refused(self) -> None:
            """RED: dropping a required proof DSN env from a root shard fails closed."""
            inventory = module.load_inventory()
            original = (self.repo / module.WORKFLOW).read_text(encoding="utf-8")
            marker = "      - name: Run storage contention shard 3 proofs\n"
            start = original.index(marker)
            for key in (
                "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN",
                "ESHU_PROJECTOR_SUPERSESSION_PROOF_DISPOSABLE",
            ):
                with self.subTest(key=key):
                    with tempfile.TemporaryDirectory() as directory:
                        root = Path(directory)
                        workflow = root / module.WORKFLOW
                        workflow.parent.mkdir(parents=True)
                        head, tail = original[:start], original[start:]
                        mutated_tail = "\n".join(
                            line for line in tail.splitlines()
                            if f"          {key}:" not in line
                        ) + "\n"
                        self.assertNotEqual(tail, mutated_tail)
                        workflow.write_text(head + mutated_tail, encoding="utf-8")
                        with self.assertRaisesRegex(ValueError, f"missing required proof env.*{key}"):
                            module.verify_shards(root, inventory)

        def test_second_job_cannot_be_dropped_or_suppressed(self) -> None:
            """The second job is held to the same fail-closed grammar as the first."""
            self.check(lambda text: text[: text.index(self.job_b)], "noncanonical jobs")
            for label, line in (
                ("disabled", "    if: ${{ false }}\n"),
                ("continued", "    continue-on-error: true\n"),
                ("needs smuggled in", "    needs: [other]\n"),
                ("shell suppressed", "    defaults:\n      run:\n        shell: bash {0} || true\n"),
            ):
                with self.subTest(label=label):
                    self.check(
                        lambda text, line=line: text.replace(self.job_b, self.job_b + line, 1),
                        "inactive|fail-closed",
                    )

    return TwoJobSplitTest
