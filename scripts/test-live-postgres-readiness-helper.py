#!/usr/bin/env python3
"""Check that readiness owns a helper through its proven consumer."""

from __future__ import annotations

import contextlib
import hashlib
import io
import pathlib
import re
import sys
import tempfile
import unittest
from unittest import mock

LIB = pathlib.Path(__file__).parent / "lib"
ROOT = LIB.parent.parent
sys.path.insert(0, str(LIB))

import live_postgres_readiness_results as readiness  # noqa: E402
import live_postgres_readiness_gen_scan as scanner  # noqa: E402
from live_postgres_readiness_gen_scan import parse_marker  # noqa: E402
from live_tests_registry import load_ledger_text  # noqa: E402

HELPER = "go/internal/fixture/single/helper_live_test.go"
CONSUMER = "go/internal/fixture/single/consumer_live_test.go"
CONSUMER_TEST = "TestFixtureSingleConsumerLive"
SHARED_HELPER = "go/internal/fixture/shared/shared_helper_live_test.go"
SHARED_CONSUMERS = (
    "go/internal/fixture/shared/first_live_test.go",
    "go/internal/fixture/shared/second_live_test.go",
    "go/internal/fixture/shared/third_live_test.go",
)
SHARED_TESTS = (
    "TestFixtureSharedFirstLive",
    "TestFixtureSharedSecondLive",
    "TestFixtureSharedThirdLive",
)


def _fixture_sources() -> dict[str, str]:
    """Build disposable single-consumer and shared-helper Go test sources."""
    sources = {
        HELPER: (
            "package single\n"
            "//eshu:readiness-helper live-postgres-readiness\n"
            "//eshu:readiness-helper:reason single consumer helper fixture\n"
            "func fixtureHelperArgs() []any { return []any{1} }\n"
        ),
        CONSUMER: (
            "package single\n"
            "import \"testing\"\n"
            "//eshu:readiness live-postgres-readiness\n"
            "//eshu:readiness:reason single consumer fixture\n"
            "//eshu:readiness:env ESHU_POSTGRES_TEST_DSN\n"
            f"//eshu:readiness:helper {HELPER}\n"
            f"func {CONSUMER_TEST}(t *testing.T) {{ _ = fixtureHelperArgs() }}\n"
        ),
        SHARED_HELPER: (
            "package shared\n"
            "//eshu:readiness-helper live-postgres-readiness\n"
            "//eshu:readiness-helper:reason shared consumer helper fixture\n"
            "func sharedFixtureHelper() int { return 1 }\n"
        ),
    }
    for path, test_name in zip(SHARED_CONSUMERS, SHARED_TESTS):
        sources[path] = (
            "package shared\n"
            "import \"testing\"\n"
            "//eshu:readiness live-postgres-readiness\n"
            "//eshu:readiness:reason shared consumer fixture\n"
            "//eshu:readiness:env ESHU_POSTGRES_TEST_DSN\n"
            f"//eshu:readiness:helper {SHARED_HELPER}\n"
            f"func {test_name}(t *testing.T) {{ _ = sharedFixtureHelper() }}\n"
        )
    return sources


def _ledger_row(path: str) -> str:
    """Format one valid postgres_ci ledger entry."""
    return (
        f"  - file: {path}\n"
        "    tag: ~\n"
        "    class: postgres_ci\n"
        '    reason: "fixture readiness entry"\n'
        "    runner: live-postgres-readiness\n"
    )


class ProductionReadinessInventoryTest(unittest.TestCase):
    """Verify the real post-#13261 readiness inventory and helper table."""

    def test_required_helper_edges_are_closed(self) -> None:
        self.assertEqual(readiness.REQUIRED_HELPER_CONSUMERS, {})
        self.assertEqual(scanner.REQUIRED_HELPER_CONSUMERS, {})
        self.assertEqual(readiness.HELPER_PROOFS, {})
        for path in (*readiness.EXPECTED, *readiness.REQUIRED_HELPER_CONSUMERS,
                     *readiness.HELPER_PROOFS):
            self.assertFalse(path.startswith("go/internal/query/"),
                             f"retired query path still present: {path}")

    def test_production_ledger_and_scanner_agree(self) -> None:
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            status = readiness.verify_ledger(ROOT / "specs/live-tests.v1.yaml", ROOT)
        self.assertEqual(status, 0)
        enrolled, bindings = scanner.collect(ROOT)
        self.assertEqual(bindings, {})
        self.assertEqual(set(enrolled), set(readiness.EXPECTED))


class HelperEnrollmentTest(unittest.TestCase):
    """Exercise the production ledger guard with disposable synthetic sources."""

    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name)
        self.sources = _fixture_sources()
        for rel, body in self.sources.items():
            target = self.root / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(body, encoding="utf-8")

        flat = load_ledger_text(ROOT / "specs/live-tests.v1.yaml")
        header = flat[:flat.index("\ntests:\n") + len("\ntests:\n")]
        rows = "".join(_ledger_row(path) for path in (
            HELPER, CONSUMER, SHARED_HELPER, *SHARED_CONSUMERS))
        self.ledger = self.root / "ledger.yaml"
        self.ledger.write_text(header + rows, encoding="utf-8")

        expected = {
            CONSUMER: (CONSUMER_TEST,),
            **{path: (name,) for path, name in zip(SHARED_CONSUMERS, SHARED_TESTS)},
        }
        packages = {
            "./internal/fixture/single": {CONSUMER: (CONSUMER_TEST,)},
            "./internal/fixture/shared": {
                path: (name,) for path, name in zip(SHARED_CONSUMERS, SHARED_TESTS)
            },
        }
        required_helpers = {
            HELPER: (CONSUMER,),
            SHARED_HELPER: SHARED_CONSUMERS,
        }
        helper_proofs = {
            HELPER: {
                "consumer_file": CONSUMER,
                "consumer_test": CONSUMER_TEST,
                "helper_sha256": self._sha(HELPER),
                "consumer_sha256": self._sha(CONSUMER),
            },
            SHARED_HELPER: {
                "helper_sha256": self._sha(SHARED_HELPER),
                "consumers": [
                    {
                        "consumer_file": path,
                        "consumer_test": name,
                        "consumer_sha256": self._sha(path),
                    }
                    for path, name in zip(SHARED_CONSUMERS, SHARED_TESTS)
                ],
            },
        }
        for target, attr, value in (
                (readiness, "EXPECTED", expected),
                (readiness, "PACKAGES", packages),
                (readiness, "TOTAL_TESTS", len(expected)),
                (readiness, "REQUIRED_HELPER_CONSUMERS", required_helpers),
                (readiness, "HELPER_PROOFS", helper_proofs),
                (scanner, "REQUIRED_HELPER_CONSUMERS", required_helpers),
        ):
            patcher = mock.patch.object(target, attr, value)
            patcher.start()
            self.addCleanup(patcher.stop)

    def _sha(self, rel: str) -> str:
        return hashlib.sha256((self.root / rel).read_bytes()).hexdigest()

    def _restore_source(self, rel: str) -> None:
        (self.root / rel).write_text(self.sources[rel], encoding="utf-8")

    def verify_output(self) -> tuple[int, str]:
        """Run the production guard and return its failure diagnostic."""
        error = io.StringIO()
        with contextlib.redirect_stderr(error), contextlib.redirect_stdout(io.StringIO()):
            status = readiness.verify_ledger(self.ledger, self.root)
        return status, error.getvalue()

    def verify(self) -> int:
        """Return the production guard status before any Go invocation."""
        return self.verify_output()[0]

    def change_ledger(self, old: str, new: str) -> None:
        """Replace exactly one reviewed ledger fragment."""
        body = self.ledger.read_text(encoding="utf-8")
        self.assertIn(old, body)
        self.ledger.write_text(body.replace(old, new, 1), encoding="utf-8")

    def edit_source(self, path: str, old: str, new: str) -> None:
        """Mutate a local copy without changing the reviewed Go source."""
        target = self.root / path
        body = target.read_text(encoding="utf-8")
        self.assertIn(old, body)
        target.write_text(body.replace(old, new, 1), encoding="utf-8")

    def test_reviewed_helper_row_is_owned_without_a_new_root(self) -> None:
        self.assertEqual(self.verify(), 0)
        self.assertNotIn(HELPER, readiness.EXPECTED)
        self.assertIn(CONSUMER_TEST, readiness.EXPECTED[CONSUMER])

    def test_missing_or_reclassified_helper_row_fails(self) -> None:
        row = f"  - file: {HELPER}\n"
        self.change_ledger(row, "  - file: go/ignored/helper_live_test.go\n")
        self.assertNotEqual(self.verify(), 0)

    def test_helper_test_root_and_source_drift_fail(self) -> None:
        self.edit_source(HELPER, "package single", "package single\nfunc TestHiddenLive() {}")
        status, message = self.verify_output()
        self.assertNotEqual(status, 0)
        self.assertIn("helper proof source declares a Test root", message)

    def test_bare_go_test_root_fails_even_with_renewed_source_pin(self) -> None:
        """Go accepts a bare Test name, so the zero-root check must see it."""
        self.edit_source(HELPER, "package single",
                         "package single\nfunc Test(t *testing.T) {}")
        original = readiness.HELPER_PROOFS[HELPER]
        # This one temporary repin isolates the semantic zero-root check.
        repinned = {**readiness.HELPER_PROOFS,
                    HELPER: {**original, "helper_sha256": self._sha(HELPER)}}
        with mock.patch.object(readiness, "HELPER_PROOFS", repinned):
            status, message = self.verify_output()
        self.assertNotEqual(status, 0)
        self.assertIn("helper proof source declares a Test root", message)

    def test_lowercase_test_prefix_is_not_a_go_test_root(self) -> None:
        """Go treats a lowercase suffix after Test as a helper name."""
        self.edit_source(HELPER, "package single",
                         "package single\nfunc Testinternal(t *testing.T) {}")
        original = readiness.HELPER_PROOFS[HELPER]
        repinned = {**readiness.HELPER_PROOFS,
                    HELPER: {**original, "helper_sha256": self._sha(HELPER)}}
        with mock.patch.object(readiness, "HELPER_PROOFS", repinned):
            self.assertEqual(self.verify(), 0)

    def test_unicode_ordinal_feminine_suffix_is_a_go_test_root(self) -> None:
        """Go does not classify U+00AA as a lowercase letter."""
        self.edit_source(HELPER, "package single",
                         "package single\nfunc Testª(t *testing.T) {}")
        original = readiness.HELPER_PROOFS[HELPER]
        repinned = {**readiness.HELPER_PROOFS,
                    HELPER: {**original, "helper_sha256": self._sha(HELPER)}}
        with mock.patch.object(readiness, "HELPER_PROOFS", repinned):
            status, message = self.verify_output()
        self.assertNotEqual(status, 0)
        self.assertIn("helper proof source declares a Test root", message)

    def test_helper_row_rejects_any_backend_field(self) -> None:
        """PostgreSQL helper ownership has no graph-backend metadata."""
        original = self.ledger.read_text(encoding="utf-8")
        row = f"  - file: {HELPER}\n"
        start = original.index(row)
        end = original.find("  - file: ", start + len(row))
        self.assertGreater(end, start)
        section = original[start:end]
        runner = "    runner: live-postgres-readiness\n"
        self.assertIn(runner, section)
        for backend in ("neo4j", "~"):
            with self.subTest(backend=backend):
                changed = section.replace(runner, runner + f"    backends: {backend}\n", 1)
                self.ledger.write_text(original[:start] + changed + original[end:],
                                       encoding="utf-8")
                status, message = self.verify_output()
                self.assertNotEqual(status, 0)
                self.assertIn("helper row has unexpected backends", message)

    def test_consumer_call_removal_fails(self) -> None:
        self.edit_source(CONSUMER, "fixtureHelperArgs()", "[]any{}")
        status, message = self.verify_output()
        self.assertNotEqual(status, 0)
        self.assertIn(f"source changed: {CONSUMER}", message)

    def test_helper_cannot_also_be_an_executable_inventory_file(self) -> None:
        with mock.patch.dict(readiness.EXPECTED, {HELPER: ()}):
            self.assertNotEqual(self.verify(), 0)

    def test_closed_map_rejects_missing_extra_and_malformed_entries(self) -> None:
        original = readiness.HELPER_PROOFS[HELPER]
        for changed in ({}, {**readiness.HELPER_PROOFS, "go/other_live_test.go": original},
                        {**readiness.HELPER_PROOFS, HELPER: {}},
                        {**readiness.HELPER_PROOFS, HELPER: {**original, "unused": "value"}},
                        {**readiness.HELPER_PROOFS, HELPER: {**original, "helper_sha256": "invalid"}}):
            with self.subTest(changed=changed), mock.patch.object(
                    readiness, "HELPER_PROOFS", changed):
                self.assertNotEqual(self.verify(), 0)

    def test_consumer_mapping_must_name_the_enrolled_owner(self) -> None:
        original = readiness.HELPER_PROOFS[HELPER]
        cases = (
            {"consumer_file": HELPER},
            {"consumer_file": "go/internal/fixture/single/missing_live_test.go"},
            {"consumer_test": "TestUnknownLive"},
        )
        for change in cases:
            with self.subTest(change=change), mock.patch.object(
                    readiness, "HELPER_PROOFS",
                    {**readiness.HELPER_PROOFS, HELPER: {**original, **change}}):
                self.assertNotEqual(self.verify(), 0)

    def test_helper_and_consumer_row_class_runner_and_tag_fail_closed(self) -> None:
        for path in (HELPER, CONSUMER):
            for field, value in (("class", "scheduled"), ("runner", "other"),
                                 ("tag", "live_nornicdb_answer_truth")):
                with self.subTest(path=path, field=field):
                    original = self.ledger.read_text(encoding="utf-8")
                    row = f"  - file: {path}\n"
                    start = original.index(row)
                    end = original.find("  - file: ", start + len(row))
                    if end < 0:
                        end = len(original)
                    section = original[start:end]
                    changed = re.sub(rf"^    {field}: .*?$", f"    {field}: {value}",
                                     section, count=1, flags=re.MULTILINE)
                    self.assertNotEqual(section, changed)
                    self.ledger.write_text(original[:start] + changed + original[end:],
                                           encoding="utf-8")
                    self.assertNotEqual(self.verify(), 0)
                    self.ledger.write_text(original, encoding="utf-8")

    def test_package_tag_and_consumer_pin_drift_fail(self) -> None:
        for path, old, new, diagnostic in (
                (HELPER, "package single", "package other", f"source changed: {HELPER}"),
                (HELPER, "package single", "//go:build integration\npackage single",
                 f"build tag: {HELPER}"),
                (CONSUMER, "package single", "package other", f"source changed: {CONSUMER}"),
                (CONSUMER, "package single", "//go:build integration\npackage single",
                 f"build tag: {CONSUMER}")):
            with self.subTest(path=path, new=new):
                for source_path in (HELPER, CONSUMER):
                    self._restore_source(source_path)
                self.edit_source(path, old, new)
                status, message = self.verify_output()
                self.assertNotEqual(status, 0)
                self.assertIn(diagnostic, message)

    def test_missing_source_fails(self) -> None:
        (self.root / HELPER).unlink()
        status, message = self.verify_output()
        self.assertNotEqual(status, 0)
        self.assertIn(f"source unavailable: {HELPER}", message)

    def test_repeated_distinct_helper_references_are_preserved(self) -> None:
        source = ("package shared\n//eshu:readiness live-postgres-readiness\n"
                  "//eshu:readiness:reason proof\n"
                  "//eshu:readiness:env ESHU_POSTGRES_TEST_DSN\n"
                  "//eshu:readiness:helper go/a_live_test.go\n"
                  "//eshu:readiness:helper go/b_live_test.go\n"
                  "func TestProofLive(t *testing.T) {}\n")
        self.assertEqual(parse_marker("go/root_live_test.go", source)["helpers"],
                         ["go/a_live_test.go", "go/b_live_test.go"])
        with self.assertRaisesRegex(ValueError, "duplicate helper"):
            parse_marker("go/root_live_test.go", source.replace(
                "go/b_live_test.go", "go/a_live_test.go"))

    def test_shared_helper_rejects_dropped_duplicate_and_mixed_edges(self) -> None:
        original = readiness.HELPER_PROOFS[SHARED_HELPER]
        self.assertEqual(len(original["consumers"]), 3)
        for changed in (
                {**original, "consumers": original["consumers"][:-1]},
                {**original, "consumers": [original["consumers"][0]] * 3},
                {**original, "consumer_file": original["consumers"][0]["consumer_file"]},
                {**original, "consumers": [{**original["consumers"][0], "extra": "x"},
                                           *original["consumers"][1:]]},
                {**original, "consumers": [{**original["consumers"][0],
                                           "consumer_sha256": "0" * 64},
                                           *original["consumers"][1:]]},
        ):
            with self.subTest(changed=changed), mock.patch.object(
                    readiness, "HELPER_PROOFS",
                    {**readiness.HELPER_PROOFS, SHARED_HELPER: changed}):
                self.assertNotEqual(self.verify(), 0)

    def test_shared_helper_source_and_consumer_drift_fail(self) -> None:
        consumer = SHARED_CONSUMERS[0]
        for path in (SHARED_HELPER, consumer):
            with self.subTest(path=path):
                self.edit_source(path, "package shared", "package shared\n// source drift")
                status, message = self.verify_output()
                self.assertNotEqual(status, 0)
                self.assertIn(f"source changed: {path}", message)
                self._restore_source(path)

    def test_generator_rejects_missing_helper_and_edge(self) -> None:
        enrolled, bindings = scanner.collect(self.root)
        self.assertEqual(len(enrolled), 4)
        self.assertEqual(set(bindings), {HELPER, SHARED_HELPER})

        original_helper = scanner.parse_helper_marker
        with mock.patch.object(scanner, "parse_helper_marker", side_effect=lambda rel, source:
                               None if rel == SHARED_HELPER else original_helper(rel, source)):
            with self.assertRaisesRegex(ValueError, "helper membership differs"):
                scanner.collect(self.root)

        original_marker = scanner.parse_marker
        consumer = SHARED_CONSUMERS[0]

        def without_edge(rel: str, source: str) -> dict | None:
            """Seed the loss of one otherwise valid shared-helper edge."""
            marker = original_marker(rel, source)
            if rel == consumer and marker:
                marker["helpers"].remove(SHARED_HELPER)
            return marker

        with mock.patch.object(scanner, "parse_marker", side_effect=without_edge):
            with self.assertRaisesRegex(ValueError, "helper consumer edges differ"):
                scanner.collect(self.root)

        def unknown_edge(rel: str, source: str) -> dict | None:
            """Seed a reference to a helper outside the reviewed set."""
            marker = original_marker(rel, source)
            if rel == consumer and marker:
                marker["helpers"].append("go/unknown_live_test.go")
            return marker

        with mock.patch.object(scanner, "parse_marker", side_effect=unknown_edge):
            with self.assertRaisesRegex(ValueError, "unknown helper reference"):
                scanner.collect(self.root)


if __name__ == "__main__":
    unittest.main()
