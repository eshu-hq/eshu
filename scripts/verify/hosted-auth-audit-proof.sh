#!/usr/bin/env bash
# Verify a public-safe auth audit and revocation proof summary.

set -euo pipefail

input=""
output_json=""
output_markdown=""

usage() {
	cat <<USAGE
Usage: $(basename "$0") --input <auth-audit-proof.json> --output-json <summary.json> --output-markdown <summary.md>

The input is an operator-local proof manifest that names only public-safe
auth-audit event families, aggregate counts, and revocation timing classes.
Raw principals, tokens, claims, provider assertions, private locators, and
audit event bodies are never copied to the summary output.
USAGE
}

die() {
	printf 'verify-hosted-auth-audit-proof: %s\n' "$*" >&2
	exit 1
}

while [[ $# -gt 0 ]]; do
	case "$1" in
		--input)
			input="${2:-}"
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

[[ -n "${input}" ]] || die "--input is required"
[[ -n "${output_json}" ]] || die "--output-json is required"
[[ -n "${output_markdown}" ]] || die "--output-markdown is required"
[[ -f "${input}" ]] || die "input file not found: ${input}"
command -v jq >/dev/null 2>&1 || die "jq is required"
command -v python3 >/dev/null 2>&1 || die "python3 is required"

tmp_json="${output_json}.tmp"
tmp_markdown="${output_markdown}.tmp"
mkdir -p "$(dirname "${output_json}")" "$(dirname "${output_markdown}")"

python3 -c '
import json, re, sys

input_path, output_path = sys.argv[1], sys.argv[2]
required_event_types = [
    "api_mcp_authentication",
    "identity_authentication",
    "mfa_lifecycle",
    "session_lifecycle",
    "token_lifecycle",
    "idp_config_change",
    "role_grant_change",
    "read_authorization",
    "tenant_switch",
    "sensitive_data_access",
    "ask_search_run",
    "export",
    "bootstrap",
    "break_glass",
    "audit_read",
]

def fail_with(message):
    sys.stderr.write(message + "\n")
    sys.exit(1)

def is_non_negative_int(value):
    return isinstance(value, int) and not isinstance(value, bool) and value >= 0

def is_numeric(value):
    return isinstance(value, (int, float)) and not isinstance(value, bool)

def to_s(value):
    return "" if value is None else str(value)

with open(input_path, "r", encoding="utf-8") as fh:
    manifest = json.load(fh)

schema_version = manifest.get("schema_version")
if not (isinstance(schema_version, int) and not isinstance(schema_version, bool) and schema_version == 1):
    fail_with("manifest schema_version must be 1")

proof_id = to_s(manifest.get("proof_id"))
if not re.fullmatch(r"[A-Za-z0-9._-]+", proof_id):
    fail_with("proof_id must be public-safe")

generated_at = to_s(manifest.get("generated_at"))
if not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z", generated_at):
    fail_with("generated_at must be an RFC3339 UTC second timestamp")

events = manifest.get("audit_events")
if not isinstance(events, list):
    fail_with("audit_events must be an array")

private_pattern = re.compile(
    "|".join([
        r"ghp_[A-Za-z0-9_]+",
        r"github_pat_[A-Za-z0-9_]+",
        r"glpat-[A-Za-z0-9_-]+",
        r"AKIA[0-9A-Z]{16}",
        r"ASIA[0-9A-Z]{16}",
        r"xox[baprs]-[A-Za-z0-9-]+",
        r"Bearer\s+\S+",
        r"https?://\S+",
        r"bolt://\S+",
        r"postgres(?:ql)?://\S+",
        r"arn:(?:aws|aws-us-gov|aws-cn):\S+",
        r"(?:^|[^0-9])[0-9]{12}(?:[^0-9]|$)",
        r"(?:[0-9]{1,3}\.){3}[0-9]{1,3}",
        r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}",
        r"/(?:Users|home|private|var|tmp|Volumes|workspace|workspaces|repos|personal-repos)/\S*",
    ]),
    re.IGNORECASE,
)

seen = {}
event_summaries = []
allowed_decisions = {"allowed", "denied", "unavailable"}
for entry in events:
    event_type = to_s(entry.get("event_type"))
    if event_type not in required_event_types:
        fail_with(f"unknown audit event type: {event_type}")
    if event_type in seen:
        fail_with(f"duplicate audit event type: {event_type}")
    seen[event_type] = True

    record_count = entry.get("record_count")
    if not is_non_negative_int(record_count):
        fail_with(f"record_count must be a non-negative integer for event {event_type}")
    decision_counts = entry.get("decision_counts")
    if decision_counts is None:
        decision_counts = {}
    if not isinstance(decision_counts, dict):
        fail_with(f"decision_counts must be an object for event {event_type}")
    for decision, count in decision_counts.items():
        if decision not in allowed_decisions:
            fail_with(f"unknown decision {decision} for event {event_type}")
        if not is_non_negative_int(count):
            fail_with(f"decision count must be a non-negative integer for event {event_type}")
    if sum(decision_counts.values()) != record_count:
        fail_with(f"decision counts must sum to record_count for event {event_type}")
    if private_pattern.search(json.dumps(entry, separators=(",", ":"))):
        fail_with(f"private-shaped value leaked in audit event summary {event_type}")
    event_summaries.append({
        "event_type": event_type,
        "record_count": record_count,
        "decision_counts": decision_counts,
    })

missing = [et for et in required_event_types if et not in seen]
if missing:
    fail_with("missing required audit event types: " + ", ".join(missing))

ordinary_reads = manifest.get("ordinary_reads") or {}
if ordinary_reads.get("structured_telemetry_only") is not True:
    fail_with("ordinary_reads.structured_telemetry_only must be true")

revocation = manifest.get("revocation") or {}
if revocation.get("eshu_owned_sessions") != "immediate":
    fail_with("revocation.eshu_owned_sessions must be immediate")
if revocation.get("eshu_owned_tokens") != "immediate":
    fail_with("revocation.eshu_owned_tokens must be immediate")
window = revocation.get("external_group_refresh_window_seconds")
if not (is_numeric(window) and window > 0 and window <= 86400):
    fail_with("revocation.external_group_refresh_window_seconds must be between 1 and 86400")
source = to_s(revocation.get("external_group_refresh_window_source"))
if not re.fullmatch(r"[A-Za-z0-9._:-]{1,96}", source):
    fail_with("revocation.external_group_refresh_window_source must be public-safe")
if private_pattern.search(json.dumps(revocation, separators=(",", ":"))):
    fail_with("private-shaped value leaked in revocation summary")

summary = {
    "status": "pass",
    "schema_version": 1,
    "proof_id": proof_id,
    "generated_at": generated_at,
    "required_audit_event_types": required_event_types,
    "audit_event_type_count": len(event_summaries),
    "total_audit_records": sum(int(entry["record_count"]) for entry in event_summaries),
    "ordinary_reads": {
        "structured_telemetry_only": True,
    },
    "revocation": {
        "eshu_owned_sessions": "immediate",
        "eshu_owned_tokens": "immediate",
        "external_group_refresh_window_seconds": window,
        "external_group_refresh_window_source": source,
    },
    "audit_events": event_summaries,
}

with open(output_path, "w", encoding="utf-8") as fh:
    fh.write(json.dumps(summary, indent=2) + "\n")
' "${input}" "${tmp_json}" || die "auth audit proof failed"

jq -r '
	[
		"# Hosted auth audit and revocation proof",
		"",
		"- Status: \(.status)",
		"- Proof ID: \(.proof_id)",
		"- Generated at: \(.generated_at)",
		"- Audit event families: \(.audit_event_type_count)",
		"- Total audit records: \(.total_audit_records)",
		"- Eshu-owned session revocation: \(.revocation.eshu_owned_sessions)",
		"- Eshu-owned token revocation: \(.revocation.eshu_owned_tokens)",
		"- External group refresh window seconds: \(.revocation.external_group_refresh_window_seconds)",
		"",
		"## Audit Event Families",
		"",
		(.audit_events[] | "- \(.event_type): records=\(.record_count)"),
		"",
		"Only aggregate counts and public-safe timing classes are written to this summary."
	] | .[]
' "${tmp_json}" >"${tmp_markdown}"

mv "${tmp_json}" "${output_json}"
mv "${tmp_markdown}" "${output_markdown}"
printf 'verify-hosted-auth-audit-proof: wrote %s and %s\n' "${output_json}" "${output_markdown}"
