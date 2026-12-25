#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq

"""Regression test for eshu#12704 (build.yml Create Release transitive skip).

Parses workflow YAML via `yq -o=json` + stdlib `json` (no PyYAML dependency,
so it runs inside the pinned `ci-tools` image) and evaluates GitHub Actions
job `if:` expressions through scripts/lib/gha_if_eval.py.

The expression parser/evaluator lives in scripts/lib/gha_if_eval.py, split by
responsibility to keep both files under the 500-line tooling cap.
"""

from pathlib import Path
import json
import re
import subprocess
import sys

REPO_ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO_ROOT / "scripts" / "lib"))

from gha_if_eval import eval_job_if, normalize_needs  # noqa: E402


def load_yaml_via_yq(path: Path) -> dict:
    raw = subprocess.check_output(["yq", "-o=json", ".", str(path)], text=True)
    return json.loads(raw)


def verify_build_workflow(doc: dict, label: str) -> list[str]:
    jobs = doc["jobs"]
    errors: list[str] = []

    tag_gh = {
        "event_name": "push",
        "ref": "refs/tags/v0.0.3-pre-release-20",
        "ref_type": "tag",
    }
    main_gh = {"event_name": "push", "ref": "refs/heads/main", "ref_type": "branch"}
    pr_gh = {"event_name": "pull_request", "ref": "refs/pull/1/merge", "ref_type": "branch"}

    # 1. Tag push: changes skips -> build MUST run -> release MUST run when build succeeds.
    if eval_job_if(jobs, "changes", tag_gh, {}, {}):
        errors.append(f"{label}: expected changes to skip on tag push")
    if not eval_job_if(jobs, "build", tag_gh, {}, {"changes": "skipped"}):
        errors.append(f"{label}: build skipped on tag push when changes was skipped")
    if not eval_job_if(
        jobs, "release", tag_gh, {}, {"changes": "skipped", "build": "success"}
    ):
        errors.append(
            f"{label}: release skipped on tag push when changes skipped and build succeeded"
        )

    # 2. Tag push: release MUST skip when build fails, skips, cancels, or run is cancelled.
    for build_res in ("failure", "skipped", "cancelled"):
        if eval_job_if(
            jobs, "release", tag_gh, {}, {"changes": "skipped", "build": build_res}
        ):
            errors.append(f"{label}: release ran on tag push with build={build_res}")
    if eval_job_if(
        jobs,
        "release",
        tag_gh,
        {},
        {"changes": "skipped", "build": "success"},
        cancelled=True,
    ):
        errors.append(f"{label}: release ran when workflow was cancelled")
    if eval_job_if(
        jobs, "build", tag_gh, {}, {"changes": "skipped"}, cancelled=True
    ):
        errors.append(f"{label}: build ran when workflow was cancelled")

    # 3. push: main MUST never run release.
    if eval_job_if(
        jobs, "release", main_gh, {}, {"changes": "success", "build": "success"}
    ):
        errors.append(f"{label}: release ran on push: main")

    # 4. pull_request MUST never run release (even if plan_jobs includes 'release').
    for plan in ('["build"]', '["build","release"]'):
        if eval_job_if(
            jobs,
            "release",
            pr_gh,
            {"plan_jobs": plan},
            {"changes": "skipped", "build": "success"},
        ):
            errors.append(f"{label}: release ran on pull_request with plan_jobs={plan}")

    return errors


def verify_sibling_tag_workflows() -> list[str]:
    errors: list[str] = []
    tag_gh = {
        "event_name": "push",
        "ref": "refs/tags/v0.0.3-pre-release-20",
        "ref_type": "tag",
    }

    dp = load_yaml_via_yq(REPO_ROOT / ".github" / "workflows" / "docker-publish.yml")
    dp_jobs = dp["jobs"]
    if not eval_job_if(dp_jobs, "changes", tag_gh, {}, {}):
        errors.append("docker-publish.yml: changes skipped on tag push")
    # eshu#12181: the release-approval gate runs on v* tag pushes and on
    # workflow_dispatch runs targeting a v* tag with mode=release, and every
    # publish job needs it.
    if "release-approval" not in dp_jobs:
        errors.append("docker-publish.yml: missing release-approval job")
    elif not eval_job_if(dp_jobs, "release-approval", tag_gh, {}, {}):
        errors.append("docker-publish.yml: release-approval skipped on tag push")
    # The gate is only real when it requests the release-publish
    # environment: without it no human approval is required (false green).
    if dp_jobs.get("release-approval", {}).get("environment") != "release-publish":
        errors.append("docker-publish.yml: release-approval does not request the release-publish environment")
    for gated in (
        "build-and-push-image",
        "build-and-push-mock-images",
        "build-and-push-console-image",
        "promote-moving-tags",
        "attach-release-sbom",
    ):
        if "release-approval" not in normalize_needs(dp_jobs[gated].get("needs")):
            errors.append(f"docker-publish.yml: {gated} does not need release-approval")
    dp_out = {"changes": {"image": "true", "mocks": "true", "console": "true", "satellites": "true"}}
    approved = {"changes": "success", "release-approval": "success"}
    if not eval_job_if(
        dp_jobs, "build-and-push-image", tag_gh, {}, approved, outputs=dp_out
    ):
        errors.append("docker-publish.yml: build-and-push-image skipped on approved tag push")
    for job in ("build-and-push-mock-images", "build-and-push-console-image"):
        if not eval_job_if(dp_jobs, job, tag_gh, {}, approved, outputs=dp_out):
            errors.append(f"docker-publish.yml: {job} skipped on approved tag push")
    if not eval_job_if(
        dp_jobs,
        "attach-release-sbom",
        tag_gh,
        {},
        {**approved, "build-and-push-image": "success"},
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: attach-release-sbom skipped on approved tag push")
    # A rejected or cancelled approval fails every publish job closed.
    for gate_res in ("failure", "cancelled"):
        denied = {"changes": "success", "release-approval": gate_res}
        for job, priors in (
            ("build-and-push-image", denied),
            ("build-and-push-mock-images", denied),
            ("build-and-push-console-image", denied),
            ("attach-release-sbom", {**denied, "build-and-push-image": "success"}),
        ):
            if eval_job_if(dp_jobs, job, tag_gh, {}, priors, outputs=dp_out):
                errors.append(
                    f"docker-publish.yml: {job} ran on tag push"
                    f" with release-approval={gate_res}"
                )
    # A failed image build keeps the release publisher skipped (!failure() arm).
    if eval_job_if(
        dp_jobs,
        "attach-release-sbom",
        tag_gh,
        {},
        {**approved, "build-and-push-image": "failure"},
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: attach-release-sbom ran on tag push with a failed image build")
    # A skipped image build also keeps the release publisher skipped: the
    # explicit needs.build-and-push-image.result == 'success' arm fails closed
    # where !failure() alone would pass (a skip is not a failure).
    if eval_job_if(
        dp_jobs,
        "attach-release-sbom",
        tag_gh,
        {},
        {**approved, "build-and-push-image": "skipped"},
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: attach-release-sbom ran on tag push with a skipped image build")
    # workflow_dispatch mode=release: the gate skips and non-tag runs proceed.
    dispatch_gh = {
        "event_name": "workflow_dispatch",
        "ref": "refs/heads/main",
        "ref_type": "branch",
    }
    if "release-approval" in dp_jobs and eval_job_if(
        dp_jobs, "release-approval", dispatch_gh, {"mode": "release"}, {}
    ):
        errors.append("docker-publish.yml: release-approval ran on non-tag workflow_dispatch")
    if not eval_job_if(
        dp_jobs,
        "build-and-push-image",
        dispatch_gh,
        {"mode": "release"},
        {"changes": "success", "release-approval": "skipped"},
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: build-and-push-image skipped on dispatch when the gate skipped")
    # workflow_dispatch targeting a v* tag with mode=release is a tag
    # release: the gate runs and publishes wait for approval.
    tag_dispatch_gh = {
        "event_name": "workflow_dispatch",
        "ref": "refs/tags/v0.9.0",
        "ref_type": "tag",
    }
    if not eval_job_if(
        dp_jobs, "release-approval", tag_dispatch_gh, {"mode": "release"}, {}
    ):
        errors.append("docker-publish.yml: release-approval skipped on tag workflow_dispatch mode=release")
    if eval_job_if(
        dp_jobs, "release-approval", tag_dispatch_gh, {"mode": "ci-mirrors-publish"}, {}
    ):
        errors.append("docker-publish.yml: release-approval ran on tag workflow_dispatch mirror mode")
    if not eval_job_if(
        dp_jobs,
        "build-and-push-image",
        tag_dispatch_gh,
        {"mode": "release"},
        approved,
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: build-and-push-image skipped on approved tag dispatch")
    if eval_job_if(
        dp_jobs,
        "build-and-push-image",
        tag_dispatch_gh,
        {"mode": "release"},
        {"changes": "success", "release-approval": "failure"},
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: build-and-push-image ran on tag dispatch with release-approval=failure")
    # Non-tag dispatch: verify-reproducibility must not transitively skip via
    # the skipped gate (a transitive upstream through build-and-push-image);
    # its explicit status functions defeat the implicit success() wrap.
    repro_priors = {
        "changes": "success",
        "release-approval": "skipped",
        "build-and-push-image": "success",
    }
    if not eval_job_if(
        dp_jobs,
        "verify-reproducibility",
        dispatch_gh,
        {"mode": "release"},
        repro_priors,
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: verify-reproducibility skipped on dispatch when the image build succeeded")
    if eval_job_if(
        dp_jobs,
        "verify-reproducibility",
        dispatch_gh,
        {"mode": "release"},
        {**repro_priors, "build-and-push-image": "failure"},
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: verify-reproducibility ran on dispatch with a failed image build")
    if eval_job_if(
        dp_jobs,
        "promote-moving-tags",
        tag_gh,
        {},
        {**approved, "build-and-push-image": "success"},
        outputs=dp_out,
    ):
        errors.append("docker-publish.yml: promote-moving-tags ran on tag push")

    sec = load_yaml_via_yq(REPO_ROOT / ".github" / "workflows" / "security-scan.yml")
    sec_jobs = sec["jobs"]
    if not eval_job_if(sec_jobs, "changes", tag_gh, {}, {}):
        errors.append("security-scan.yml: changes skipped on tag push")
    for j in ("govulncheck", "gosec"):
        if not eval_job_if(sec_jobs, j, tag_gh, {}, {"changes": "success"}):
            errors.append(f"security-scan.yml: {j} skipped on tag push")
    return errors


def verify_build_never_publishes(text: str, label: str) -> list[str]:
    """eshu#12715: build.yml only stages a draft; docker-publish.yml publishes."""
    errors: list[str] = []
    for pattern in (r"draft\s*:\s*false", r"--draft=false", r"\bdraft=false", r"action-gh-release"):
        if re.search(pattern, text):
            errors.append(f"{label}: build.yml must never publish a release ({pattern})")
    return errors


def run_publish_controls(build_text: str) -> list[str]:
    errors: list[str] = []
    for seeded in ("draft: false", "gh release edit v1 --draft=false", "-F draft=false"):
        if not verify_build_never_publishes(f"{build_text}\n{seeded}\n", "neg-publish"):
            errors.append(f"negative control ({seeded!r} in build.yml) unexpectedly passed")
    return errors


def run_negative_controls(build_doc: dict) -> list[str]:
    errors: list[str] = []

    def clone_with(job: str, new_if: str) -> dict:
        c = json.loads(json.dumps(build_doc))
        c["jobs"][job]["if"] = new_if
        return c

    # (a) Pre-fix build.yml release `if:` (no status function) MUST fail.
    prefixed = clone_with(
        "release",
        "${{ (github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'release')) && (startsWith(github.ref, 'refs/tags/v')) }}",
    )
    if not verify_build_workflow(prefixed, "neg-prefix"):
        errors.append("negative control (pre-fix release if) unexpectedly passed")

    # (b) Dropping !cancelled() on middle link `build` MUST fail.
    bad_build = clone_with(
        "build",
        "${{ (github.event_name == 'push' && github.ref_type == 'tag') }}",
    )
    if not verify_build_workflow(bad_build, "neg-middle-link"):
        errors.append("negative control (middle link build missing status fn) unexpectedly passed")

    # (c) Inverting needs.build.result == 'success' MUST fail.
    inverted = clone_with(
        "release",
        "${{ !cancelled() && !(needs.build.result == 'success') && (github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'release')) && startsWith(github.ref, 'refs/tags/v') }}",
    )
    if not verify_build_workflow(inverted, "neg-inverted"):
        errors.append("negative control (inverted build result) unexpectedly passed")

    # (d) Whitespace/equivalent form (`needs.build.result=='success'`, `cancelled() == false`) MUST pass.
    reformatted = clone_with(
        "release",
        "${{ cancelled() == false && needs.build.result=='success' && (github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'release')) && startsWith(github.ref, 'refs/tags/v') }}",
    )
    ref_errs = verify_build_workflow(reformatted, "pos-reformatted")
    if ref_errs:
        errors.append(f"positive whitespace/equivalent control failed: {ref_errs}")

    return errors


def run_gate_negative_control() -> list[str]:
    """eshu#12181: an ungated publish job must run on a tag push, so the
    sibling denied-approval checks above bite instead of passing vacuously."""
    errors: list[str] = []
    doc = load_yaml_via_yq(REPO_ROOT / ".github" / "workflows" / "docker-publish.yml")
    jobs = json.loads(json.dumps(doc["jobs"]))
    jobs["build-and-push-image"]["needs"] = ["changes"]
    jobs["build-and-push-image"]["if"] = (
        "${{ github.event_name != 'pull_request' && "
        "(github.event_name != 'workflow_dispatch' || inputs.mode == 'release') && "
        "needs.changes.outputs.image == 'true' }}"
    )
    tag_gh = {
        "event_name": "push",
        "ref": "refs/tags/v0.0.3-pre-release-20",
        "ref_type": "tag",
    }
    if not eval_job_if(
        jobs,
        "build-and-push-image",
        tag_gh,
        {},
        {"changes": "success"},
        outputs={"changes": {"image": "true"}},
    ):
        errors.append("negative control (ungated publish job) unexpectedly skipped on tag push")
    return errors


def main() -> int:
    build_path = REPO_ROOT / ".github" / "workflows" / "build.yml"
    build_doc = load_yaml_via_yq(build_path)
    build_text = build_path.read_text(encoding="utf-8")
    errs = (
        verify_build_workflow(build_doc, "build.yml")
        + verify_sibling_tag_workflows()
        + run_negative_controls(build_doc)
        + run_gate_negative_control()
        + verify_build_never_publishes(build_text, "build.yml")
        + run_publish_controls(build_text)
    )
    if errs:
        for e in errs:
            print(f"FAIL: {e}", file=sys.stderr)
        return 1
    print(
        "PASS: test-build-release-transitive-skip "
        "(build.yml DAG, docker-publish.yml approval gate, security-scan.yml,"
        " negative+equivalent controls)"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
