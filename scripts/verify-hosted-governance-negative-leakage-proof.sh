#!/usr/bin/env bash
# Verify public-safe hosted governance artifacts do not leak private values.

set -euo pipefail

manifest=""
output_json=""
output_markdown=""

usage() {
	cat <<USAGE
Usage: $(basename "$0") --manifest <proof.json> --output-json <summary.json> --output-markdown <summary.md>

The manifest and referenced artifacts are operator-local proof inputs. Raw
artifact bodies, canary values, private locators, endpoints, token values, DSNs,
and source payloads are never copied to the summary output.
USAGE
}

die() {
	printf 'verify-hosted-governance-negative-leakage-proof: %s\n' "$*" >&2
	exit 1
}

while [[ $# -gt 0 ]]; do
	case "$1" in
		--manifest)
			manifest="${2:-}"
			shift 2
			;;
		--output-json)
			output_json="${2:-}"
			shift 2
			;;
		--output-markdown)
			output_markdown="${2:-}"
			shift 2
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			die "unknown option: $1"
			;;
	esac
done

[[ -n "${manifest}" ]] || die "--manifest is required"
[[ -n "${output_json}" ]] || die "--output-json is required"
[[ -n "${output_markdown}" ]] || die "--output-markdown is required"
[[ -f "${manifest}" ]] || die "manifest file not found: ${manifest}"
command -v jq >/dev/null 2>&1 || die "jq is required"
command -v python3 >/dev/null 2>&1 || die "python3 is required"

tmp_json="${output_json}.tmp"
tmp_markdown="${output_markdown}.tmp"
mkdir -p "$(dirname "${output_json}")" "$(dirname "${output_markdown}")"

python3 -c '
import hashlib, json, os, re, sys

manifest_path, output_path = sys.argv[1], sys.argv[2]
required_surfaces = [
    "facts",
    "logs",
    "metric_labels",
    "status_errors",
    "graph_properties",
    "api_bodies",
    "mcp_bodies",
    "console_surfaces",
    "audit_events",
    "generated_docs",
    "onboarding_artifacts",
]

def fail_with(message):
    sys.stderr.write(message + "\n")
    sys.exit(1)

def is_numeric(value):
    return isinstance(value, (int, float)) and not isinstance(value, bool)

def to_s(value):
    return "" if value is None else str(value)

with open(manifest_path, "r", encoding="utf-8") as fh:
    manifest = json.load(fh)
base_dir = os.path.abspath(os.path.dirname(manifest_path))

schema_version = manifest.get("schema_version")
if not (isinstance(schema_version, int) and not isinstance(schema_version, bool) and schema_version == 1):
    fail_with("manifest schema_version must be 1")

proof_id = to_s(manifest.get("proof_id"))
if not re.fullmatch(r"[A-Za-z0-9._-]+", proof_id):
    fail_with("proof_id must be public-safe")

generated_at = to_s(manifest.get("generated_at"))
if not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z", generated_at):
    fail_with("generated_at must be an RFC3339 UTC second timestamp")

canaries = manifest.get("canaries")
if not (isinstance(canaries, list) and len(canaries) > 0 and all(isinstance(v, str) and len(v) > 0 for v in canaries)):
    fail_with("canaries must be a non-empty string array")

surfaces = manifest.get("surfaces")
if not isinstance(surfaces, list):
    fail_with("surfaces must be an array")

names = [to_s(entry.get("surface")) for entry in surfaces]
required_set = set(required_surfaces)
unknown = sorted({n for n in names if n not in required_set})
if unknown:
    fail_with("unknown surfaces: " + ", ".join(unknown))

counts = {}
for n in names:
    counts[n] = counts.get(n, 0) + 1
duplicates = sorted(n for n, c in counts.items() if c > 1)
if duplicates:
    fail_with("duplicate surfaces: " + ", ".join(duplicates))

present_set = set(names)
missing = [s for s in required_surfaces if s not in present_set]
if missing:
    fail_with("missing required surfaces: " + ", ".join(missing))

private_pattern = re.compile(
    b"|".join([
        rb"ghp_[A-Za-z0-9_]+",
        rb"github_pat_[A-Za-z0-9_]+",
        rb"glpat-[A-Za-z0-9_-]+",
        rb"AKIA[0-9A-Z]{16}",
        rb"ASIA[0-9A-Z]{16}",
        rb"xox[baprs]-[A-Za-z0-9-]+",
        rb"https?://\S+",
        rb"bolt://\S+",
        rb"postgres(?:ql)?://\S+",
        rb"arn:(?:aws|aws-us-gov|aws-cn):\S+",
        rb"(?:^|[^0-9])[0-9]{12}(?:[^0-9]|$)",
        rb"(?:[0-9]{1,3}\.){3}[0-9]{1,3}",
        rb"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}",
        rb"/(?:Users|home|private|var|tmp|Volumes|workspace|workspaces|repos|personal-repos)/\S*",
    ]),
    re.IGNORECASE,
)

order = {name: idx for idx, name in enumerate(required_surfaces)}
surface_summaries = []
for entry in sorted(surfaces, key=lambda e: order[to_s(e.get("surface"))]):
    surface = to_s(entry.get("surface"))
    artifact = to_s(entry.get("artifact"))
    if not artifact or artifact.startswith(("/", "~")) or ".." in artifact.split(os.sep):
        fail_with("artifact paths must stay relative to the manifest directory")

    full_path = os.path.normpath(os.path.join(base_dir, artifact))
    if not full_path.startswith(base_dir + os.sep):
        fail_with("artifact paths must stay relative to the manifest directory")
    if not os.path.isfile(full_path):
        fail_with(f"artifact not found for surface {surface}")

    with open(full_path, "rb") as afh:
        body = afh.read()
    for canary in canaries:
        if canary.encode("utf-8") in body:
            fail_with(f"declared canary leaked in surface {surface}")
    if private_pattern.search(body):
        fail_with(f"private-shaped value leaked in surface {surface}")

    record_count = entry.get("record_count")
    if not (is_numeric(record_count) and record_count >= 0):
        fail_with(f"record_count must be non-negative for surface {surface}")

    line_count = body.count(b"\n") + (1 if body and not body.endswith(b"\n") else 0)
    surface_summaries.append({
        "surface": surface,
        "record_count": record_count,
        "byte_count": len(body),
        "line_count": line_count,
        "artifact_sha256": hashlib.sha256(body).hexdigest(),
    })

summary = {
    "status": "pass",
    "schema_version": 1,
    "proof_id": proof_id,
    "generated_at": generated_at,
    "required_surfaces": required_surfaces,
    "surface_count": len(surface_summaries),
    "canary_count": len(canaries),
    "surfaces": surface_summaries,
    "public_artifact_review": "pass",
}

with open(output_path, "w", encoding="utf-8") as fh:
    fh.write(json.dumps(summary, indent=2) + "\n")
' "${manifest}" "${tmp_json}" || die "negative leakage proof failed"

jq -r '
	[
		"# Hosted governance negative leakage proof",
		"",
		"- Status: \(.status)",
		"- Proof ID: \(.proof_id)",
		"- Generated at: \(.generated_at)",
		"- Required surfaces: \(.surface_count)",
		"- Canary count: \(.canary_count)",
		"- Public artifact review: \(.public_artifact_review)",
		"",
		"## Surfaces",
		"",
		(.surfaces[] | "- \(.surface): records=\(.record_count), bytes=\(.byte_count), lines=\(.line_count), sha256=\(.artifact_sha256)"),
		"",
		"Raw artifact bodies, declared canary values, private locators, endpoints, token values, DSNs, and source payloads remain operator-local."
	] | .[]
' "${tmp_json}" >"${tmp_markdown}"

mv "${tmp_json}" "${output_json}"
mv "${tmp_markdown}" "${output_markdown}"
printf 'verify-hosted-governance-negative-leakage-proof: wrote %s and %s\n' "${output_json}" "${output_markdown}"
