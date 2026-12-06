#!/usr/bin/env bash
#
# telemetry-coverage-bucket-check.sh — X2 histogram-bucket-boundary
# bidirectional check, split out of scripts/verify-telemetry-coverage.sh to
# keep that script under the repo's 500-line file cap (#5855).
#
# Sourced by scripts/verify-telemetry-coverage.sh; not meant to run
# standalone. check_histogram_bucket_agreement expects repo_root, doc_path,
# and instruments_path to already be set by the caller, and mutates the
# caller's global `report` and `drift` variables — the same pattern the
# other numbered checks in verify-telemetry-coverage.sh use throughout.
#
# Registered as its own trigger of the telemetry-coverage gate in BOTH
# specs/ci-gates.v1.yaml (the registry) and the `telemetry:` dorny
# path-filter block in .github/workflows/static-contract-gates.yml (the
# actual CI enforcement), so a change to this file re-runs the gate. Both
# registrations are required: dorny/paths-filter is gitignore-style, where a
# single `*` does not cross `/`, so a registry-only trigger does not make CI
# select this gate for a PR confined to this file — the exact gap #5855's
# third review round found (the registry had the trigger; the workflow's
# filter still only matched direct children of scripts/, e.g.
# scripts/*verify-telemetry-coverage*.sh, which this scripts/lib/ file is
# not). The convention mirrors other scripts/lib/*.sh chunks (e.g.
# parser_relationship_language_ledger.sh). The point of dual registration is
# to NOT recreate the self-trigger gap tracked in #5873 for this new file —
# that gap is about the gate's own change-detection completeness in
# general, not something this comment claims to fix for
# verify-telemetry-coverage.sh as a whole.

check_histogram_bucket_agreement() {
  doc_buckets_tmp="$(mktemp)"
  code_buckets_tmp="$(mktemp)"

  # 4a + 4b: Parse documented bucket sets from the histogram-buckets section
  # across DOC_FILES (index + parts, #9789) AND bucket boundary definitions
  # from instruments.go in one python3 process. Doing both in a single pass
  # eliminates the per-line rg/sed/tr/sort/paste fork storm (~500 subprocesses
  # on the real doc) while keeping canonicalization and regex rules identical.
  python3 -c '
import re, sys

doc_out, code_out, instruments_path = sys.argv[1], sys.argv[2], sys.argv[3]
doc_files = sys.argv[4:]

def canonicalize(raw):
    cleaned = re.sub(r"\s+", "", raw)
    if cleaned.endswith(","):
        cleaned = cleaned[:-1]
    parts = [p for p in cleaned.split(",") if p != ""]
    def sort_key(tok):
        try:
            return (0, float(tok), tok)
        except ValueError:
            return (1, 0.0, tok)
    parts.sort(key=sort_key)
    return ",".join(parts)

doc_buckets = set()
sep_re = re.compile(r"^\|[-:|\s]+\|")
num_row_re = re.compile(r"^\|.*\|.*[0-9].*\|")
col2_re = re.compile(r"^\|[^|]*\|([^|]*)\|$")
for bucket_doc in doc_files:
    with open(bucket_doc, encoding="utf-8", errors="replace") as f:
        lines = f.read().splitlines()
    start = None
    for idx, line in enumerate(lines):
        if "<!-- eshu:metric:section=histogram-buckets -->" in line:
            start = idx
            break
    if start is None:
        continue
    end = len(lines)
    for idx in range(start + 1, len(lines)):
        if "<!-- eshu:metric:section=" in lines[idx]:
            end = idx
            break
    for line in lines[start + 1:end]:
        if sep_re.search(line):
            continue
        if num_row_re.search(line):
            m = col2_re.match(line)
            if m:
                boundaries = m.group(1).strip()
                if boundaries:
                    doc_buckets.add(canonicalize(boundaries))

with open(instruments_path, encoding="utf-8", errors="replace") as f:
    text = f.read()

# Collapse newlines inside []float64{...} and WithExplicitBucketBoundaries(...)
# blocks so each becomes a single line.
text = re.sub(r"\[\]float64\{[^}]+\}", lambda m: m.group(0).replace("\n", " "), text)
text = re.sub(r"WithExplicitBucketBoundaries\([^)]+\)", lambda m: m.group(0).replace("\n", " "), text)

code_buckets = set()
for m in re.finditer(r"=\s*\[\]float64\{([^}]+)\}", text):
    raw = m.group(1).strip()
    if raw:
        code_buckets.add(canonicalize(raw))

for m in re.finditer(r"WithExplicitBucketBoundaries\(([^)]+)\)", text):
    raw = m.group(1).strip()
    if raw and not re.search(r"[a-zA-Z_]", raw):  # skip variable references
        code_buckets.add(canonicalize(raw))

with open(doc_out, "w", encoding="utf-8") as f:
    for item in sorted(doc_buckets):
        f.write(item + "\n")

with open(code_out, "w", encoding="utf-8") as f:
    for item in sorted(code_buckets):
        f.write(item + "\n")
' "$doc_buckets_tmp" "$code_buckets_tmp" "$repo_root/$instruments_path" "${DOC_FILES[@]}"

  # 4c: Bidirectional assertion using comm -23 over the sorted unique sets.
  # Every code bucket set must have a matching documented set.
  while IFS= read -r code_set; do
    [ -n "$code_set" ] || continue
    report="${report}  - bucket set [${code_set}] is in ${instruments_path} but not documented in ${doc_path}\n"
    drift=1
  done < <(LC_ALL=C comm -23 "$code_buckets_tmp" "$doc_buckets_tmp")

  # Every documented bucket set must have a matching code definition.
  while IFS= read -r doc_set; do
    [ -n "$doc_set" ] || continue
    report="${report}  - bucket set [${doc_set}] is documented in ${doc_path} but not defined in ${instruments_path}\n"
    drift=1
  done < <(LC_ALL=C comm -23 "$doc_buckets_tmp" "$code_buckets_tmp")
}
