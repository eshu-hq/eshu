#!/usr/bin/env bash
# Verify a public-safe Okta OIDC live proof summary.

set -euo pipefail

input=""
output_json=""
output_markdown=""

usage() {
	cat <<USAGE
Usage: $(basename "$0") --input <okta-oidc-proof.json> --output-json <summary.json> --output-markdown <summary.md>

The input is an operator-local aggregate proof manifest. Raw Okta domains,
client ids, client secrets, users, groups, OIDC tokens, cookies, private
endpoints, and audit bodies are never copied to the summary output.
USAGE
}

die() {
	printf 'verify-okta-oidc-live-proof: %s\n' "$*" >&2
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
required_steps = [
    "issuer_metadata",
    "jwks_validation",
    "client_redirect_config",
    "authorization_code_login",
    "state_nonce",
    "group_mapping",
    "tenant_workspace_selection",
    "bounded_session_refresh",
    "group_removal_denial",
    "user_revocation_denial",
    "expired_mapping_denial",
    "tombstoned_mapping_denial",
    "revoked_role_target_denial",
    "provider_unavailable_fail_closed",
    "duplicate_refresh_idempotent",
    "tenant_workspace_boundary",
    "no_raw_provider_persistence",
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

def is_public_safe_token(value, max_length=96):
    return isinstance(value, str) and bool(re.fullmatch(rf"[A-Za-z0-9._:-]{{1,{max_length}}}", value))

def is_exact_path(value, expected):
    return isinstance(value, str) and value == expected

private_pattern = re.compile(
    "|".join([
        r"ghp_[A-Za-z0-9_]+",
        r"github_pat_[A-Za-z0-9_]+",
        r"glpat-[A-Za-z0-9_-]+",
        r"AKIA[0-9A-Z]{16}",
        r"ASIA[0-9A-Z]{16}",
        r"xox[baprs]-[A-Za-z0-9-]+",
        r"Bearer\s+\S+",
        r"Authorization:\s*\S+",
        r"Set-Cookie:\s*\S+",
        r"-----BEGIN [A-Z ]+-----",
        r"\b(?:id_token|access_token|refresh_token|client_secret)\b\s*[:=]",
        r"eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+",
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

with open(input_path, "r", encoding="utf-8") as fh:
    manifest = json.load(fh)

schema_version = manifest.get("schema_version")
if not (isinstance(schema_version, int) and not isinstance(schema_version, bool) and schema_version == 1):
    fail_with("manifest schema_version must be 1")

proof_id = to_s(manifest.get("proof_id"))
if private_pattern.search(proof_id):
    fail_with("private-shaped value leaked in proof_id")
if not re.fullmatch(r"okta-oidc-live-proof-[0-9]{8}(?:-[a-f0-9]{64})?", proof_id):
    fail_with("proof_id must be okta-oidc-live-proof-YYYYMMDD or okta-oidc-live-proof-YYYYMMDD-sha256digest")

generated_at = to_s(manifest.get("generated_at"))
if not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z", generated_at):
    fail_with("generated_at must be an RFC3339 UTC second timestamp")

provider = manifest.get("provider") or {}
if private_pattern.search(json.dumps(provider, separators=(",", ":"))):
    fail_with("private-shaped value leaked in provider summary")
if provider.get("provider_kind") != "external_oidc":
    fail_with("provider.provider_kind must be external_oidc")
if to_s(provider.get("issuer_metadata_source_class")) not in {"operator_private_secret", "operator_private_url", "local_private_file"}:
    fail_with("provider.issuer_metadata_source_class must name a private source class")
if to_s(provider.get("client_config_source_class")) not in {"operator_private_secret", "local_private_file"}:
    fail_with("provider.client_config_source_class must name a private source class")
if not is_exact_path(to_s(provider.get("login_path")), "/api/v0/auth/oidc/login"):
    fail_with("provider.login_path must be /api/v0/auth/oidc/login")
if not is_exact_path(to_s(provider.get("callback_path")), "/api/v0/auth/oidc/callback"):
    fail_with("provider.callback_path must be /api/v0/auth/oidc/callback")
if not is_public_safe_token(to_s(provider.get("subject_claim_class")), 64):
    fail_with("provider.subject_claim_class must be public-safe")
if not is_public_safe_token(to_s(provider.get("group_claim_class")), 64):
    fail_with("provider.group_claim_class must be public-safe")
if not re.fullmatch(r"sha256:[a-f0-9]{64}", to_s(provider.get("role_mapping_revision"))):
    fail_with("provider.role_mapping_revision must be a sha256 digest")

revocation = manifest.get("revocation") or {}
if private_pattern.search(json.dumps(revocation, separators=(",", ":"))):
    fail_with("private-shaped value leaked in revocation summary")
window = revocation.get("external_group_refresh_window_seconds")
if not (is_numeric(window) and window > 0 and window <= 86400):
    fail_with("revocation.external_group_refresh_window_seconds must be between 1 and 86400")
if not is_public_safe_token(to_s(revocation.get("external_group_refresh_window_source"))):
    fail_with("revocation.external_group_refresh_window_source must be public-safe")

steps = manifest.get("proof_steps")
if not isinstance(steps, list):
    fail_with("proof_steps must be an array")

seen = {}
step_summaries = []
required_set = set(required_steps)
for entry in steps:
    if private_pattern.search(json.dumps(entry, separators=(",", ":"))):
        fail_with("private-shaped value leaked in proof step entry")
    step = to_s(entry.get("step"))
    if step not in required_set:
        fail_with("unknown proof step")
    if step in seen:
        fail_with(f"duplicate proof step: {step}")
    seen[step] = True
    if entry.get("status") != "pass":
        fail_with(f"proof step {step} must pass")
    count = entry.get("evidence_count")
    if not is_non_negative_int(count):
        fail_with(f"evidence_count must be a non-negative integer for proof step {step}")
    if count <= 0:
        fail_with(f"evidence_count must be positive for proof step {step}")
    step_summaries.append({
        "step": step,
        "status": "pass",
        "evidence_count": count,
    })

missing = [s for s in required_steps if s not in seen]
if missing:
    fail_with("missing required proof steps: " + ", ".join(missing))

public_summary = manifest.get("public_summary") or {}
for field in ("login_count", "denied_count", "refresh_attempt_count", "revoked_session_count"):
    val = public_summary.get(field)
    if not is_non_negative_int(val):
        fail_with(f"public_summary.{field} must be a non-negative integer")
    if val <= 0:
        fail_with(f"public_summary.{field} must be positive")
login_count = public_summary["login_count"]
denied_count = public_summary["denied_count"]
refresh_attempt_count = public_summary["refresh_attempt_count"]
revoked_session_count = public_summary["revoked_session_count"]

role_names = public_summary.get("mapped_role_names")
if role_names is None:
    role_names = []
if not (isinstance(role_names, list) and all(is_public_safe_token(to_s(role), 64) for role in role_names)):
    fail_with("mapped role names must be public-safe")
decision_families = public_summary.get("decision_families")
if decision_families is None:
    decision_families = []
if not (isinstance(decision_families, list) and all(to_s(fam) in {"allowed", "denied", "fail_closed"} for fam in decision_families)):
    fail_with("decision families must be allowed, denied, or fail_closed")
if private_pattern.search(json.dumps(public_summary, separators=(",", ":"))):
    fail_with("private-shaped value leaked in public summary")

order = {s: idx for idx, s in enumerate(required_steps)}
ordered_steps = sorted(step_summaries, key=lambda entry: order[entry["step"]])
summary = {
    "status": "pass",
    "schema_version": 1,
    "proof_id": proof_id,
    "generated_at": generated_at,
    "provider": {
        "provider_kind": "external_oidc",
        "issuer_metadata_source_class": provider.get("issuer_metadata_source_class"),
        "client_config_source_class": provider.get("client_config_source_class"),
        "login_path": provider.get("login_path"),
        "callback_path": provider.get("callback_path"),
        "subject_claim_class": provider.get("subject_claim_class"),
        "group_claim_class": provider.get("group_claim_class"),
        "role_mapping_revision": provider.get("role_mapping_revision"),
    },
    "revocation": {
        "external_group_refresh_window_seconds": window,
        "external_group_refresh_window_source": revocation.get("external_group_refresh_window_source"),
    },
    "required_proof_steps": required_steps,
    "proof_step_count": len(ordered_steps),
    "total_evidence_count": sum(int(entry["evidence_count"]) for entry in ordered_steps),
    "proof_steps": ordered_steps,
    "public_summary": {
        "login_count": login_count,
        "denied_count": denied_count,
        "refresh_attempt_count": refresh_attempt_count,
        "revoked_session_count": revoked_session_count,
        "mapped_role_names": role_names,
        "decision_families": decision_families,
    },
}

with open(output_path, "w", encoding="utf-8") as fh:
    fh.write(json.dumps(summary, indent=2) + "\n")
' "${input}" "${tmp_json}" || die "okta oidc live proof failed"

jq -r '
	[
		"# Okta OIDC live proof",
		"",
		"- Status: \(.status)",
		"- Proof ID: \(.proof_id)",
		"- Generated at: \(.generated_at)",
		"- Provider kind: \(.provider.provider_kind)",
		"- Issuer metadata source class: \(.provider.issuer_metadata_source_class)",
		"- Client config source class: \(.provider.client_config_source_class)",
		"- Login path: \(.provider.login_path)",
		"- Callback path: \(.provider.callback_path)",
		"- Proof steps: \(.proof_step_count)",
		"- Total evidence count: \(.total_evidence_count)",
		"- Login count: \(.public_summary.login_count)",
		"- Denied count: \(.public_summary.denied_count)",
		"- Refresh attempt count: \(.public_summary.refresh_attempt_count)",
		"- Revoked session count: \(.public_summary.revoked_session_count)",
		"- External group refresh window seconds: \(.revocation.external_group_refresh_window_seconds)",
		"",
		"## Proof Steps",
		"",
		(.proof_steps[] | "- \(.step): status=\(.status), evidence=\(.evidence_count)"),
		"",
		"Only aggregate counts, public-safe paths, source classes, role names, decision families, and timing classes are written to this summary."
	] | .[]
' "${tmp_json}" >"${tmp_markdown}"

mv "${tmp_json}" "${output_json}"
mv "${tmp_markdown}" "${output_markdown}"
printf 'verify-okta-oidc-live-proof: wrote %s and %s\n' "${output_json}" "${output_markdown}"
