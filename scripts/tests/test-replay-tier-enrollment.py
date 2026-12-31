#!/usr/bin/env python3
"""Exercise replay enrollment guards on controlled source and event mutations."""

from __future__ import annotations

from fnmatch import fnmatchcase
import json
import re
import shutil
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))

from replay_tier_enrollment import (  # noqa: E402
    verify_events, verify_inventory, verify_routes, verify_runner,
)
from replay_tier_fixtures import copy_route_sources  # noqa: E402
from replay_tier_routes import (  # noqa: E402
    _active_lines,
    _filter_sequence,
    _paths,
    replay_gate_triggers,
)


ROOT = Path(__file__).resolve().parents[2]
INVENTORY = ROOT / "scripts/lib/replay_tier_inventory.json"


class ReplayTierEnrollmentTest(unittest.TestCase):
    """Check the exact source set and successful top-level Go events."""

    def test_registry_and_workflow_trigger_sets_match(self) -> None:
        """A required gate must start for every path that selects it."""
        workflow_lines = _active_lines(
            (ROOT / ".github/workflows/ci.yml").read_text(), "ci workflow")
        workflow = _paths(
            _filter_sequence(workflow_lines, "tier"),
            14, "'", "workflow tier filter paths")
        registry = replay_gate_triggers(
            (ROOT / "specs/ci/gates.d/gates-15.yaml").read_text())
        self.assertTrue(registry <= workflow)
        for path in ("specs/ci/gates.d/gates-10.yaml", ".github/workflows/frontend.yml"):
            self.assertFalse(any(fnmatchcase(path, trigger) for trigger in registry))
        for path in ("scripts/lib/replay_tier_future.py",
                     "scripts/tests/test-replay-tier-future.py"):
            self.assertTrue(any(fnmatchcase(path, trigger) for trigger in registry))

    def test_committed_inventory_and_source_are_closed(self) -> None:
        inventory = json.loads(INVENTORY.read_text(encoding="utf-8"))
        self.assertGreater(len(inventory["files"]), 0)
        for path, item in inventory["files"].items():
            self.assertGreater(len(item["tests"]), 0, path)
        verify_inventory(ROOT, inventory)

    def test_dropped_selector_is_rejected(self) -> None:
        inventory = json.loads(INVENTORY.read_text(encoding="utf-8"))
        inventory["selector"] = inventory["selector"].replace(
            "TestGovScopeMaterializationEntitySourcesHaveFiles", "MissingGovScope"
        )
        with self.assertRaisesRegex(ValueError, "selector"):
            verify_inventory(ROOT, inventory)

    def test_source_declaration_drift_is_rejected(self) -> None:
        inventory = json.loads(INVENTORY.read_text(encoding="utf-8"))
        first = next(iter(inventory["files"]))
        inventory["files"][first]["tests"] = ["TestImaginary"]
        with self.assertRaises(ValueError):
            verify_inventory(ROOT, inventory)

    def test_runner_verifier_must_be_active(self) -> None:
        inventory = json.loads(INVENTORY.read_text(encoding="utf-8"))
        runner = (ROOT / "scripts/verify/replay-tier.sh").read_text()
        verify_runner(runner, inventory["selector"])
        for changed in (
            runner.replace(
                "python3 scripts/lib/replay_tier_enrollment.py",
                "# python3 scripts/lib/replay_tier_enrollment.py", 1,
            ),
            runner.replace('--go-exit "${tier_status}"', '--go-exit 0', 1),
            runner.replace('-count=1 -v -json', '-count=1 -v', 1),
        ):
            with self.assertRaises(ValueError):
                verify_runner(changed, inventory["selector"])

        guard_line = (
            'python3 scripts/lib/replay_tier_enrollment.py --root "${repo_root}" '
            '--reviewed-source'
        )
        self.assertEqual(runner.count(guard_line), 3)
        for changed in (
            runner.replace(guard_line, "# " + guard_line, 1),
            runner.replace(guard_line, guard_line + " || true", 1),
            runner.replace(guard_line, "true", 1),
        ):
            with self.assertRaises(ValueError):
                verify_runner(changed, inventory["selector"])

    def test_metadata_routes_and_seeded_removal(self) -> None:
        verify_routes(ROOT)
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            workflow = fixture / ".github/workflows/ci.yml"
            head, marker, tail = workflow.read_text().partition("            tier:\n")
            self.assertTrue(marker)
            workflow.write_text(head + marker + tail.replace(
                "              - 'specs/ci/live-tests.d/**'\n", "", 1
            ))
            with self.assertRaisesRegex(ValueError, "workflow"):
                verify_routes(fixture)
            shutil.copy2(ROOT / ".github/workflows/ci.yml", workflow)
            registry = fixture / "specs/ci/gates.d/gates-15.yaml"
            registry.write_text(registry.read_text().replace(
                '      - "specs/ci/live-tests.d/**"\n', "", 1
            ))
            with self.assertRaisesRegex(ValueError, "registry"):
                verify_routes(fixture)
            shutil.copy2(ROOT / "specs/ci/gates.d/gates-15.yaml", registry)
            prepr = fixture / "scripts/dev/pre-pr.sh"
            original = prepr.read_text()
            prefix, marker, suffix = original.partition("run_or_defer replay-tier ")
            self.assertTrue(marker)
            route = "|specs/(live-tests\\.v1\\.yaml|ci/live-tests\\.d/)"
            self.assertIn(route, suffix.split("\n", 2)[1])
            prepr.write_text(prefix + marker + suffix.replace(route, "", 1))
            with self.assertRaisesRegex(ValueError, "pre-pr"):
                verify_routes(fixture)

    def test_metadata_routes_reject_inactive_and_overridden_paths(self) -> None:
        """Only the validated registry and caller route changes."""
        registry_source = (ROOT / "specs/ci/gates.d/gates-15.yaml").read_text()
        registry_path = '      - "specs/ci/live-tests.d/**"\n'
        self.assertIn(registry_path, registry_source)
        cases = {
            "registry commented": registry_source.replace(
                registry_path, '      # - "specs/ci/live-tests.d/**"\n', 1),
            "registry wrong list": registry_source.replace(
                registry_path, "", 1).replace("    requirements:\n      - go\n      - docker\n    ci_only_reason:",
                '    requirements:\n      - go\n      - docker\n      - "specs/ci/live-tests.d/**"\n    ci_only_reason:', 1),
            "registry duplicate triggers": registry_source.replace(
                '      - ".github/workflows/e2e-integration.yml"\n    local:',
                '      - ".github/workflows/e2e-integration.yml"\n'
                '    triggers:\n      - "go/internal/replay/**"\n    local:', 1),
            "registry duplicate gate": registry_source +
                '\ngates:\n  - id: replay-tier\n    triggers:\n'
                '      - "go/internal/replay/**"\n',
        }
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            verify_routes(fixture)
            registry = fixture / "specs/ci/gates.d/gates-15.yaml"
            for case, changed in cases.items():
                with self.subTest(case=case):
                    self.assertNotEqual(changed, registry_source)
                    registry.write_text(changed)
                    with self.assertRaises(ValueError):
                        verify_routes(fixture)
                    registry.write_text(registry_source)
            caller = fixture / ".github/workflows/ci.yml"
            source = caller.read_text()
            before = "call-postgres-and-concurrency:"
            self.assertIn(before, source)
            caller.write_text(source.replace(before, "disabled-postgres-and-concurrency:", 1))
            with self.assertRaisesRegex(ValueError, "caller"):
                verify_routes(fixture)
            caller.write_text(source)

    def test_prepr_comment_decoy_cannot_hide_inactive_selector(self) -> None:
        """Read the active replay command, not a commented old selector."""
        source = (ROOT / "scripts/dev/pre-pr.sh").read_text()
        marker = "\t" + "run_or_defer replay-tier " + chr(92) + "\n"
        prefix, separator, suffix = source.partition(marker)
        self.assertTrue(separator)
        selector, newline, remainder = suffix.partition("\n")
        self.assertTrue(newline)
        target = r"|specs/(live-tests\.v1\.yaml|ci/live-tests\.d/)"
        self.assertIn(target, selector)
        decoy = "\t# " + separator.lstrip() + "\t# " + selector.lstrip() + "\n"
        changed = prefix + decoy + separator + selector.replace(target, "", 1)
        changed += newline + remainder
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            (fixture / "scripts/dev/pre-pr.sh").write_text(changed)
            with self.assertRaisesRegex(ValueError, "pre-pr"):
                verify_routes(fixture)

    def test_workflow_proof_steps_must_stay_live(self) -> None:
        """Reject disabled or replaced CI proof even when PR paths stay intact."""
        workflow_source = (ROOT / ".github/workflows/ci.yml").read_text()
        head, marker, tail = workflow_source.partition("            tier:\n")
        self.assertTrue(marker)
        cases = {
            "backend command no-op": workflow_source.replace(
                "run: bash scripts/verify/replay-tier.sh", "run: true", 1),
            "tier path dropped": head + marker + tail.replace(
                "              - 'specs/ci/live-tests.d/**'\n", "", 1),
        }
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            workflow = fixture / ".github/workflows/ci.yml"
            verify_routes(fixture)
            for case, changed in cases.items():
                with self.subTest(case=case):
                    self.assertNotEqual(changed, workflow_source)
                    workflow.write_text(changed)
                    with self.assertRaises(ValueError):
                        verify_routes(fixture)

    def test_active_yaml_controls_and_all_fragment_routes(self) -> None:
        """Reject valid YAML overrides and selectors that only cover one fragment."""
        names = ("specs/ci/gates.d/gates-15.yaml", "scripts/dev/pre-pr.sh")
        original = [(ROOT / name).read_text() for name in names]
        registry_case = original[0].replace(
            '      - ".github/workflows/e2e-integration.yml"\n    local:',
            '      - ".github/workflows/e2e-integration.yml"\n'
            '    triggers : []\n    local:', 1)
        target = r"|specs/(live-tests\.v1\.yaml|ci/live-tests\.d/)"
        before, command, after = original[1].partition("run_or_defer replay-tier " + chr(92) + "\n")
        self.assertTrue(command)
        selector, newline, tail = after.partition("\n")
        self.assertIn(target, selector)
        prepr_cases = tuple(before + command + selector.replace(target, narrowed)
                            + newline + tail for narrowed in (
            r"|specs/live-tests(\.v1\.yaml|\.d/live-tests-03\.yaml)",
            r"|specs/live-tests(\.v1\.yaml|\.d/live-tests-0[1-7]\.yaml)",
            r"|specs/live-tests(\.v1\.yaml|\.d/live-tests-(?!02))",
        ))
        live_step = 'run_step "path-triggered live lane" step_live'
        self.assertIn(live_step, original[1])
        prepr_cases += (original[1].replace(live_step, live_step + "_disabled", 1),)
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            verify_routes(fixture)
            for index, cases in enumerate(((registry_case,), prepr_cases)):
                path = fixture / names[index]
                for case, changed in enumerate(cases):
                    with self.subTest(file=names[index], case=case):
                        path.write_text(changed)
                        with self.assertRaises(ValueError):
                            verify_routes(fixture)
                        path.write_text(original[index])

    def test_inventory_closes_workflow_liveness_for_ledger_gate(self) -> None:
        """The independent ledger inventory rejects a disabled replay job."""
        inventory = json.loads(INVENTORY.read_text(encoding="utf-8"))
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            for name in (*inventory["files"],
                         "scripts/verify/replay-tier.sh",
                         "scripts/lib/replay_tier_enrollment.py",
                         "scripts/lib/replay_tier_routes.py",
                         "scripts/lib/replay_tier_routes_templates.py"):
                target = fixture / name
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(ROOT / name, target)
            verify_inventory(fixture, inventory)
            workflow = fixture / ".github/workflows/ci.yml"
            workflow.write_text(workflow.read_text().replace(
                "run: bash scripts/verify/replay-tier.sh", "run: true", 1
            ))
            with self.assertRaises(ValueError):
                verify_inventory(fixture, inventory)
            shutil.copy2(ROOT / ".github/workflows/ci.yml", workflow)
            subjects = {
                "scripts/verify/replay-tier.sh": (
                    "\npython3 scripts/lib/replay_tier_enrollment.py --root",
                    "\nexit 0\npython3 scripts/lib/replay_tier_enrollment.py --root"),
                "scripts/lib/replay_tier_enrollment.py": (
                    "raise SystemExit(main())", "raise SystemExit(0)"),
                "scripts/lib/replay_tier_routes.py": (
                    "ROUTED_PATHS = (", "ROUTED_PATHS = (\n    \"disabled\","),
            }
            for name, (before, after) in subjects.items():
                subject = fixture / name
                original = subject.read_text()
                self.assertIn(before, original)
                subject.write_text(original.replace(before, after, 1))
                with self.assertRaisesRegex(ValueError, "source integrity"):
                    verify_inventory(fixture, inventory)
                subject.write_text(original)

    def test_independent_ledger_route_and_step_stay_active(self) -> None:
        """A replay source edit must select the independent ledger check."""
        cases = (
            ("specs/ci/pr-workflows.d/postgres-and-concurrency.yml",
             "  - scripts/lib/replay_tier_enrollment.py\n", ""),
            ("specs/ci/gates.d/gates-09.yaml",
             '      - "scripts/lib/replay_tier_enrollment.py"\n', ""),
            ("specs/ci/pr-workflows.d/postgres-and-concurrency.yml",
             "  - scripts/lib/replay_tier_routes.py\n", ""),
            ("specs/ci/gates.d/gates-09.yaml",
             '      - "scripts/lib/replay_tier_routes.py"\n', ""),
            ("specs/ci/pr-workflows.d/postgres-and-concurrency.yml",
             "  - scripts/tests/test-replay-tier-source-integrity.py\n", ""),
            ("specs/ci/gates.d/gates-09.yaml",
             '      - "scripts/tests/test-replay-tier-source-integrity.py"\n', ""),
            (".github/workflows/postgres-and-concurrency.yml",
             "        run: bash scripts/verify/live-tests-ledger.sh",
             "        run: true"),
            (".github/workflows/postgres-and-concurrency.yml",
             "        run: bash scripts/verify/live-tests-ledger.sh",
             "        continue-on-error: true\n"
             "        run: bash scripts/verify/live-tests-ledger.sh"),
            ("specs/ci/gates.d/gates-09.yaml",
             '      command: "bash scripts/verify/live-tests-ledger.sh"',
             '      command: "true"'),
            ("specs/ci/gates.d/gates-09.yaml",
             "    blocking: true", "    blocking: false"),
            ("specs/ci/gates.d/gates-15.yaml",
             '      - "specs/ci/gates.d/gates-09.yaml"\n',
             ''),
            ("specs/ci/gates.d/gates-15.yaml",
             '      - ".github/workflows/postgres-and-concurrency.yml"\n',
             ''),
        )
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            verify_routes(fixture)
            for name, before, after in cases:
                with self.subTest(name=name, before=before):
                    path = fixture / name
                    original = path.read_text()
                    self.assertIn(before, original)
                    path.write_text(original.replace(before, after, 1))
                    with self.assertRaises(ValueError):
                        verify_routes(fixture)
                    path.write_text(original)

    def test_old_guard_output_cannot_replace_json_test_events(self) -> None:
        package = "github.com/eshu-hq/eshu/go/tools/internal/replay/offlinetier"
        name = "TestOfflineReplayTierGraphTruth"
        events = [
            {"Action": "start", "Package": package},
            {"Action": "output", "Package": package,
             "Output": f"--- PASS: {name} (0.01s)\n"},
            {"Action": "pass", "Package": package},
        ]
        with tempfile.TemporaryDirectory() as temporary:
            stream = Path(temporary) / "output-only.jsonl"
            stream.write_text("\n".join(json.dumps(event) for event in events) + "\n")
            with self.assertRaisesRegex(ValueError, "missing selected test"):
                verify_events(stream, {package: {name}}, 0)

    def test_exact_ordered_events_and_direct_exit(self) -> None:
        package = "github.com/eshu-hq/eshu/go/tools/internal/replay/offlinetier"
        expected = {package: {"TestOne"}}
        events = [
            {"Action": "start", "Package": package},
            {"Action": "run", "Package": package, "Test": "TestOne"},
            {"Action": "output", "Package": package, "Test": "TestOne", "Output": "ok"},
            {"Action": "pass", "Package": package, "Test": "TestOne"},
            {"Action": "pass", "Package": package},
        ]
        with tempfile.TemporaryDirectory() as temporary:
            stream = Path(temporary) / "events.jsonl"
            stream.write_text("\n".join(json.dumps(event) for event in events) + "\n")
            verify_events(stream, expected, 0)
            with self.assertRaisesRegex(ValueError, "exit"):
                verify_events(stream, expected, 1)
            for changed in (
                events[:-1],
                [*events, events[3]],
                [*events[:3], {**events[3], "Action": "skip"}, *events[4:]],
                [*events[:3],
                 {**events[3], "Test": "TestOne/child", "Action": "skip"},
                 *events[3:]],
                [*events[:1], {**events[1], "Package": "wrong/package"}, *events[2:]],
            ):
                stream.write_text("\n".join(json.dumps(event) for event in changed) + "\n")
                with self.assertRaises(ValueError):
                    verify_events(stream, expected, 0)
            stream.write_text("{malformed\n")
            with self.assertRaises(ValueError):
                verify_events(stream, expected, 0)


class ReplayWorkflowEnvPinTest(unittest.TestCase):
    """#9066: ci.yml pins CGO_CFLAGS to -O2 -g -std=gnu17."""

    def test_only_the_reviewed_env_stanza_is_allowed(self) -> None:
        text = (ROOT / ".github/workflows/ci.yml").read_text()
        self.assertIn('CGO_CFLAGS: "-O2 -g -std=gnu17"', text)


if __name__ == "__main__":
    unittest.main()
