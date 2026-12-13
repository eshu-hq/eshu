// pages/secretsIam/secretsIamTabState.ts
// URL query-param state, tab definitions, and label/tone helpers for the
// 5-tab Secrets & IAM Posture Workbench (#12766).

export type SecretsIamTab = "overview" | "chains" | "paths" | "privileges" | "gaps";

export const SECRETS_IAM_TABS: readonly {
  readonly id: SecretsIamTab;
  readonly label: string;
}[] = [
  { id: "overview", label: "Overview" },
  { id: "chains", label: "Trust chains" },
  { id: "paths", label: "Secret access paths" },
  { id: "privileges", label: "Privilege posture" },
  { id: "gaps", label: "Posture gaps" },
];

export const SECRETS_IAM_STATES = [
  "",
  "exact",
  "partial",
  "unresolved",
  "stale",
  "permission_hidden",
  "unsupported",
] as const;

export interface SecretsIamQueryState {
  readonly chainId: string;
  readonly gapId: string;
  readonly gapType: string;
  readonly iamRoleFingerprint: string;
  readonly limit: string;
  readonly observationId: string;
  readonly pathId: string;
  readonly riskType: string;
  readonly scopeId: string;
  readonly serviceAccountJoinKey: string;
  readonly severity: string;
  readonly state: string;
  readonly tab: SecretsIamTab;
  readonly vaultMountJoinKey: string;
  readonly workloadObjectId: string;
}

const VALID_TABS = new Set<string>(SECRETS_IAM_TABS.map((t) => t.id));

export function tabFromSearch(params: URLSearchParams): SecretsIamTab {
  const raw = (params.get("tab") ?? "").trim().toLowerCase();
  return VALID_TABS.has(raw) ? (raw as SecretsIamTab) : "overview";
}

export function queryStateFromSearch(params: URLSearchParams): SecretsIamQueryState {
  return {
    chainId: (params.get("chain_id") ?? "").trim(),
    gapId: (params.get("gap_id") ?? "").trim(),
    gapType: (params.get("gap_type") ?? "").trim(),
    iamRoleFingerprint: (params.get("iam_role_fingerprint") ?? "").trim(),
    limit: (params.get("limit") ?? "25").trim() || "25",
    observationId: (params.get("observation_id") ?? "").trim(),
    pathId: (params.get("path_id") ?? "").trim(),
    riskType: (params.get("risk_type") ?? "").trim(),
    scopeId: (params.get("scope_id") ?? "").trim(),
    serviceAccountJoinKey: (params.get("service_account_join_key") ?? "").trim(),
    severity: (params.get("severity") ?? "").trim(),
    state: (params.get("state") ?? "").trim(),
    tab: tabFromSearch(params),
    vaultMountJoinKey: (params.get("vault_mount_join_key") ?? "").trim(),
    workloadObjectId: (params.get("workload_object_id") ?? "").trim(),
  };
}

export function buildSearchParams(
  current: URLSearchParams,
  patch: Readonly<Record<string, string | null | undefined>>,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(patch)) {
    const trimmed = (value ?? "").trim();
    if (
      trimmed === "" ||
      (key === "tab" && trimmed === "overview") ||
      (key === "limit" && trimmed === "25")
    ) {
      next.delete(key);
    } else {
      next.set(key, trimmed);
    }
  }
  return next;
}

export function clampLimitNumber(raw: string): number {
  const parsed = Number(raw.trim());
  if (!Number.isFinite(parsed)) return 25;
  return Math.max(1, Math.min(200, Math.trunc(parsed)));
}

export function formatSecretsLabel(value: string): string {
  return value.replace(/_/g, " ");
}

export function stateBadgeTone(value: string): "teal" | "warn" | "crit" | "neutral" {
  const norm = value.trim().toLowerCase();
  if (norm === "exact" || norm === "allow_service" || norm === "exact_bucket_policy") return "teal";
  if (
    norm === "permission_hidden" ||
    norm === "unsupported" ||
    norm === "critical" ||
    norm === "high" ||
    norm === "allow_public"
  ) {
    return "crit";
  }
  if (
    norm === "partial" ||
    norm === "unresolved" ||
    norm === "stale" ||
    norm === "medium" ||
    norm === "allow_cross_account" ||
    norm === "partial_condition"
  ) {
    return "warn";
  }
  return "neutral";
}

export function shortSecretsValue(value: string, max = 52): string {
  if (value.length <= max) return value;
  return `${value.slice(0, max - 3)}...`;
}
