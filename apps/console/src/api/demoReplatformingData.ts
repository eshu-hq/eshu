// api/demoReplatformingData.ts
// Synthetic replatforming findings and Go wire builders for the demo router
// and the Playwright mock (#12820). Every id is synthetic: documentation-style
// AWS account ids (123456789012 / 210987654321) and demo-* resource names.
// Builders mirror go/internal/query/iac replatforming handlers key-for-key.

export interface DemoReplatformingScope {
  readonly accountId: string;
  readonly region: string;
  readonly scopeId: string;
  readonly service: string;
}

export interface DemoReplatformingFinding {
  readonly accountId: string;
  readonly arn: string;
  readonly environment: string;
  readonly findingKind: string;
  readonly itemId: string;
  readonly missingEvidence: readonly string[];
  readonly owner: string;
  readonly readiness: "import_ready" | "needs_review" | "refused";
  readonly region: string;
  readonly resourceType: string;
  readonly scopeId: string;
  readonly serviceAttribution: string;
  readonly sourceState: string;
}

export const DEMO_REPLATFORMING_SCOPES: readonly DemoReplatformingScope[] = [
  {
    accountId: "123456789012",
    region: "us-east-1",
    scopeId: "aws:123456789012:us-east-1:lambda",
    service: "lambda",
  },
  {
    accountId: "123456789012",
    region: "us-west-2",
    scopeId: "aws:123456789012:us-west-2:s3",
    service: "s3",
  },
  {
    accountId: "210987654321",
    region: "us-east-2",
    scopeId: "aws:210987654321:us-east-2:ec2",
    service: "ec2",
  },
];

export const REPLATFORMING_FINDING_KINDS: readonly string[] = [
  "ambiguous_cloud_resource",
  "orphaned_cloud_resource",
  "unmanaged_cloud_resource",
  "unknown_cloud_resource",
];

export const REPLATFORMING_NON_GOALS: readonly string[] = [
  "does not run Terraform or any migration",
  "does not import resources or mutate cloud state",
  "does not write user repositories",
  "does not promote provider observations to ownership truth without reducer-owned evidence",
];

const environments = ["prod", "staging", "__unattributed__"] as const;
const owners = ["payments-api", "catalog-worker", ""] as const;

/**
 * Builds `count` deterministic findings across the two non-empty scopes; the
 * us-west-2 s3 scope stays authoritative-empty on purpose.
 */
export function demoReplatformingFindings(count: number): readonly DemoReplatformingFinding[] {
  const lambda = DEMO_REPLATFORMING_SCOPES[0];
  const ec2 = DEMO_REPLATFORMING_SCOPES[2];
  if (!lambda || !ec2) return [];
  return Array.from({ length: count }, (_, index) => {
    const scope = index % 3 === 2 ? ec2 : lambda;
    const n = String(index + 1).padStart(3, "0");
    const readiness: DemoReplatformingFinding["readiness"] =
      index % 5 === 4 ? "refused" : index % 3 === 1 ? "needs_review" : "import_ready";
    const sourceState =
      readiness === "refused" ? "rejected" : readiness === "needs_review" ? "ambiguous" : "derived";
    const resourceType = scope.service === "ec2" ? "ec2" : "lambda";
    const arn =
      scope.service === "ec2"
        ? `arn:aws:ec2:${scope.region}:${scope.accountId}:instance/i-demo${n}`
        : `arn:aws:lambda:${scope.region}:${scope.accountId}:function:demo-fn-${n}`;
    const owner = owners[index % owners.length] ?? "";
    return {
      accountId: scope.accountId,
      arn,
      environment: environments[index % environments.length] ?? "__unattributed__",
      findingKind: REPLATFORMING_FINDING_KINDS[index % REPLATFORMING_FINDING_KINDS.length] ?? "",
      itemId: `fact:demo-replatform-${n}`,
      missingEvidence: readiness === "import_ready" ? [] : ["terraform_state_address"],
      owner,
      readiness,
      region: scope.region,
      resourceType,
      scopeId: scope.scopeId,
      serviceAttribution: owner === "" ? "__unattributed__" : owner,
      sourceState,
    };
  });
}

interface Readiness {
  import_ready: number;
  needs_review: number;
  refused: number;
}

function readinessOf(rows: readonly DemoReplatformingFinding[]): Readiness {
  const counts: Readiness = { import_ready: 0, needs_review: 0, refused: 0 };
  for (const row of rows) counts[row.readiness] += 1;
  return counts;
}

function stateCounts(rows: readonly DemoReplatformingFinding[]): Record<string, number> {
  const counts: Record<string, number> = {};
  for (const row of rows) counts[row.sourceState] = (counts[row.sourceState] ?? 0) + 1;
  return counts;
}

function buckets(
  rows: readonly DemoReplatformingFinding[],
  key: (row: DemoReplatformingFinding) => string,
): readonly Record<string, unknown>[] {
  const groups = new Map<string, DemoReplatformingFinding[]>();
  for (const row of rows) {
    const k = key(row);
    groups.set(k, [...(groups.get(k) ?? []), row]);
  }
  return [...groups.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([k, group]) => ({
      key: k,
      readiness: readinessOf(group),
      source_state_counts: stateCounts(group),
      total: group.length,
    }));
}

export interface DemoReplatformingWindow {
  readonly accountId: string;
  readonly findingKinds: readonly string[];
  readonly limit: number;
  readonly offset: number;
  readonly region: string;
  readonly scopeId: string;
}

function paging(window: DemoReplatformingWindow, returned: number, total: number) {
  const truncated = window.offset + returned < total;
  const nextOffset = truncated ? window.offset + returned : null;
  return {
    limit: window.limit,
    next_offset: nextOffset,
    offset: window.offset,
    pagination: {
      has_more: truncated,
      limit: window.limit,
      next_args: nextOffset === null ? null : { offset: nextOffset },
      offset: window.offset,
      returned,
      total_count: total,
      total_count_accuracy: "exact",
    },
    truncated,
  };
}

function scopeEcho(window: DemoReplatformingWindow): Record<string, unknown> {
  return {
    account_id: window.accountId,
    finding_kinds: window.findingKinds,
    region: window.region,
    scope_id: window.scopeId,
  };
}

export function rollupsWire(
  window: DemoReplatformingWindow,
  page: readonly DemoReplatformingFinding[],
  total: number,
): Record<string, unknown> {
  const readiness = readinessOf(page);
  const account = buckets(page, (row) => row.accountId);
  const environment = buckets(page, (row) => row.environment);
  const service = buckets(page, (row) => row.serviceAttribution);
  const scope = window.scopeId || window.accountId;
  return {
    ...scopeEcho(window),
    analysis_status: "replatforming_rollups",
    dimensions: { account, environment, service },
    readiness_totals: readiness,
    rollup_findings_count: page.length,
    source_state_totals: stateCounts(page),
    story: `${total} active AWS replatforming findings matched ${scope}; ${page.length} in this rollup across ${account.length} accounts, ${environment.length} environments, and ${service.length} services (${readiness.import_ready} import-ready, ${readiness.needs_review} need review, ${readiness.refused} refused).`,
    total_findings_count: total,
    truth_basis: "materialized_reducer_rows",
    ...paging(window, page.length, total),
  };
}

function waveFor(row: DemoReplatformingFinding): string {
  if (row.readiness === "import_ready") return "wave-1-early-safe";
  return row.readiness === "needs_review" ? "wave-2-review" : "wave-3-blocked";
}

function blastGroupFor(row: DemoReplatformingFinding): {
  readonly id: string;
  readonly severity: string;
} {
  if (row.readiness === "refused") return { id: "blast-blocked", severity: "blocked" };
  if (row.readiness === "needs_review") return { id: "blast-medium", severity: "medium" };
  return { id: "blast-low", severity: "low" };
}

function planItem(row: DemoReplatformingFinding): Record<string, unknown> {
  const ready = row.readiness === "import_ready";
  const refused = row.readiness === "refused";
  const blast = blastGroupFor(row);
  const refusalReasons = refused ? ["security_review_required"] : ["review_required"];
  const importBlock = `import {\n  to = aws_${row.resourceType}.demo_${row.itemId.slice(-3)}\n  id = "${row.arn}"\n}`;
  return {
    blast_radius_group: blast.id,
    finding_kind: row.findingKind,
    import_candidate: ready
      ? { import_block: importBlock, resource_type: `aws_${row.resourceType}`, status: "ready" }
      : { refusal_reasons: refusalReasons, status: "refused" },
    item_id: row.itemId,
    management_status: "cloud_only",
    ...(row.owner === ""
      ? {}
      : {
          owner_candidates: [
            {
              ...(row.sourceState === "ambiguous"
                ? { ambiguity_reasons: ["multiple_owner_candidates"] }
                : {}),
              confidence: "derived",
              kind: "service",
              value: row.owner,
            },
          ],
        }),
    provider: "aws",
    resource_type: row.resourceType,
    safety_gate: {
      audit_expectation: "read_only_planning",
      outcome: refused ? "security_review_required" : "allowed",
      read_only: true,
      review_required: !ready,
    },
    source_state: row.sourceState,
    stable_id: row.arn,
    wave_id: waveFor(row),
  };
}

export function planWire(
  window: DemoReplatformingWindow,
  scopeKind: string,
  page: readonly DemoReplatformingFinding[],
  total: number,
): Record<string, unknown> {
  const items = page.map(planItem);
  const ready = page.filter((row) => row.readiness === "import_ready").length;
  const refused = page.length - ready;
  const waveIds = ["wave-1-early-safe", "wave-2-review", "wave-3-blocked"];
  const waves = waveIds
    .map((id, index) => ({
      id,
      item_ids: page.filter((row) => waveFor(row) === id).map((row) => row.itemId),
      order: index + 1,
    }))
    .filter((wave) => wave.item_ids.length > 0);
  const blastOrder = [
    { id: "blast-low", severity: "low" },
    { id: "blast-medium", severity: "medium" },
    { id: "blast-blocked", severity: "blocked" },
  ] as const;
  const blastSummaries = blastOrder
    .map((group) => ({
      group_id: group.id,
      item_count: page.filter((row) => blastGroupFor(row).id === group.id).length,
      severity: group.severity,
    }))
    .filter((summary) => summary.item_count > 0);
  return {
    ...scopeEcho(window),
    analysis_status: "replatforming_plan_composition",
    blast_radius_summaries: blastSummaries,
    items_count: items.length,
    plan: {
      contract_version: "v1",
      items,
      non_goals: REPLATFORMING_NON_GOALS,
      scope: { account: window.accountId || undefined, kind: scopeKind },
      waves,
    },
    ready_import_count: ready,
    refused_import_count: refused,
    scope_kind: scopeKind,
    story: `Replatforming plan for ${scopeKind} scope inspected ${total} active IaC management findings and composed ${items.length} migration packet items (${ready} ready import candidates, ${refused} refused).`,
    total_findings_count: total,
    truth_basis: "materialized_reducer_rows",
    wave_summaries: waves.map((wave) => ({
      item_count: wave.item_ids.length,
      order: wave.order,
      wave_id: wave.id,
    })),
    ...paging(window, items.length, total),
  };
}

export function ownershipWire(
  window: DemoReplatformingWindow,
  page: readonly DemoReplatformingFinding[],
  total: number,
): Record<string, unknown> {
  const packets = page.map((row) => ({
    account_id: row.accountId,
    finding_kind: row.findingKind,
    freshness: { state: "fresh" },
    item_id: row.itemId,
    ...(row.missingEvidence.length > 0 ? { missing_evidence: row.missingEvidence } : {}),
    owner_candidates:
      row.owner === "" ? [] : [{ confidence: "derived", kind: "service", value: row.owner }],
    provider: "aws",
    region: row.region,
    resource_type: row.resourceType,
    safety_gate: {
      outcome: row.readiness === "refused" ? "security_review_required" : "allowed",
      read_only: true,
      review_required: row.readiness !== "import_ready",
    },
    source_state: row.sourceState,
    stable_id: row.arn,
  }));
  const ambiguous = page.filter((row) => row.sourceState === "ambiguous").length;
  const unattributed = page.filter((row) => row.owner === "").length;
  const rejected = page.filter((row) => row.readiness === "refused").length;
  const scope = window.scopeId || window.accountId;
  return {
    ...scopeEcho(window),
    ambiguous_count: ambiguous,
    analysis_status: "replatforming_ownership_packets",
    ownership_packets: packets,
    packets_count: packets.length,
    rejected_count: rejected,
    story: `${total} active AWS drift findings matched ${scope}; composed ${packets.length} ownership packets (${ambiguous} ambiguous, ${unattributed} unattributed, ${rejected} refused). Every owner, repository, module, service, and environment value is a candidate, not confirmed ownership.`,
    total_findings_count: total,
    truth_basis: "materialized_reducer_rows",
    unattributed_count: unattributed,
    ...paging(window, packets.length, total),
  };
}
