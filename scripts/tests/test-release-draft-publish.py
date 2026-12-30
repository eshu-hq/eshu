#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Behavior tests for the draft-then-publish release flow (eshu#12715).

Runs the `run:` steps that build.yml and docker-publish.yml actually declare,
against scripts/tests/release-fake-gh.py. Needs only bash, python3, yq, jq and
coreutils, so it runs inside the pinned ci-tools image.
"""

import base64
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
FAKE_GH = ROOT / "scripts" / "tests" / "release-fake-gh.py"
BINARIES = (
    "eshu-admin-linux-x86_64",
    "eshu-admin-linux-arm64",
    "eshu-admin-macos-arm64",
    "eshu-admin-macos-x86_64",
)
BUILD_ASSETS = BINARIES + ("SHA256SUMS",)
SBOM = "eshu-image-sbom.spdx.json"
ALL_ASSETS = BUILD_ASSETS + (SBOM,)
TAG = "v9.9.9-pre-release-1"


def load_job(workflow: str, job: str) -> dict:
    """Return one parsed workflow job."""
    raw = subprocess.check_output(
        ["yq", "-o=json", f".jobs.\"{job}\"", str(ROOT / ".github/workflows" / workflow)],
        text=True,
    )
    return json.loads(raw)


def run_step(workflow: str, job: str, script: str) -> str:
    """Return the run block of the single step that calls the given script."""
    runs = [
        step["run"]
        for step in load_job(workflow, job)["steps"]
        if script in step.get("run", "")
    ]
    if len(runs) != 1:
        raise AssertionError(f"{workflow} {job}: {len(runs)} steps call {script}")
    return runs[0]


def build_files() -> dict[str, str]:
    """Return the five build asset bodies with a correct SHA256SUMS."""
    files = {name: f"binary {name}\n" for name in BINARIES}
    files["SHA256SUMS"] = "".join(
        f"{hashlib.sha256(files[n].encode()).hexdigest()}  {n}\n" for n in BINARIES
    )
    return files


class ReleaseCase(unittest.TestCase):
    """Shared fake-gh sandbox."""

    def setUp(self) -> None:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.tmp = Path(temp.name)
        self.state_path = self.tmp / "state.json"
        bin_dir = self.tmp / "bin"
        bin_dir.mkdir()
        self.sleeps = self.tmp / "sleeps"
        self.sleeps.touch()
        self.shim(bin_dir / "gh", f'exec "{sys.executable}" "{FAKE_GH}" "$@"')
        self.shim(bin_dir / "sleep", f'echo "$1" >>"{self.sleeps}"')
        self.path = f"{bin_dir}{os.pathsep}{os.environ['PATH']}"
        self.seed()

    @staticmethod
    def shim(path: Path, body: str) -> None:
        path.write_text(f"#!/usr/bin/env bash\n{body}\n", encoding="utf-8")
        path.chmod(0o755)

    def seed(self, *releases: dict, **extra: object) -> None:
        state = {"releases": list(releases), "next_id": 1000, "log": [], "list_calls": 0}
        state.update(extra)
        self.state_path.write_text(json.dumps(state), encoding="utf-8")

    def release(
        self, release_id: int, assets: dict[str, str] | None = None,
        draft: bool = True, tag: str = TAG,
    ) -> dict:
        items = [
            {
                "id": release_id * 100 + index,
                "name": name,
                "state": "uploaded",
                "data": base64.b64encode(text.encode()).decode(),
            }
            for index, (name, text) in enumerate((assets or {}).items())
        ]
        return {
            "id": release_id, "tag_name": tag, "draft": draft,
            "prerelease": True, "assets": items,
        }

    def state(self) -> dict:
        return json.loads(self.state_path.read_text(encoding="utf-8"))

    def names(self, release_id: int) -> list[str]:
        for release in self.state()["releases"]:
            if release["id"] == release_id:
                return sorted(a["name"] for a in release["assets"])
        raise AssertionError(f"no release {release_id}")

    def calls(self, *needles: str) -> list[list[str]]:
        return [c for c in self.state()["log"] if all(n in c for n in needles)]

    def mutations(self) -> list[list[str]]:
        return [c for c in self.state()["log"] if "-X" in c or c[:1] == ["release"]]

    def bash(self, command: str, tag: str = TAG, **env: str) -> subprocess.CompletedProcess:
        full_env = {
            **os.environ, "PATH": self.path, "FAKE_GH_STATE": str(self.state_path),
            "GITHUB_REF_NAME": tag, "GITHUB_REPOSITORY": "o/r", "GH_TOKEN": "x",
            **env,
        }
        return subprocess.run(
            ["bash", "-e", "-o", "pipefail", "-c", command], cwd=self.tmp,
            env=full_env, capture_output=True, text=True, timeout=300, check=False,
        )

    def assert_ok(self, result: subprocess.CompletedProcess) -> None:
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def assert_failed(self, result: subprocess.CompletedProcess, reason: str) -> None:
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn(reason, result.stderr)


class StageDraftTest(ReleaseCase):
    """build.yml Create Release: draft plus five build assets, never publish."""

    def setUp(self) -> None:
        super().setUp()
        (self.tmp / "release-assets").mkdir()
        for name, text in build_files().items():
            (self.tmp / "release-assets" / name).write_text(text, encoding="utf-8")
        (self.tmp / "scripts").symlink_to(ROOT / "scripts")

    def stage(self, tag: str = TAG) -> subprocess.CompletedProcess:
        return self.bash(run_step("build.yml", "release", "release-stage-draft.sh"), tag)

    def test_creates_prerelease_draft_with_five_assets(self) -> None:
        self.assert_ok(self.stage())
        (create,) = self.calls("release", "create")
        for flag in ("--draft", "--verify-tag", "--generate-notes", "--prerelease"):
            self.assertIn(flag, create)
        (release,) = self.state()["releases"]
        self.assertTrue(release["draft"])
        self.assertEqual(self.names(release["id"]), sorted(BUILD_ASSETS))
        self.assertEqual(self.calls("PATCH"), [])
        uploads = [c for c in self.state()["log"] if "POST" in c]
        self.assertTrue(any("name=SHA256SUMS" in part for part in uploads[-1]))

    def test_stable_tag_is_not_prerelease(self) -> None:
        self.assert_ok(self.stage("v9.9.9"))
        (create,) = self.calls("release", "create")
        self.assertNotIn("--prerelease", create)

    def test_rerun_reuses_draft_and_replaces_assets(self) -> None:
        stale = {name: "stale" for name in BUILD_ASSETS}
        self.seed(self.release(1, stale), self.release(2, tag="v0.0.1"))
        self.assert_ok(self.stage())
        self.assertEqual(self.calls("release", "create"), [])
        self.assertEqual(self.names(1), sorted(BUILD_ASSETS))
        data = [base64.b64decode(a["data"]) for a in self.state()["releases"][0]["assets"]]
        self.assertNotIn(b"stale", data)
        self.assertEqual(self.names(2), [])

    def test_more_than_one_draft_fails(self) -> None:
        self.seed(self.release(1), self.release(2))
        self.assert_failed(self.stage(), "2 draft releases")
        self.assertEqual(self.mutations(), [])

    def test_published_complete_is_noop(self) -> None:
        self.seed(self.release(1, {n: "x" for n in ALL_ASSETS}, draft=False))
        self.assert_ok(self.stage())
        self.assertEqual(self.mutations(), [])

    def test_published_incomplete_fails(self) -> None:
        self.seed(self.release(1, {n: "x" for n in BUILD_ASSETS}, draft=False))
        self.assert_failed(self.stage(), "published but incomplete")
        self.assertEqual(self.mutations(), [])

    def test_missing_local_asset_fails_before_any_change(self) -> None:
        (self.tmp / "release-assets" / "eshu-admin-macos-arm64").unlink()
        self.assert_failed(self.stage(), "eshu-admin-macos-arm64")
        self.assertEqual(self.mutations(), [])


class PublishTest(ReleaseCase):
    """docker-publish.yml attach-release-sbom: the only publisher."""

    def setUp(self) -> None:
        super().setUp()
        (self.tmp / "dist").mkdir()
        (self.tmp / "dist" / SBOM).write_text('{"spdx": true}\n', encoding="utf-8")
        (self.tmp / "scripts").symlink_to(ROOT / "scripts")

    def publish(self, **env: str) -> subprocess.CompletedProcess:
        command = run_step("docker-publish.yml", "attach-release-sbom", "release-publish.sh")
        env.setdefault("RELEASE_POLL_ATTEMPTS", "3")
        return self.bash(command, **env)

    def is_draft(self) -> bool:
        return self.state()["releases"][0]["draft"]

    def assert_not_published(self) -> None:
        self.assertEqual(self.calls("PATCH"), [])
        self.assertTrue(self.is_draft())

    def test_waits_for_build_assets_then_publishes(self) -> None:
        self.seed(
            self.release(1), appear=[{"after": 3, "release": 1, "assets": build_files()}]
        )
        self.assert_ok(self.publish(RELEASE_POLL_ATTEMPTS="5"))
        self.assertFalse(self.is_draft())
        self.assertEqual(self.names(1), sorted(ALL_ASSETS))
        log = self.state()["log"]
        patches = [i for i, call in enumerate(log) if "PATCH" in call]
        downloads = [
            i for i, c in enumerate(log) if "Accept: application/octet-stream" in c
        ]
        self.assertEqual(len(patches), 1)
        self.assertEqual(len(downloads), len(BUILD_ASSETS))
        self.assertGreater(patches[0], max(downloads))
        self.assertIn("draft=false", log[patches[0]])

    def test_stale_sbom_is_replaced(self) -> None:
        self.seed(self.release(1, {**build_files(), SBOM: "stale"}))
        self.assert_ok(self.publish())
        self.assertFalse(self.is_draft())

    def test_transient_list_failure_is_retried(self) -> None:
        self.seed(self.release(1, build_files()), fail_lists=1)
        self.assert_ok(self.publish())
        self.assertFalse(self.is_draft())

    def test_times_out_without_all_build_assets(self) -> None:
        files = build_files()
        del files["SHA256SUMS"]
        self.seed(self.release(1, files))
        self.assert_failed(self.publish(), "timed out")
        self.assert_not_published()
        self.assertNotIn(SBOM, self.names(1))

    def test_default_poll_budget_is_thirty_minutes(self) -> None:
        self.seed()
        command = run_step("docker-publish.yml", "attach-release-sbom", "release-publish.sh")
        self.assert_failed(self.bash(command), "timed out")
        waited = sum(int(line) for line in self.sleeps.read_text().split())
        self.assertGreaterEqual(waited, 1800 - 10)

    def test_more_than_one_draft_fails(self) -> None:
        self.seed(self.release(1, build_files()), self.release(2))
        self.assert_failed(self.publish(), "2 draft releases")
        self.assertEqual(self.mutations(), [])

    def test_extra_asset_is_refused(self) -> None:
        self.seed(self.release(1, {**build_files(), "surprise.bin": "x"}))
        self.assert_failed(self.publish(), "surprise.bin")
        self.assert_not_published()

    def test_missing_sbom_after_upload_is_refused(self) -> None:
        self.seed(self.release(1, build_files()), drop_uploads=[SBOM])
        self.assert_failed(self.publish(), "exactly")
        self.assert_not_published()

    def test_checksum_mismatch_is_refused(self) -> None:
        files = build_files()
        files["eshu-admin-linux-arm64"] = "tampered"
        self.seed(self.release(1, files))
        self.assert_failed(self.publish(), "checksum verification failed")
        self.assert_not_published()

    def test_sums_missing_a_binary_is_refused(self) -> None:
        files = build_files()
        files["SHA256SUMS"] = "".join(files["SHA256SUMS"].splitlines(True)[1:])
        self.seed(self.release(1, files))
        self.assert_failed(self.publish(), "SHA256SUMS must list exactly")
        self.assert_not_published()

    def test_asset_replaced_during_verification_is_refused(self) -> None:
        self.seed(self.release(1, build_files()), replace_after_download="SHA256SUMS")
        self.assert_failed(self.publish(), "changed during verification")
        self.assert_not_published()

    def test_published_complete_is_noop(self) -> None:
        self.seed(self.release(1, {n: "x" for n in ALL_ASSETS}, draft=False))
        self.assert_ok(self.publish())
        self.assertEqual(self.mutations(), [])

    def test_published_incomplete_fails(self) -> None:
        self.seed(self.release(1, build_files(), draft=False))
        self.assert_failed(self.publish(), "published but incomplete")
        self.assertEqual(self.mutations(), [])


class WorkflowWiringTest(unittest.TestCase):
    """Job settings the behavior tests cannot see."""

    def assert_checkout(self, job: dict) -> None:
        first = job["steps"][0]
        self.assertTrue(first.get("uses", "").startswith("actions/checkout@"))
        self.assertIs(first["with"]["persist-credentials"], False)

    def test_build_release_job(self) -> None:
        job = load_job("build.yml", "release")
        self.assert_checkout(job)
        self.assertNotIn("action-gh-release", json.dumps(job))

    def test_publisher_job(self) -> None:
        job = load_job("docker-publish.yml", "attach-release-sbom")
        self.assert_checkout(job)
        self.assertEqual(
            job["concurrency"],
            {"group": "release-publish-${{ github.ref_name }}", "cancel-in-progress": False},
        )
        self.assertGreaterEqual(job["timeout-minutes"], 45)


if __name__ == "__main__":
    unittest.main()
