// api/demoTerraformDriftFixtures.ts
// One pure model of POST /api/v0/terraform/config-state-drift/findings,
// shared by the demo router (demoRouter.ts) and the Playwright mock
// (e2e/mockApiCloudDrift.ts) the way demoTerraformCatalog.ts is, so demo and
// mock answers cannot drift apart. It mirrors
// go/internal/query/terraform/drift/handler.go:
//   - the body decodes with DisallowUnknownFields and Go's field types;
//   - scope_id is required and must be a state_snapshot: scope;
//   - outcome must be exact, derived, ambiguous, or unresolved;
//   - limit <= 0 becomes 100, limit > 500 becomes 500, offset < 0 becomes 0
//     (clamped, never rejected);
//   - drift_kinds is not enum-checked (postgres only trims and de-duplicates
//     it), so an unknown kind simply matches nothing;
//   - outcome_groups count the returned page, sorted by outcome;
//   - truncated/next_offset follow iac.ManagementTruncated/NextOffset
//     (next_offset is null when not truncated).
// A backend scope resolves one way: a resolved scope carries exact/derived
// per-address findings, while an ambiguous or unresolved scope carries one
// finding with no address, drift_kind, or evidence (omitempty on the wire).
// Fixture identities are synthetic (demo-* scopes, example repositories).

export const DEMO_TERRAFORM_DRIFT_SCOPE = "state_snapshot:s3:demo-prod";
export const DEMO_TERRAFORM_DRIFT_AMBIGUOUS_SCOPE = "state_snapshot:s3:demo-shared";
export const DEMO_TERRAFORM_DRIFT_UNRESOLVED_SCOPE = "state_snapshot:gcs:demo-orphan";

const SOURCE = "reducer/terraform_config_state_drift";
const CONFIG_SCOPE = "git-repository-scope:demo-infra-live";
const OUTCOMES = new Set(["exact", "derived", "ambiguous", "unresolved"]);
const ALLOWED_KEYS = new Set(["scope_id", "address", "outcome", "drift_kinds", "limit", "offset"]);

export const TERRAFORM_DRIFT_LIMITATIONS: readonly string[] = [
  "bounded to active Terraform config-vs-state drift reducer facts for the requested state-snapshot scope",
  'outcome is one of: "exact" (a classified per-address finding whose config-side address resolved unambiguously); "derived" (a classified per-address finding whose config-side address depended on an unresolved module-prefix fallback -- a Terraform-Registry-shorthand misclassification or a module chain deeper than the resolver\'s depth bound -- so the address may be wrong; see the finding\'s evidence array for the specific reason); "ambiguous" (backend-owner resolution found more than one candidate config repo; no per-address classification ran); or "unresolved" (backend-owner resolution found zero candidate config repos -- no Eshu-tracked repo declares this backend at all -- so no per-address classification ran)',
  'a scope whose backend never resolves to any config repo is reported as one "unresolved" finding, not an empty page, so it can be told apart from a scope that resolved cleanly and simply has no drift',
  '"stale" is not emitted by this version -- see go/internal/correlation/drift/tfconfigstate/doc.go',
];

type Atom = Readonly<Record<string, unknown>>;
type Row = Readonly<Record<string, unknown>>;

export type TerraformDriftModelResult =
  | { readonly ok: true; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly detail: string };

function atom(id: string, type: string, scope: string, key: string, value: string): Atom {
  return {
    confidence: 1,
    evidence_type: type,
    id,
    key,
    scope_id: scope,
    source_system: SOURCE,
    value,
  };
}

function classified(
  address: string,
  driftKind: string,
  outcome: "exact" | "derived",
  sides: {
    config?: string;
    state?: string;
    prior?: string;
    moduleReason?: string;
    stateModuleReason?: string;
  },
): Row {
  const candidate = `drift:demo-prod-hash:${address}:${driftKind}`;
  const evidence: Atom[] = [
    atom(
      `${candidate}/address`,
      "terraform_drift_address",
      DEMO_TERRAFORM_DRIFT_SCOPE,
      "resource_address",
      address,
    ),
    atom(
      `${candidate}/drift_kind`,
      "terraform_drift_kind",
      DEMO_TERRAFORM_DRIFT_SCOPE,
      "drift_kind",
      driftKind,
    ),
  ];
  if (sides.config !== undefined) {
    evidence.push(
      atom(
        `${candidate}/config`,
        "terraform_config_resource",
        CONFIG_SCOPE,
        "resource_address",
        sides.config,
      ),
    );
    if (sides.moduleReason !== undefined) {
      evidence.push(
        atom(
          `${candidate}/module_resolution`,
          "terraform_module_resolution_confidence",
          CONFIG_SCOPE,
          "module_resolution_reason",
          sides.moduleReason,
        ),
      );
    }
  }
  if (sides.state !== undefined) {
    evidence.push(
      atom(
        `${candidate}/state`,
        "terraform_state_resource",
        DEMO_TERRAFORM_DRIFT_SCOPE,
        "resource_address",
        sides.state,
      ),
    );
    if (sides.stateModuleReason !== undefined) {
      evidence.push(
        atom(
          `${candidate}/module_resolution_state`,
          "terraform_module_resolution_confidence",
          DEMO_TERRAFORM_DRIFT_SCOPE,
          "module_resolution_reason",
          sides.stateModuleReason,
        ),
      );
    }
  }
  if (sides.prior !== undefined) {
    evidence.push(
      atom(
        `${candidate}/prior`,
        "terraform_state_resource_prior_generation",
        DEMO_TERRAFORM_DRIFT_SCOPE,
        "resource_address",
        sides.prior,
      ),
    );
  }
  return {
    address,
    backend_kind: "s3",
    candidate_id: candidate,
    candidate_kind: "terraform_config_state_drift",
    canonical_id: `terraform_config_state_drift:demo-prod-hash:${address}`,
    confidence: 1,
    drift_kind: driftKind,
    evidence,
    fact_id: `fact:tfdrift:${address}:${driftKind}`,
    generation_id: "generation:demo-prod-42",
    locator_hash: "demo-prod-hash",
    outcome,
    scope_id: DEMO_TERRAFORM_DRIFT_SCOPE,
    source_system: SOURCE,
  };
}

const ROWS: readonly Row[] = [
  classified("aws_instance.api", "attribute_drift", "exact", {
    config: "aws_instance.api",
    prior: "aws_instance.api",
    state: "aws_instance.api",
  }),
  classified("aws_s3_bucket.audit_logs", "added_in_state", "exact", {
    state: "aws_s3_bucket.audit_logs",
  }),
  classified("aws_iam_role.legacy_batch", "removed_from_config", "exact", {
    prior: "aws_iam_role.legacy_batch",
    state: "aws_iam_role.legacy_batch",
  }),
  classified("aws_security_group.edge", "removed_from_state", "exact", {
    config: "aws_security_group.edge",
    prior: "aws_security_group.edge",
  }),
  classified("aws_subnet.private", "added_in_config", "derived", {
    config: "aws_subnet.private",
    moduleReason: "registry_shorthand_misclassified",
  }),
  classified("module.network.aws_subnet.private", "added_in_state", "derived", {
    state: "module.network.aws_subnet.private",
    stateModuleReason: "registry_shorthand_misclassified",
  }),
  {
    ambiguous_owner_candidates: [
      { path: "envs/prod", repo_id: "repository:demo-infra-live" },
      { path: "stacks/shared", repo_id: "repository:demo-platform-stacks" },
    ],
    backend_kind: "s3",
    candidate_id: "drift-owner:demo-shared-hash:ambiguous",
    candidate_kind: "terraform_config_state_drift",
    canonical_id: "terraform_config_state_drift:demo-shared-hash:ambiguous",
    confidence: 0.5,
    fact_id: "fact:tfdrift:demo-shared:ambiguous",
    generation_id: "generation:demo-shared-7",
    locator_hash: "demo-shared-hash",
    outcome: "ambiguous",
    scope_id: DEMO_TERRAFORM_DRIFT_AMBIGUOUS_SCOPE,
    source_system: SOURCE,
  },
  {
    backend_kind: "gcs",
    candidate_id: "drift-owner:demo-orphan-hash:unresolved",
    candidate_kind: "terraform_config_state_drift",
    canonical_id: "terraform_config_state_drift:demo-orphan-hash:unresolved",
    confidence: 0,
    fact_id: "fact:tfdrift:demo-orphan:unresolved",
    generation_id: "generation:demo-orphan-3",
    locator_hash: "demo-orphan-hash",
    outcome: "unresolved",
    scope_id: DEMO_TERRAFORM_DRIFT_UNRESOLVED_SCOPE,
    source_system: SOURCE,
  },
];

/** Answers one config-state drift request the way the Go handler would. */
export function terraformConfigStateDriftModel(body: unknown): TerraformDriftModelResult {
  const decoded = decodeRequest(body);
  if (!decoded.ok) return decoded;
  const req = decoded.request;
  const scopeId = req.scopeId.trim();
  const address = req.address.trim();
  const outcome = req.outcome.trim();
  if (scopeId === "") return { detail: "scope_id is required", ok: false };
  if (!scopeId.startsWith("state_snapshot:")) {
    return { detail: "scope_id must be a state_snapshot scope", ok: false };
  }
  if (outcome !== "" && !OUTCOMES.has(outcome)) {
    return { detail: "outcome must be exact, derived, ambiguous, or unresolved", ok: false };
  }
  const limit = req.limit <= 0 ? 100 : Math.min(req.limit, 500);
  const offset = Math.max(req.offset, 0);
  const kinds = new Set((req.driftKinds ?? []).map((kind) => kind.trim()).filter(Boolean));
  const matched = ROWS.filter(
    (row) =>
      row.scope_id === scopeId &&
      (address === "" || row.address === address) &&
      (outcome === "" || row.outcome === outcome) &&
      (kinds.size === 0 || kinds.has(typeof row.drift_kind === "string" ? row.drift_kind : "")),
  );
  const page = matched.slice(offset, offset + limit);
  const truncated = offset + page.length < matched.length;
  return {
    data: {
      address,
      analysis_status: "materialized_terraform_config_state_drift",
      drift_findings: page,
      drift_kinds: req.driftKinds,
      findings_count: page.length,
      graph_projection_note:
        "read-model-backed drift surface; graph projection remains deferred, mirroring the AWS and multi-cloud runtime drift domains",
      limit,
      limitations: TERRAFORM_DRIFT_LIMITATIONS,
      next_offset: truncated ? offset + page.length : null,
      offset,
      outcome,
      outcome_groups: outcomeGroups(page),
      scope_id: scopeId,
      story: `${matched.length} active Terraform config-vs-state drift findings matched ${scopeId}; ${page.length} returned in this page.`,
      total_findings_count: matched.length,
      truncated,
      truth_basis: "materialized_reducer_rows",
    },
    ok: true,
  };
}

function outcomeGroups(page: readonly Row[]): readonly Record<string, unknown>[] {
  const counts = new Map<string, number>();
  for (const row of page) {
    const key = String(row.outcome);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return [...counts.keys()].sort().map((key) => ({ count: counts.get(key), outcome: key }));
}

interface DecodedRequest {
  readonly scopeId: string;
  readonly address: string;
  readonly outcome: string;
  readonly driftKinds: readonly string[] | null;
  readonly limit: number;
  readonly offset: number;
}

const GO_TYPE = "drift.terraformConfigStateDriftRequest";

function decodeRequest(
  body: unknown,
):
  | { readonly ok: true; readonly request: DecodedRequest }
  | { readonly ok: false; readonly detail: string } {
  if (body === undefined) return { detail: "invalid JSON: EOF", ok: false };
  if (body === null) {
    return {
      ok: true,
      request: { address: "", driftKinds: null, limit: 0, offset: 0, outcome: "", scopeId: "" },
    };
  }
  if (typeof body !== "object" || Array.isArray(body)) {
    return {
      detail: `invalid JSON: json: cannot unmarshal ${jsonKind(body)} into Go value of type ${GO_TYPE}`,
      ok: false,
    };
  }
  const record = body as Record<string, unknown>;
  for (const key of Object.keys(record)) {
    if (!ALLOWED_KEYS.has(key))
      return { detail: `invalid JSON: json: unknown field "${key}"`, ok: false };
  }
  const fail = (field: string, goType: string): { ok: false; detail: string } => ({
    detail: `invalid JSON: json: cannot unmarshal ${jsonKind(record[field])} into Go struct field ${GO_TYPE}.${field} of type ${goType}`,
    ok: false,
  });
  for (const field of ["scope_id", "address", "outcome"]) {
    const value = record[field];
    if (value !== undefined && value !== null && typeof value !== "string")
      return fail(field, "string");
  }
  for (const field of ["limit", "offset"]) {
    const value = record[field];
    if (value !== undefined && value !== null && !Number.isInteger(value))
      return fail(field, "int");
  }
  const kinds = record.drift_kinds;
  if (kinds !== undefined && kinds !== null) {
    if (!Array.isArray(kinds)) return fail("drift_kinds", "[]string");
    if (kinds.some((kind) => typeof kind !== "string")) return fail("drift_kinds", "string");
  }
  return {
    ok: true,
    request: {
      address: stringField(record.address),
      driftKinds: Array.isArray(kinds) ? (kinds as string[]) : null,
      limit: typeof record.limit === "number" ? record.limit : 0,
      offset: typeof record.offset === "number" ? record.offset : 0,
      outcome: stringField(record.outcome),
      scopeId: stringField(record.scope_id),
    },
  };
}

function stringField(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function jsonKind(value: unknown): string {
  if (Array.isArray(value)) return "array";
  if (typeof value === "number") return "number";
  if (typeof value === "boolean") return "bool";
  if (typeof value === "string") return "string";
  return "object";
}
