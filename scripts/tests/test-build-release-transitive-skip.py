#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq

"""Regression tests for eshu#12704, eshu#12715, and eshu#12181.

Parses workflow YAML via `yq -o=json` + stdlib `json` (no PyYAML dependency,
so it runs inside the pinned `ci-tools` image) and evaluates GitHub Actions
job `if:` expressions with real implicit-`success()` semantics: an `if:`
without an explicit status-check function (`success()`, `failure()`,
`cancelled()`, `always()`) is implicitly wrapped with `success()`, which is
false whenever ANY transitive upstream job in `needs` was skipped.

Covers build.yml's Create Release DAG, docker-publish.yml's release-publish
approval gate over ANY tag ref (tag push or workflow_dispatch with
mode=release, including bare-semver tags like refs/tags/1.2.3), and
security-scan.yml tag runs, plus negative and equivalent controls. The
job-matrix assertions are table-driven (one row per case) to hold this file
under the 500-line tooling cap.
"""

from pathlib import Path
import json
import re
import subprocess
import sys

REPO_ROOT = Path(__file__).resolve().parents[2]
_TOKEN_RE = re.compile(
    r"\s*(?:('(?:[^']|'')*')|(==|!=|&&|\|\||!|\(|\)|\[|\]|,)|([A-Za-z_][A-Za-z0-9_.-]*))"
)


def normalize_needs(raw) -> list[str]:
    if raw is None:
        return []
    if isinstance(raw, str):
        return [raw]
    if isinstance(raw, list):
        return [str(x) for x in raw]
    raise AssertionError(f"unexpected needs shape: {raw!r}")


def strip_expr_wrapper(expr: str) -> str:
    s = expr.strip()
    if s.startswith("${{") and s.endswith("}}"):
        return s[3:-2].strip()
    return s


def has_status_function(expr: str) -> bool:
    return bool(re.search(r"\b(?:success|failure|cancelled|always)\s*\(", expr))


def tokenize(expr: str) -> list[tuple[str, str]]:
    tokens: list[tuple[str, str]] = []
    pos = 0
    while pos < len(expr):
        m = _TOKEN_RE.match(expr, pos)
        if not m:
            raise ValueError(f"unexpected token at {pos}: {expr[pos:pos+30]!r}")
        if m.group(1) is not None:
            tokens.append(("STR", m.group(1)[1:-1].replace("''", "'")))
        elif m.group(2) is not None:
            tokens.append(("OP", m.group(2)))
        else:
            tokens.append(("ID", m.group(3)))
        pos = m.end()
    return tokens


class _Parser:
    def __init__(self, tokens: list[tuple[str, str]], env: dict):
        self.tokens, self.pos, self.env = tokens, 0, env

    def peek(self):
        return self.tokens[self.pos] if self.pos < len(self.tokens) else None

    def take(self, kind=None, val=None):
        tok = self.peek()
        if tok is None or (kind and tok[0] != kind) or (val and tok[1] != val):
            raise ValueError(f"expected {(kind, val)}, got {tok}")
        self.pos += 1
        return tok

    def parse(self):
        val = self.parse_or()
        if self.peek() is not None:
            raise ValueError(f"trailing token: {self.peek()}")
        return val

    def parse_or(self):
        left = self.parse_and()
        while self.peek() == ("OP", "||"):
            self.take("OP", "||")
            right = self.parse_and()
            left = left if bool(left) else right
        return left

    def parse_and(self):
        left = self.parse_eq()
        while self.peek() == ("OP", "&&"):
            self.take("OP", "&&")
            right = self.parse_eq()
            left = right if bool(left) else left
        return left

    def parse_eq(self):
        left = self.parse_unary()
        while self.peek() in (("OP", "=="), ("OP", "!=")):
            _, op = self.take("OP")
            right = self.parse_unary()
            left = (left == right) if op == "==" else (left != right)
        return left

    def parse_unary(self):
        if self.peek() == ("OP", "!"):
            self.take("OP", "!")
            return not bool(self.parse_unary())
        return self.parse_primary()

    def parse_primary(self):
        tok = self.peek()
        if tok == ("OP", "("):
            self.take("OP", "(")
            val = self.parse_or()
            self.take("OP", ")")
        elif tok and tok[0] == "STR":
            val = self.take("STR")[1]
        elif tok and tok[0] == "ID":
            ident = self.take("ID")[1]
            if self.peek() == ("OP", "("):
                self.take("OP", "(")
                args = []
                if self.peek() != ("OP", ")"):
                    args.append(self.parse_or())
                    while self.peek() == ("OP", ","):
                        self.take("OP", ",")
                        args.append(self.parse_or())
                self.take("OP", ")")
                val = self.call(ident, args)
            elif ident == "true":
                val = True
            elif ident == "false":
                val = False
            elif ident == "null":
                val = None
            else:
                val = self.lookup(ident)
        else:
            raise ValueError(f"unexpected primary: {tok}")
        while self.peek() == ("OP", "["):
            self.take("OP", "[")
            key = self.parse_or()
            self.take("OP", "]")
            val = val.get(key, "") if isinstance(val, dict) else ""
        return val

    def lookup(self, dotted: str):
        cur = self.env
        for part in dotted.split("."):
            if isinstance(cur, dict) and part in cur:
                cur = cur[part]
            else:
                return ""
        return cur

    def call(self, name: str, args: list):
        fn, env = name.lower(), self.env
        if fn == "cancelled":
            return bool(env["_cancelled"])
        if fn == "always":
            return True
        if fn == "success":
            return bool(env["_implicit_success"])
        if fn == "failure":
            return bool(env["_any_failed"])
        if fn == "startswith":
            return str(args[0]).startswith(str(args[1]))
        if fn == "fromjson":
            return json.loads(str(args[0]))
        if fn == "contains":
            hay, needle = args[0], args[1]
            if isinstance(hay, list):
                return needle in hay
            return str(needle).lower() in str(hay).lower()
        raise ValueError(f"unsupported function: {name}")


def eval_job_if(jobs: dict, job_name: str, github: dict, inputs: dict,
                prior_results: dict[str, str], outputs: dict[str, dict] | None = None,
                cancelled: bool = False) -> bool:
    """Evaluate a job's `if:` using GitHub Actions implicit-success semantics."""
    cfg = jobs[job_name]
    # Collect all transitive upstream ancestors in the needs graph.
    ancestors: set[str] = set()
    stack = list(normalize_needs(cfg.get("needs")))
    while stack:
        cur = stack.pop()
        if cur in ancestors or cur not in jobs:
            continue
        ancestors.add(cur)
        stack.extend(normalize_needs(jobs[cur].get("needs")))
    results = [prior_results[a] for a in ancestors]
    implicit_success = (not cancelled) and all(r == "success" for r in results)
    any_failed = any(r == "failure" for r in results)
    raw_if = cfg.get("if")
    if raw_if is None:
        return implicit_success
    expr = strip_expr_wrapper(str(raw_if))
    if not has_status_function(expr) and not implicit_success:
        return False
    needs_ctx = {d: {"result": prior_results[d], "outputs": (outputs or {}).get(d, {})}
                 for d in normalize_needs(cfg.get("needs"))}
    env = {"github": github, "inputs": inputs, "needs": needs_ctx, "_cancelled": cancelled,
           "_implicit_success": implicit_success, "_any_failed": any_failed}
    return bool(_Parser(tokenize(expr), env).parse())


def load_yaml_via_yq(path: Path) -> dict:
    raw = subprocess.check_output(["yq", "-o=json", ".", str(path)], text=True)
    return json.loads(raw)


def _gh(event: str, ref: str) -> dict:
    return {"event_name": event, "ref": ref,
            "ref_type": "tag" if ref.startswith("refs/tags/") else "branch"}


def expect(errs: list[str], jobs: dict, job: str, gh: dict, inputs: dict,
           priors: dict[str, str], want: bool, msg: str,
           outputs: dict[str, dict] | None = None, cancelled: bool = False) -> None:
    """Append msg unless job's evaluated run/skip decision equals want."""
    got = eval_job_if(jobs, job, gh, inputs, priors, outputs=outputs, cancelled=cancelled)
    if got != want:
        errs.append(msg)


def verify_build_workflow(doc: dict, label: str) -> list[str]:
    jobs = doc["jobs"]
    errs: list[str] = []
    tag = _gh("push", "refs/tags/v0.0.3-pre-release-20")
    main = _gh("push", "refs/heads/main")
    pr = _gh("pull_request", "refs/pull/1/merge")
    # 1. Tag push: build-changes skips -> build MUST run -> release MUST run when build succeeds.
    expect(errs, jobs, "build-changes", tag, {}, {"pr-plan": "success"}, False,
           f"{label}: expected build-changes to skip on tag push")
    expect(errs, jobs, "build", tag, {}, {"pr-plan": "success", "build-changes": "skipped"}, True,
           f"{label}: build skipped on tag push when build-changes was skipped")
    expect(errs, jobs, "release", tag, {}, {"pr-plan": "success", "build-changes": "skipped", "build": "success"}, True,
           f"{label}: release skipped on tag push when build-changes skipped and build succeeded")
    # 2. Tag push: release MUST skip when build fails, skips, cancels, or run is cancelled.
    for res in ("failure", "skipped", "cancelled"):
        expect(errs, jobs, "release", tag, {}, {"pr-plan": "success", "build-changes": "skipped", "build": res}, False,
               f"{label}: release ran on tag push with build={res}")
    ok = {"pr-plan": "success", "build-changes": "skipped", "build": "success"}
    expect(errs, jobs, "release", tag, {}, ok, False,
           f"{label}: release ran when workflow was cancelled", cancelled=True)
    expect(errs, jobs, "build", tag, {}, {"pr-plan": "success", "build-changes": "skipped"}, False,
           f"{label}: build ran when workflow was cancelled", cancelled=True)
    # 3. push: main MUST never run release.
    expect(errs, jobs, "release", main, {}, {"pr-plan": "success", "build-changes": "success", "build": "success"}, False,
           f"{label}: release ran on push: main")
    # 4. pull_request MUST never run release (even if plan_jobs includes 'release').
    for plan in ('{"ci.yml":["build"]}', '{"ci.yml":["build","release"]}'):
        expect(errs, jobs, "release", pr, {},
               {"pr-plan": "success", "build-changes": "skipped", "build": "success"}, False,
               f"{label}: release ran on pull_request with plan_jobs={plan}",
               outputs={"pr-plan": {"jobs": plan}})
    return errs


def verify_sibling_tag_workflows() -> list[str]:
    errs: list[str] = []
    tag = _gh("push", "refs/tags/v0.0.3-pre-release-20")
    dp = load_yaml_via_yq(REPO_ROOT / ".github" / "workflows" / "docker-publish.yml")["jobs"]
    expect(errs, dp, "changes", tag, {}, {}, True,
           "docker-publish.yml: changes skipped on tag push")
    # eshu#12181: the release-approval gate runs on tag pushes and on
    # workflow_dispatch runs targeting a tag with mode=release, and every
    # publish job needs it.
    if "release-approval" not in dp:
        errs.append("docker-publish.yml: missing release-approval job")
    else:
        expect(errs, dp, "release-approval", tag, {}, {}, True,
               "docker-publish.yml: release-approval skipped on tag push")
    # The gate is only real when it requests the release-publish
    # environment: without it no human approval is required (false green).
    if dp.get("release-approval", {}).get("environment") != "release-publish":
        errs.append("docker-publish.yml: release-approval does not request the release-publish environment")
    for gated in ("build-and-push-image",
                  "promote-moving-tags", "attach-release-sbom"):
        if "release-approval" not in normalize_needs(dp[gated].get("needs")):
            errs.append(f"docker-publish.yml: {gated} does not need release-approval")
    out = {"changes": {"image": "true"}}
    approved = {"changes": "success", "release-approval": "success"}
    # Approved tag push: every publish lane runs (table: job, priors, message).
    ok_sbom = {**approved, "build-and-push-image": "success"}
    for job, priors, msg in (
        ("build-and-push-image", approved,
         "docker-publish.yml: build-and-push-image skipped on approved tag push"),
        ("attach-release-sbom", ok_sbom,
         "docker-publish.yml: attach-release-sbom skipped on approved tag push"),
    ):
        expect(errs, dp, job, tag, {}, priors, True, msg, outputs=out)
    # A rejected or cancelled approval fails every publish job closed.
    for gate_res in ("failure", "cancelled"):
        denied = {"changes": "success", "release-approval": gate_res}
        denied_sbom = {**denied, "build-and-push-image": "success"}
        for job, priors in (("build-and-push-image", denied),
                            ("attach-release-sbom", denied_sbom)):
            expect(errs, dp, job, tag, {}, priors, False,
                   f"docker-publish.yml: {job} ran on tag push with release-approval={gate_res}",
                   outputs=out)
    # A failed or skipped image build keeps the release publisher skipped: the
    # explicit needs.build-and-push-image.result == 'success' arm fails closed
    # where !failure() alone would pass (a skip is not a failure).
    for res, msg in (
        ("failure", "docker-publish.yml: attach-release-sbom ran on tag push with a failed image build"),
        ("skipped", "docker-publish.yml: attach-release-sbom ran on tag push with a skipped image build"),
    ):
        expect(errs, dp, "attach-release-sbom", tag, {},
               {**approved, "build-and-push-image": res}, False, msg, outputs=out)
    # workflow_dispatch mode=release: the gate skips and non-tag runs proceed.
    br = _gh("workflow_dispatch", "refs/heads/main")
    if "release-approval" in dp:
        expect(errs, dp, "release-approval", br, {"mode": "release"}, {}, False,
               "docker-publish.yml: release-approval ran on non-tag workflow_dispatch")
    skipped_gate = {"changes": "success", "release-approval": "skipped"}
    expect(errs, dp, "build-and-push-image", br, {"mode": "release"}, skipped_gate, True,
           "docker-publish.yml: build-and-push-image skipped on dispatch when the gate skipped",
           outputs=out)
    # workflow_dispatch targeting a v* tag with mode=release is a tag
    # release: the gate runs and publishes wait for approval.
    v_dispatch = _gh("workflow_dispatch", "refs/tags/v0.9.0")
    expect(errs, dp, "release-approval", v_dispatch, {"mode": "release"}, {}, True,
           "docker-publish.yml: release-approval skipped on tag workflow_dispatch mode=release")
    expect(errs, dp, "release-approval", v_dispatch, {"mode": "ci-mirrors-publish"}, {}, False,
           "docker-publish.yml: release-approval ran on tag workflow_dispatch mirror mode")
    expect(errs, dp, "build-and-push-image", v_dispatch, {"mode": "release"}, approved, True,
           "docker-publish.yml: build-and-push-image skipped on approved tag dispatch", outputs=out)
    expect(errs, dp, "build-and-push-image", v_dispatch, {"mode": "release"},
           {"changes": "success", "release-approval": "failure"}, False,
           "docker-publish.yml: build-and-push-image ran on tag dispatch with release-approval=failure",
           outputs=out)
    # eshu#12181 N2: a bare-semver tag dispatch (refs/tags/1.2.3) is also a
    # tag release: the gate runs, approval unblocks publishes, and a rejection
    # fails them closed.
    bare = _gh("workflow_dispatch", "refs/tags/1.2.3")
    expect(errs, dp, "release-approval", bare, {"mode": "release"}, {}, True,
           "docker-publish.yml: release-approval skipped on bare-tag workflow_dispatch mode=release")
    expect(errs, dp, "build-and-push-image", bare, {"mode": "release"}, approved, True,
           "docker-publish.yml: build-and-push-image skipped on approved bare-tag dispatch", outputs=out)
    expect(errs, dp, "build-and-push-image", bare, {"mode": "release"},
           {"changes": "success", "release-approval": "failure"}, False,
           "docker-publish.yml: build-and-push-image ran on bare-tag dispatch with release-approval=failure",
           outputs=out)
    expect(errs, dp, "attach-release-sbom", bare, {"mode": "release"},
           {"changes": "success", "release-approval": "failure", "build-and-push-image": "success"},
           False, "docker-publish.yml: attach-release-sbom ran on bare-tag dispatch"
           " with release-approval=failure", outputs=out)
    # Non-tag dispatch: verify-reproducibility must not transitively skip via
    # the skipped gate (a transitive upstream through build-and-push-image);
    # its explicit status functions defeat the implicit success() wrap.
    repro = {"changes": "success", "release-approval": "skipped", "build-and-push-image": "success"}
    expect(errs, dp, "verify-reproducibility", br, {"mode": "release"}, repro, True,
           "docker-publish.yml: verify-reproducibility skipped on dispatch when the image build succeeded",
           outputs=out)
    expect(errs, dp, "verify-reproducibility", br, {"mode": "release"},
           {**repro, "build-and-push-image": "failure"}, False,
           "docker-publish.yml: verify-reproducibility ran on dispatch with a failed image build",
           outputs=out)
    expect(errs, dp, "promote-moving-tags", tag, {},
           {**approved, "build-and-push-image": "success"}, False,
           "docker-publish.yml: promote-moving-tags ran on tag push", outputs=out)
    sec = load_yaml_via_yq(REPO_ROOT / ".github" / "workflows" / "security.yml")["jobs"]
    expect(errs, sec, "changes", tag, {}, {}, True,
           "security.yml: changes skipped on tag push")
    for job in ("govulncheck", "gosec"):
        expect(errs, sec, job, tag, {}, {"changes": "success"}, True,
               f"security.yml: {job} skipped on tag push")
    return errs


def verify_build_never_publishes(text: str, label: str) -> list[str]:
    """eshu#12715: build.yml only stages a draft; docker-publish.yml publishes."""
    errs: list[str] = []
    for pattern in (r"draft\s*:\s*false", r"--draft=false", r"\bdraft=false", r"action-gh-release"):
        if re.search(pattern, text):
            errs.append(f"{label}: build.yml must never publish a release ({pattern})")
    return errs


def run_publish_controls(build_text: str) -> list[str]:
    errs: list[str] = []
    for seeded in ("draft: false", "gh release edit v1 --draft=false", "-F draft=false"):
        if not verify_build_never_publishes(f"{build_text}\n{seeded}\n", "neg-publish"):
            errs.append(f"negative control ({seeded!r} in build.yml) unexpectedly passed")
    return errs


def run_negative_controls(build_doc: dict) -> list[str]:
    errs: list[str] = []

    def clone_with(job: str, new_if: str) -> dict:
        c = json.loads(json.dumps(build_doc))
        c["jobs"][job]["if"] = new_if
        return c

    # (a) Pre-fix build.yml release `if:` (no status function) MUST fail.
    prefixed = clone_with(
        "release",
        "${{ (github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'release'))"
        " && (startsWith(github.ref, 'refs/tags/v')) }}",
    )
    if not verify_build_workflow(prefixed, "neg-prefix"):
        errs.append("negative control (pre-fix release if) unexpectedly passed")
    # (b) Dropping !cancelled() on middle link `build` MUST fail.
    bad_build = clone_with("build", "${{ (github.event_name == 'push' && github.ref_type == 'tag') }}")
    if not verify_build_workflow(bad_build, "neg-middle-link"):
        errs.append("negative control (middle link build missing status fn) unexpectedly passed")
    # (c) Inverting needs.build.result == 'success' MUST fail.
    inverted = clone_with(
        "release",
        "${{ !cancelled() && !(needs.build.result == 'success') && (github.event_name != 'pull_request'"
        " || contains(fromJSON(inputs.plan_jobs || '[]'), 'release')) && startsWith(github.ref, 'refs/tags/v') }}",
    )
    if not verify_build_workflow(inverted, "neg-inverted"):
        errs.append("negative control (inverted build result) unexpectedly passed")
    # (d) Whitespace/equivalent form (`needs.build.result=='success'`, `cancelled() == false`) MUST pass.
    reformatted = clone_with(
        "release",
        "${{ (github.event_name != 'schedule') && (cancelled() == false && needs.build.result=='success' && (github.event_name != 'pull_request'"
        " || (needs.pr-plan.result == 'success' && contains(fromJSON(needs.pr-plan.outputs.jobs || '{}')['ci.yml'], 'release'))) && startsWith(github.ref, 'refs/tags/v')) }}",
    )
    ref_errs = verify_build_workflow(reformatted, "pos-reformatted")
    if ref_errs:
        errs.append(f"positive whitespace/equivalent control failed: {ref_errs}")
    return errs


def run_gate_negative_control() -> list[str]:
    """eshu#12181: an ungated publish job must run on a tag push, so the
    sibling denied-approval checks above bite instead of passing vacuously."""
    errs: list[str] = []
    doc = load_yaml_via_yq(REPO_ROOT / ".github" / "workflows" / "docker-publish.yml")
    jobs = json.loads(json.dumps(doc["jobs"]))
    jobs["build-and-push-image"]["needs"] = ["changes"]
    jobs["build-and-push-image"]["if"] = (
        "${{ github.event_name != 'pull_request' && "
        "(github.event_name != 'workflow_dispatch' || inputs.mode == 'release') && "
        "needs.changes.outputs.image == 'true' }}"
    )
    tag = _gh("push", "refs/tags/v0.0.3-pre-release-20")
    expect(errs, jobs, "build-and-push-image", tag, {}, {"changes": "success"}, True,
           "negative control (ungated publish job) unexpectedly skipped on tag push",
           outputs={"changes": {"image": "true"}})
    return errs


def main() -> int:
    build_path = REPO_ROOT / ".github" / "workflows" / "ci.yml"
    build_doc = load_yaml_via_yq(build_path)
    build_text = build_path.read_text(encoding="utf-8")
    errs = (
        verify_build_workflow(build_doc, "ci.yml")
        + verify_sibling_tag_workflows()
        + run_negative_controls(build_doc)
        + run_gate_negative_control()
        + verify_build_never_publishes(build_text, "ci.yml")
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
