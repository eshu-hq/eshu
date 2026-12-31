#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# prepush-proof-gate.py — sub-second static pre-push proof gate for Eshu.
# Pure git diff + pattern/JSON/YAML inspection (no builds, no tests, no DB).

import argparse, ast, json, os, posixpath, re, subprocess, sys, time

_LIB_DIR = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "lib")
if _LIB_DIR not in sys.path:
    sys.path.insert(0, _LIB_DIR)
import prepush_proof_gate as equiv_lib

INVENTORY_DIR = "scripts/lib/postgres_scheduled_inventory.d"
# #12599: the readiness family is sharded into two inventory fragments.
READINESS_INVENTORIES = (
    f"{INVENTORY_DIR}/readiness_a.json", f"{INVENTORY_DIR}/readiness_b.json",
)
CONTENTION_INVENTORY = "scripts/lib/reducer_contention_inventory.json"
LIVE_TESTS_DIR = "specs/ci/live-tests.d"
CONTRACT_SPEC = "scripts/lib/postgres_scheduled_contract.py"
PR_WORKFLOW_SPEC = "specs/ci/pr-workflows.d/postgres-and-concurrency.yml"
POSTGRES_STORAGE_PREFIX = "go/internal/storage/postgres/"
LOCKSTEP_GENERATED_GO = "go/tools/internal/cigates/dorny/manifest_generated.go"
LOCKSTEP_MANIFEST_TXT = "specs/baselines/ci-docs-lockstep-paths.txt"
LOCKSTEP_GENERATOR_SH = "scripts/generate/ci-lockstep.sh"

AGENTS_DOC = "AGENTS.md"
LOCAL_TESTING_DOC = "docs/public/reference/local-testing.md"
PROOF_VALIDATION_DOC = "docs/public/reference/proof-and-validation.md"
POSTGRES_DIAG_DOC = "docs/public/reference/postgres-diagnostics.md"
PERF_MEASUREMENTS_DOC = "docs/internal/gates/scale-and-performance-measurements.md"

REREAD_DOCS = (
    AGENTS_DOC, LOCAL_TESTING_DOC, PROOF_VALIDATION_DOC, POSTGRES_DIAG_DOC,
    PERF_MEASUREMENTS_DOC, CONTRACT_SPEC, *READINESS_INVENTORIES, PR_WORKFLOW_SPEC,
)

# Local proof-surface catalog in reporting order (standalone; no runtime link to reviewd).
PROOFREQ_ORDER = (
    "focused-tests", "race", "live-postgres", "contention",
    "producer-consumer", "scaled-perf", "contract-golden", "ui-runtime", "flow-diagram",
)

DOC_EXTS = frozenset({".md", ".markdown", ".rst", ".txt", ".adoc"})
JS_EXTS = frozenset({".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"})
PROOFREQ_SOURCE_EXTS = frozenset({
    ".go", ".py", ".js", ".ts", ".tsx", ".jsx", ".rs", ".java",
    ".c", ".cc", ".cpp", ".h", ".sh", ".sql", ".rb", ".php", ".kt", ".swift",
})
UI_EXTS = frozenset({".tsx", ".jsx", ".vue", ".svelte", ".astro", ".css", ".scss", ".sass", ".less"})
UI_DIR_EXTS = frozenset({".ts", ".js", ".mjs", ".html"})
UI_DIRS = frozenset({"components", "pages", "views", "screens", "layouts", "widgets"})
FOCUSED_PROD_EXTS = frozenset({".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".sh"})

EXTRA_DISPOSABLE_ENVS = frozenset({"ESHU_POSTGRES_DISPOSABLE", "ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE"})
FALLBACK_LIVE_ENVS = EXTRA_DISPOSABLE_ENVS | frozenset({
    "ESHU_POSTGRES_DSN", "ESHU_POSTGRES_TEST_DSN", "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "ESHU_CROSSPLANE_REDRIVE_PROOF_DSN", "ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN",
    "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN",
})

RE_TEST_FUNC = re.compile(r"(?m)^func\s+(?:Test|Benchmark)[A-Za-z0-9_]*\s*\(")
RE_LIVE_HELPER = re.compile(
    r"\b(?:postgresproof\.(?:OpenDisposable(?:Bootstrap)?Database|OpenIsolated(?:Schema|BootstrapTemplate(?:Clone)?)"
    r"|OpenBootstrapTemplate(?:Clone)?|DeferredPartitionProofDSN)|openIsolatedLiveDB|openIsolatedBootstrapSchema|openContainerImageIdentityLivePostgres|openReplayProof)\s*\("
)
RE_DIRECT_DISPOSABLE = re.compile(r'\bos\.(?:Getenv|LookupEnv)\(\s*"ESHU_POSTGRES_DISPOSABLE"\s*\)')
RE_FAIRNESS_OPT_IN = re.compile(r"\b(?:reducerFairnessProofOptIn|ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE)\b")
RE_GEN_READINESS_LIB = re.compile(r"^scripts/lib/(?:live_postgres_readiness_inventory_(?:gen_[A-Za-z0-9_]+|generated|helpers)\.py|common/live-postgres-readiness-env\.sh)$")
RE_WITH_UPPER = re.compile(r'\bWITH\s+(?:RECURSIVE\s+)?"?([A-Za-z_][A-Za-z0-9_]*)"?\s+AS\b')
RE_WITH_PAREN = re.compile(r'(?i:\bwith\s+(?:recursive\s+)?)"?([A-Za-z_][A-Za-z0-9_]*)"?(?i:\s+as(?:\s+(?:not\s+)?materialized)?)\s*\(')
RE_COMMA_CTE = re.compile(r',\s*"?([A-Za-z_][A-Za-z0-9_]*)"?(?i:\s+as(?:\s+(?:not\s+)?materialized)?)\s*\(')
# One tuple for removal extraction and still-defined-at-HEAD detection so the two cannot drift.
CTE_DEF_REGEXES = (RE_WITH_UPPER, RE_WITH_PAREN, RE_COMMA_CTE)
strip_line_comment = equiv_lib.strip_line_comment

def run_git(repo_dir, *args):
    return subprocess.run(["git", "-C", repo_dir, *args], capture_output=True, text=True, errors="replace", check=False, env=equiv_lib._git_env())


def resolve_base_ref(repo_dir, explicit_base):
    for ref in ((explicit_base,) if explicit_base else ("origin/main", "main")):
        if run_git(repo_dir, "rev-parse", "--verify", "--quiet", f"{ref}^{{commit}}").returncode == 0:
            return ref
    return ""


def git_show_head(repo_dir, rel_path):
    res = run_git(repo_dir, "show", f"HEAD:{rel_path}")
    return res.stdout if res.returncode == 0 else None


def has_any(text, *subs):
    return any(sub in text for sub in subs)


def is_proofreq_test(lower):
    base = posixpath.basename(lower)
    return (
        lower.endswith("_test.go") or "/tests/" in lower or lower.startswith("tests/")
        or "testdata" in lower or "__tests__/" in lower or "_test." in base
        or base.startswith("test_") or ".test." in base
        or (".spec." in base and posixpath.splitext(base)[1] in JS_EXTS)
    )


def compute_proofreqs(files):
    need = set()
    for path in files:
        lower = path.lower()
        ext = posixpath.splitext(lower)[1]
        if ext in DOC_EXTS:
            if has_any(lower, "prompt", "template", "skill", "agent") or "/modules/" in lower:
                need.update(("focused-tests", "contract-golden"))
            continue
        if ext in PROOFREQ_SOURCE_EXTS or is_proofreq_test(lower):
            need.add("focused-tests")
        queueish = has_any(lower, "queue", "claim", "lease", "reducer", "projector")
        api = lower.startswith("api/") or has_any(
            lower, "mcp", "httpapi", "/api/", "/routes/", "_router", "router_", "routes.go", "routes.ts", "routes.py"
        ) or ("handler" in lower and has_any(lower, "query", "api", "http"))
        ui = not is_proofreq_test(lower) and (
            ext in UI_EXTS or (ext in UI_DIR_EXTS and any(seg in UI_DIRS for seg in posixpath.dirname(lower).split("/")))
        )
        if has_any(lower, "postgres", "migration") or lower.endswith(".sql"):
            need.add("live-postgres")
        if queueish or has_any(lower, "poller", "worker", "concurr"):
            need.add("race")
        if queueish:
            need.add("contention")
        if has_any(lower, "enqueue", "reducer", "projector", "ingester", "projection"):
            need.add("producer-consumer")
        if has_any(lower, "reducer", "projector", "materializ", "cypher", "queryplan", "storage/", "ingester"):
            need.add("scaled-perf")
        if has_any(lower, "openapi", "schema", "golden", "snapshot", "serial") or api:
            need.add("contract-golden")
        if has_any(lower, "queue", "reducer", "projector", "ingester", "pipeline", ".github/workflows/"):
            need.add("flow-diagram")
        if ui:
            need.add("ui-runtime")
    return [req_id for req_id in PROOFREQ_ORDER if req_id in need]


def load_contract_live_envs(repo_dir, raw=None):
    if raw is None and (raw := git_show_head(repo_dir, CONTRACT_SPEC)) is None:
        return set(FALLBACK_LIVE_ENVS)
    try:
        tree = ast.parse(raw)
    except SyntaxError:
        return set(FALLBACK_LIVE_ENVS)
    envs = set(EXTRA_DISPOSABLE_ENVS)
    for node in tree.body:
        if not isinstance(node, ast.Assign):
            continue
        for target in node.targets:
            if isinstance(target, ast.Name) and target.id == "DSNS" and isinstance((val := ast.literal_eval(node.value)), dict):
                envs.update(v for v in val.values() if isinstance(v, str))
            elif isinstance(target, ast.Name) and target.id == "ADMIN_ENVS" and isinstance((val := ast.literal_eval(node.value)), dict):
                for items in val.values():
                    if isinstance(items, (tuple, list)):
                        envs.update(v for v in items if isinstance(v, str))
    return envs or set(FALLBACK_LIVE_ENVS)

def is_live_gated_test(rel, content, re_env_read):
    if rel.startswith(POSTGRES_STORAGE_PREFIX) and rel.endswith("_live_test.go"):
        return True
    return bool(RE_TEST_FUNC.search(content) and (re_env_read.search(content) or RE_LIVE_HELPER.search(content)))

def parse_workflow_paths(yaml_text):
    paths, in_paths, paths_indent = set(), False, 0
    for raw in yaml_text.splitlines():
        stripped = raw.strip()
        if not stripped or stripped.startswith("#"):
            continue
        indent = len(raw) - len(raw.lstrip(" "))
        if in_paths:
            if stripped.startswith("-"):
                item = stripped[1:].strip().split(" #", 1)[0].strip()
                if len(item) >= 2 and item[0] == item[-1] and item[0] in ("'", '"'):
                    item = item[1:-1]
                if item:
                    paths.add(item)
                continue
            if indent <= paths_indent:
                in_paths = False
        if re.match(r"^paths\s*:\s*$", stripped):
            in_paths, paths_indent = True, indent
    return paths

def check_pr_live_enrollment(repo_dir, added_or_modified, merge_base=""):
    if not (os.path.isdir(os.path.join(repo_dir, INVENTORY_DIR)) and os.path.isfile(os.path.join(repo_dir, PR_WORKFLOW_SPEC))):
        return None
    test_rels = sorted(f for f in added_or_modified if f.endswith("_test.go"))
    if not test_rels:
        return None
    head_blobs = equiv_lib.batch_cat_file(repo_dir, [f"HEAD:{CONTRACT_SPEC}"] + [f"HEAD:{r}" for r in test_rels])
    env_alt = "|".join(re.escape(name) for name in sorted(load_contract_live_envs(repo_dir, head_blobs.get(f"HEAD:{CONTRACT_SPEC}"))))
    re_env_read = re.compile(rf'\bos\.(?:Getenv|LookupEnv)\(\s*"(?:{env_alt})"\s*\)')
    gated_contents = {
        rel: content for rel in test_rels
        if (content := head_blobs.get(f"HEAD:{rel}")) is not None and is_live_gated_test(rel, content, re_env_read)
    }
    if not gated_contents:
        return None
    ls_lines = [l.strip() for l in run_git(repo_dir, "ls-tree", "--name-only", "HEAD", f"{INVENTORY_DIR}/", f"{LIVE_TESTS_DIR}/").stdout.splitlines() if l.strip()]
    inv_files = sorted(l for l in ls_lines if l.startswith(f"{INVENTORY_DIR}/") and l.endswith(".json"))
    rd_files = sorted(l for l in ls_lines if l.startswith(f"{LIVE_TESTS_DIR}/") and posixpath.basename(l).startswith(("live-tests-readiness.", "live-tests-readiness-")) and l.endswith(".generated.yaml"))
    meta_blobs = equiv_lib.batch_cat_file(repo_dir, [f"HEAD:{p}" for p in [*inv_files, PR_WORKFLOW_SPEC, CONTENTION_INVENTORY, *rd_files]])
    enrolled_all, enrolled_readiness, triggers, details = set(), set(), [], []
    for inv_rel in inv_files:
        if (raw := meta_blobs.get(f"HEAD:{inv_rel}")) is None:
            details.append(f"{inv_rel}: unreadable at HEAD")
            continue
        try:
            data = json.loads(raw)
        except ValueError as exc:
            details.append(f"{inv_rel}: invalid JSON ({exc})")
            continue
        if isinstance(data, dict):
            enrolled_all.update(data.keys())
            if inv_rel in READINESS_INVENTORIES:
                enrolled_readiness.update(data.keys())
    wf_raw = meta_blobs.get(f"HEAD:{PR_WORKFLOW_SPEC}")
    workflow_paths = parse_workflow_paths(wf_raw) if wf_raw is not None else set()
    if wf_raw is None:
        details.append(f"{PR_WORKFLOW_SPEC}: unreadable at HEAD")
    enrolled_canonical = set()
    if (c_raw := meta_blobs.get(f"HEAD:{CONTENTION_INVENTORY}")) is not None:
        try:
            if isinstance((c_data := json.loads(c_raw)), dict):
                enrolled_canonical.update(c_data.keys())
        except ValueError as exc:
            details.append(f"{CONTENTION_INVENTORY}: invalid JSON ({exc})")
    for rd_rel in rd_files:
        cur = ""
        for ln in (meta_blobs.get(f"HEAD:{rd_rel}") or "").splitlines():
            s = ln.strip()
            if s.startswith("- file:"):
                cur = s[7:].strip().strip("'\"")
            elif s.startswith("runner:") and cur and s[7:].strip().strip("'\"") == "live-postgres-readiness":
                enrolled_canonical.add(cur)
    grandfathered = equiv_lib.grandfathered_live_tests(
        repo_dir, merge_base, sorted(gated_contents), is_live_gated_test, re_env_read,
        parse_workflow_paths, INVENTORY_DIR, PR_WORKFLOW_SPEC, CONTENTION_INVENTORY, LIVE_TESTS_DIR,
    )
    for rel, content in sorted(gated_contents.items()):
        failed = False
        if rel not in enrolled_canonical and rel not in grandfathered:
            if rel not in enrolled_all:
                details.append(f"{rel}: live-Postgres test not enrolled in {INVENTORY_DIR}/*.json")
                failed = True
            if rel not in workflow_paths:
                details.append(f"{rel}: live-Postgres test not listed in {PR_WORKFLOW_SPEC}")
                failed = True
        if rel in enrolled_readiness and RE_DIRECT_DISPOSABLE.search(content) and not RE_FAIRNESS_OPT_IN.search(content):
            details.append(
                f'{rel}: enrolled in a readiness inventory ({", ".join(READINESS_INVENTORIES)}) but reads os.Getenv/LookupEnv("ESHU_POSTGRES_DISPOSABLE") '
                "without reducerFairnessProofOptIn or ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE (readiness proofs leave ESHU_POSTGRES_DISPOSABLE unset)"
            )
            failed = True
        if failed:
            triggers.append(rel)
    if not details:
        return None
    return {
        "check": "pr-live-enrollment", "requirement": "live-postgres", "triggers": triggers or sorted(gated_contents),
        "details": details, "reread": [CONTRACT_SPEC, *READINESS_INVENTORIES, PR_WORKFLOW_SPEC, PROOF_VALIDATION_DOC],
    }

def extract_removed_ctes_for_file(diff_text):
    removed_hunks, current, added_lines, prev_comma = [], [], [], False
    flush = lambda: (removed_hunks.append(current[:]), current.clear()) if current else None
    for line in diff_text.splitlines():
        if line.startswith("@@"):
            flush()
            prev_comma = False
        elif line.startswith(("---", "+++")):
            continue
        elif line.startswith("-"):
            if not current and prev_comma:
                current.append(",")
            current.append(strip_line_comment(line[1:]))
            prev_comma = False
        elif line.startswith("+"):
            flush()
            added_lines.append(line[1:])
        else:
            flush()
            prev_comma = strip_line_comment(line[1:] if line.startswith(" ") else line).rstrip().rstrip("+ \t\"'`").endswith(",")
    flush()
    added_text, removed_names, seen = equiv_lib.strip_cte_comments("\n".join(added_lines)), [], set()
    for hunk in removed_hunks:
        text = "\n".join(hunk)
        for regex in CTE_DEF_REGEXES:
            for match in regex.finditer(text):
                ident = match.group(1)
                if ident.upper() not in ("RECURSIVE", "NOT", "MATERIALIZED") and ident not in seen and not re.search(rf'(?<![A-Za-z0-9_])"?{re.escape(ident)}"?(?i:\s+as\b)', added_text):
                    seen.add(ident)
                    removed_names.append(ident)
    return removed_names


def check_removed_sql_refs(repo_dir, merge_base, changed_files, added_or_modified=None):
    changed_set, live_set = set(changed_files), set(changed_files if added_or_modified is None else added_or_modified)
    target_files = sorted(f for f in changed_set if f.endswith(".sql") or (f.endswith(".go") and not f.endswith("_test.go")))
    if not target_files:
        return None
    grep_fail = lambda why: {
        "check": "removed-sql-refs", "requirement": "live-postgres", "triggers": target_files,
        "details": [f"git grep failed: {why}"], "reread": [POSTGRES_DIAG_DOC, LOCAL_TESTING_DOC, AGENTS_DOC],
    }
    removed_ctes = {}
    for idx in range(0, len(target_files), 200):
        dres = run_git(
            repo_dir, "-c", "core.quotepath=false", "diff", "-U1",
            "--no-ext-diff", "--default-prefix", merge_base, "HEAD", "--", *target_files[idx:idx + 200],
        )
        if dres.returncode != 0:
            return grep_fail(dres.stderr.strip() or f"git diff exited {dres.returncode}")
        for chunk in re.split(r"(?m)^diff --git ", dres.stdout):
            if not chunk:
                continue
            if (rel := equiv_lib.diff_chunk_path(chunk)):
                for ident in extract_removed_ctes_for_file(chunk):
                    removed_ctes.setdefault(ident, []).append(rel)
    # A name HEAD still defines as a CTE in a non-test .go/.sql file is not removed (#12951).
    defined, def_err = equiv_lib.ctes_defined_at_head(repo_dir, set(removed_ctes), CTE_DEF_REGEXES)
    if def_err is not None:
        return grep_fail(def_err)
    if not (removed_ctes := {k: v for k, v in removed_ctes.items() if k not in defined}):
        return None
    grep_cmd = ["grep", "-n", "-I", "-w", "-F"]
    for ident in sorted(removed_ctes):
        grep_cmd.extend(["-e", ident])
    gres = run_git(repo_dir, "-c", "core.quotepath=false", *grep_cmd, "HEAD", "--", *equiv_lib.cte_grep_pathspecs(removed_ctes, live_set))
    if gres.returncode not in (0, 1):
        return grep_fail(gres.stderr.strip())

    details, triggers, file_cache = [], set(), {}
    for line in gres.stdout.splitlines():
        if not line.startswith("HEAD:"):
            continue
        parts = line[len("HEAD:") :].split(":", 2)
        if len(parts) < 3 or parts[0] in changed_set:
            continue
        path, lineno, content = parts
        for ident in sorted(removed_ctes):
            if equiv_lib.cte_applies_to_test(path, removed_ctes[ident], live_set) and equiv_lib.match_removed_cte_hit(repo_dir, path, lineno, ident, content, file_cache, git_show_head):
                triggers.update(removed_ctes[ident])
                details.append(f"{path}:{lineno}: untouched test references removed SQL CTE '{ident}' (from {', '.join(removed_ctes[ident])})")
    if not details:
        return None
    return {
        "check": "removed-sql-refs", "requirement": "live-postgres",
        "triggers": sorted(triggers), "details": details, "reread": [POSTGRES_DIAG_DOC, LOCAL_TESTING_DOC, AGENTS_DOC],
    }


def is_focused_test_file(path):
    lower, base = path.lower(), posixpath.basename(path.lower())
    return (
        lower.endswith("_test.go") or ".test." in base or ".spec." in base or "_test." in base
        or (base.startswith("test-") and base.endswith((".sh", ".py")))
        or (base.startswith("test_") and base.endswith(".py"))
        or any(lower.startswith(p) or f"/{p}" in lower for p in ("tests/", "testdata/", "__tests__/"))
    )


def is_js_test_support(path):
    lower = path.lower()
    return posixpath.splitext(lower)[1] in JS_EXTS and (lower.startswith("test/") or "/test/" in lower)

def has_companion_test(prod_file, test_files):
    prod_lower = prod_file.lower()
    prod_dir = posixpath.dirname(prod_lower)
    prod_stem, prod_ext = posixpath.splitext(posixpath.basename(prod_lower))
    norm_stem = prod_stem.replace("-", "_").replace(".", "_")
    parent_dir = posixpath.dirname(prod_dir)

    for test_file in test_files:
        t_lower = test_file.lower()
        t_dir, t_base = posixpath.dirname(t_lower), posixpath.basename(t_lower)
        t_norm = posixpath.splitext(t_base)[0].replace("-", "_").replace(".", "_")
        if prod_ext == ".go" and not prod_lower.startswith("scripts/"):
            if (t_lower.endswith("_test.go") and t_dir == prod_dir) or (prod_dir and t_lower.startswith(f"{prod_dir}/testdata/")):
                return True
        elif prod_ext in JS_EXTS:
            if t_dir == prod_dir or (prod_dir and t_dir == f"{prod_dir}/__tests__"):
                return True
            if prod_dir == "" and norm_stem and t_dir == "scripts" and (t_norm == f"test_{norm_stem}" or t_norm.startswith(f"test_{norm_stem}_")):
                return True
            if (t_lower.startswith("tests/") or "/tests/" in t_lower or "__tests__/" in t_lower) and t_base.startswith(f"{prod_stem}."):
                return True
        else:
            if t_dir == prod_dir:
                return True
            if (prod_dir in ("scripts/lib/ifa_family_registry/rows", "scripts/lib/ifa_family_registry_pins") and t_lower == "scripts/tests/test-ifa-family-registry-derived-pins-cases.sh") or (prod_dir == "scripts/lib/agents_audit" and t_lower == "scripts/tests/test-audit-agents-invariants.py"):
                return True
            if norm_stem and norm_stem in t_norm and ((parent_dir and t_dir == parent_dir) or t_lower.startswith("tests/") or "/tests/" in t_lower):
                return True
    return False

def check_focused_tests(repo_dir, merge_base, changed_files, added_or_modified, modified_same_path, proofreqs):
    prod_files = sorted(
        f for f in added_or_modified
        if posixpath.splitext(f.lower())[1] in FOCUSED_PROD_EXTS
        and not is_focused_test_file(f) and not is_js_test_support(f) and not RE_GEN_READINESS_LIB.fullmatch(f)
    )
    if not prod_files:
        return None
    test_files = [f for f in added_or_modified if is_focused_test_file(f)]
    am_set = set(added_or_modified)
    lockstep_paired = (LOCKSTEP_MANIFEST_TXT in am_set) and (
        LOCKSTEP_GENERATOR_SH not in am_set or has_companion_test(LOCKSTEP_GENERATOR_SH, test_files)
    )
    uncovered = [
        f for f in prod_files
        if not has_companion_test(f, test_files) and not (f == LOCKSTEP_GENERATED_GO and lockstep_paired)
    ]
    if uncovered:
        uncovered = equiv_lib.filter_non_behavioral_uncovered(repo_dir, merge_base, uncovered, modified_same_path)
    if uncovered and any(f.startswith("scripts/") for f in uncovered):
        uncovered = equiv_lib.filter_scripts_test_covered(repo_dir, uncovered, test_files, run_git)
    if not uncovered:
        return None

    reread = [AGENTS_DOC, LOCAL_TESTING_DOC, PROOF_VALIDATION_DOC]
    if "live-postgres" in proofreqs:
        reread.append(POSTGRES_DIAG_DOC)
    if "scaled-perf" in proofreqs:
        reread.append(PERF_MEASUREMENTS_DOC)
    return {
        "check": "focused-tests", "requirement": "focused-tests", "triggers": uncovered, "reread": reread,
        "details": [
            f"{len(uncovered)} production source file(s) changed without a companion test in the same package/directory (or matching stem test)",
            "add or update a focused test beside the changed package/module (same-dir *_test.go for Go, same-dir/__tests__ for TS/JS, same/parent matching test-* for scripts)",
        ],
    }


def main():
    start_t = time.monotonic()
    ms = lambda: max(1, int((time.monotonic() - start_t) * 1000))
    skip = lambda msg: (print(f"prepush-proof-gate: SKIP ({ms()}ms) | {msg}"), 0)[1]
    parser = argparse.ArgumentParser(description="Sub-second static pre-push proof gate")
    parser.add_argument("--repo", default="", help="git repository root")
    parser.add_argument("--base", default="", help="base ref override (default: origin/main, else main)")
    args = parser.parse_args()
    repo_dir = args.repo or (top.stdout.strip() if (top := run_git(os.getcwd(), "rev-parse", "--show-toplevel")).returncode == 0 else os.getcwd())
    branch = br.stdout.strip() if (br := run_git(repo_dir, "symbolic-ref", "--quiet", "--short", "HEAD")).returncode == 0 else ""
    if branch in ("main", "master"):
        return skip(f"on {branch}")
    if not (base_ref := resolve_base_ref(repo_dir, args.base)):
        return skip("base ref unavailable")
    if not (merge_base := mb.stdout.strip() if (mb := run_git(repo_dir, "merge-base", base_ref, "HEAD")).returncode == 0 else ""):
        return skip(f"no merge-base with {base_ref}")
    diff_res = run_git(repo_dir, "-c", "core.quotepath=false", "diff", "--name-status", f"{merge_base}..HEAD")
    if diff_res.returncode != 0:
        print(f"prepush-proof-gate: ERROR | git diff failed: {diff_res.stderr.strip()}", file=sys.stderr)
        return 1
    changed_files, added_or_modified, modified_same_path = [], [], set()
    for line in diff_res.stdout.splitlines():
        if not line.strip():
            continue
        parts = line.split("\t")
        if (path := parts[-1].strip()):
            changed_files.append(path)
            if parts[0][:1] in ("A", "M", "C", "R"):
                added_or_modified.append(path)
            if parts[0] == "M":
                modified_same_path.add(path)
    if not changed_files:
        return skip("no changed files")
    proofreqs = compute_proofreqs(changed_files)
    proofreq_str = ", ".join(proofreqs) if proofreqs else "none"
    failures = [
        f for f in (
            check_pr_live_enrollment(repo_dir, added_or_modified, merge_base),
            check_removed_sql_refs(repo_dir, merge_base, changed_files, added_or_modified),
            check_focused_tests(repo_dir, merge_base, changed_files, added_or_modified, modified_same_path, proofreqs),
        )
        if f is not None
    ]
    if not failures:
        print(f"prepush-proof-gate: PASS ({ms()}ms) | proofreq: {proofreq_str}")
        return 0
    print(f"prepush-proof-gate: FAIL ({ms()}ms) | proofreq: {proofreq_str}", file=sys.stderr)
    for fail in failures:
        shown, extra = fail["triggers"][:10], len(fail["triggers"]) - min(10, len(fail["triggers"]))
        print(f"[FAIL] {fail['check']} (requirement: {fail['requirement']})", file=sys.stderr)
        print(f"  triggering files: {', '.join(shown)}{f' (+{extra} more)' if extra > 0 else ''}", file=sys.stderr)
        print("  details:\n" + "\n".join(f"    - {d}" for d in fail["details"]), file=sys.stderr)
        print("  re-read:\n" + "\n".join(f"    - {d}" for d in fail["reread"]), file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main())
