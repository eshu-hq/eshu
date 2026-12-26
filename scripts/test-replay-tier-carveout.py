#!/usr/bin/env python3
"""Pin the reviewed docs-only CI carve-out across enrollment guards."""

from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))

from replay_tier_enrollment import verify_routes  # noqa: E402
from replay_tier_fixtures import copy_route_sources  # noqa: E402
from replay_tier_routes import (  # noqa: E402
    _reject_shadowed_carveout,
    workflow_negations,
    workflow_paths,
)

ROOT = Path(__file__).resolve().parent.parent


class LiveBackendDocsCarveoutTest(unittest.TestCase):
    """Pin the reviewed markdown narrowing in the live-backend fragment."""

    def test_negation_narrows_scheduling_without_touching_enrollment(self) -> None:
        fragment = (ROOT / "specs/ci-pr-workflows.d/live-backend-tests.yml").read_text()
        positives = workflow_paths(fragment, "live-backend-tests.yml")
        self.assertIn("specs/live-tests.d/**", positives)
        self.assertIn("go/**", positives)
        self.assertNotIn("**/*.md", positives)
        self.assertEqual(
            workflow_negations(fragment, "live-backend-tests.yml"), {"**/*.md"})

    def test_quoted_repo_wide_positive_is_a_positive(self) -> None:
        """A leading `*` must be quoted in YAML; the entry still counts as a positive (#12585)."""
        fragment = (ROOT / "specs/ci-pr-workflows.d/live-backend-tests.yml").read_text()
        positives = workflow_paths(fragment, "live-backend-tests.yml")
        self.assertIn("**/*.go", positives)
        self.assertNotIn("'**/*.go'", positives)
        self.assertNotIn("**/*_proof_test.go", positives)

    def test_unreviewed_quoted_positive_is_rejected(self) -> None:
        """Only the one reviewed quoted literal loads; any other is ambiguous (#12585)."""
        fragment = (ROOT / "specs/ci-pr-workflows.d/live-backend-tests.yml").read_text()
        for quoted in ("'go/**'", "'foo/bar'", "'**/*_test.go'", "'**/*_proof_test.go'"):
            with self.subTest(quoted=quoted):
                mutated = fragment.replace("  - go/**\n", f"  - {quoted}\n", 1) \
                    if quoted == "'go/**'" else fragment.replace("  jobs:\n", f"  - {quoted}\n  jobs:\n", 1)
                self.assertNotEqual(mutated, fragment)
                with self.assertRaisesRegex(ValueError, "ambiguous path sequence"):
                    workflow_paths(mutated, "live-backend-tests.yml")

    def test_unreviewed_negation_is_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            copy_route_sources(fixture)
            path = fixture / "specs/ci-pr-workflows.d/live-backend-tests.yml"
            mutated = path.read_text().replace(
                "  - '!**/*.md'\n", "  - '!**/*.yaml'\n", 1)
            self.assertNotEqual(mutated, path.read_text())
            path.write_text(mutated)
            with self.assertRaisesRegex(ValueError, "carve-out"):
                verify_routes(fixture)

    def test_md_replay_source_trips_the_carveout_pin(self) -> None:
        with self.assertRaisesRegex(ValueError, "shadows a replay source"):
            _reject_shadowed_carveout({"**/*.md"}, {"docs/proof.md"})
        _reject_shadowed_carveout({"**/*.md"}, {"scripts/verify-replay-tier.sh"})

    def test_replay_tier_fragment_still_rejects_negations(self) -> None:
        fragment = (ROOT / "specs/ci-pr-workflows.d/verify-replay-tier.yml").read_text()
        mutated = fragment.replace("  jobs:\n", "  - '!**/*.md'\n  jobs:\n", 1)
        self.assertNotEqual(mutated, fragment)
        with self.assertRaisesRegex(ValueError, "ambiguous path sequence"):
            workflow_paths(mutated, "verify-replay-tier.yml")

    def test_replay_tier_fragment_rejects_quoted_positives(self) -> None:
        fragment = (ROOT / "specs/ci-pr-workflows.d/verify-replay-tier.yml").read_text()
        mutated = fragment.replace("  jobs:\n", "  - '**/*.go'\n  jobs:\n", 1)
        self.assertNotEqual(mutated, fragment)
        with self.assertRaisesRegex(ValueError, "ambiguous path sequence"):
            workflow_paths(mutated, "verify-replay-tier.yml")


if __name__ == "__main__":
    unittest.main()
