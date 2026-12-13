// api/demoDriftPacketFixture.ts
// One pure model of GET /api/v0/investigations/drift/packet, shared by the
// demo router and the Playwright mock. It mirrors
// go/internal/query/investigation_packet_api_drift.go: the scope is the first
// non-empty of scope_id, account_id, project_id, and subscription_id (else
// 400), provider must be aws, gcp, or azure when set, and a positive
// max_source_facts bounds the source_facts layer (absent or <= 0 leaves it
// unbounded). Each answer is an investigation_evidence_packet.v2 artifact;
// identities are synthetic.

export type DriftPacketModelResult =
  | { readonly ok: true; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly detail: string };

const PROVIDERS = new Set(["aws", "gcp", "azure"]);

const SOURCE_FACTS: readonly Record<string, unknown>[] = [
  { evidence_family: "cloud_runtime_drift", fact_id: "fact:drift:checkout-task-role" },
  { evidence_family: "cloud_runtime_drift", fact_id: "fact:drift:checkout-alb" },
  { evidence_family: "terraform_state_resource", fact_id: "fact:tfstate:checkout-service" },
];

export function driftPacketModel(params: URLSearchParams): DriftPacketModelResult {
  const scope = ["scope_id", "account_id", "project_id", "subscription_id"]
    .map((key) => params.get(key)?.trim() ?? "")
    .find((value) => value !== "");
  if (scope === undefined) {
    return {
      detail: "scope_id, account_id, project_id, or subscription_id is required",
      ok: false,
    };
  }
  const provider = (params.get("provider") ?? "").trim().toLowerCase();
  if (provider !== "" && !PROVIDERS.has(provider)) {
    return { detail: "provider must be one of aws, gcp, or azure", ok: false };
  }
  const rawMax = Number.parseInt(params.get("max_source_facts") ?? "", 10);
  const max = Number.isFinite(rawMax) && rawMax > 0 ? rawMax : 0;
  const facts = max > 0 ? SOURCE_FACTS.slice(0, max) : SOURCE_FACTS;
  const subject: Record<string, string> = { scope_id: scope };
  if (provider !== "") subject.provider = provider;
  const uid = params.get("cloud_resource_uid")?.trim() ?? "";
  if (uid !== "") subject.cloud_resource_uid = uid;
  return {
    data: {
      answer: {
        summary: `Runtime drift for ${scope} has 2 reducer findings with missing Terraform state evidence.`,
        supported: true,
        truth_class: "derived",
      },
      bounds: {
        ...(max > 0 ? { max_source_facts: max } : {}),
        truncated: facts.length < SOURCE_FACTS.length,
      },
      graph_answers: [
        { id: "graph:drift:checkout-alb", present: false, relation: "MANAGED_BY_TERRAFORM" },
      ],
      identity: { family: "drift", scope: subject },
      missing_evidence: [
        { hop: "terraform_state_resource", reason: "no Terraform state resource matched the ARN" },
      ],
      packet_id: `investigation-evidence-packet:drift:${scope}`,
      reducer_decisions: [
        { id: "decision:drift:checkout-task-role", state: "derived" },
        { id: "decision:drift:checkout-alb", state: "rejected" },
      ],
      redaction: { profile: "share_safe_v2" },
      reproduce: [{ kind: "http", route: "/api/v0/investigations/drift/packet" }],
      schema: "investigation_evidence_packet.v2",
      source_facts: facts,
      validation: { valid: true },
    },
    ok: true,
  };
}
