// pages/drift/cloudDriftUrlState.ts
// URL-owned state for the /cloud-drift workbench (#12733). ?tab= selects the
// view and is omitted for the default runtime tab, so existing links such as
// /cloud-drift?account_id=123456789012&provider=aws keep their exact URLs.
// The runtime tab owns provider/account_id/project_id/subscription_id/
// region/scope_id (CloudDriftQuery.ts); the Terraform tab owns the tf_*
// keys, so switching tabs never mixes the two filter sets.
import { isTerraformDriftKind, isTerraformDriftOutcome } from "../../api/terraformConfigStateDrift";
import type {
  TerraformDriftKind,
  TerraformDriftOutcome,
} from "../../api/terraformConfigStateDrift";

export type CloudDriftTab = "runtime" | "terraform" | "packet";

export const CLOUD_DRIFT_TABS: readonly { readonly id: CloudDriftTab; readonly label: string }[] = [
  { id: "runtime", label: "Runtime & unmanaged" },
  { id: "terraform", label: "Terraform config vs state" },
  { id: "packet", label: "Evidence packet" },
];

export function driftTabFromSearch(params: URLSearchParams): CloudDriftTab {
  const raw = params.get("tab");
  return raw === "terraform" || raw === "packet" ? raw : "runtime";
}

/** Returns params with the tab set, dropping ?tab= for the default tab. */
export function driftSearchWithTab(params: URLSearchParams, tab: CloudDriftTab): URLSearchParams {
  const next = new URLSearchParams(params);
  if (tab === "runtime") next.delete("tab");
  else next.set("tab", tab);
  return next;
}

export interface TerraformDriftFilters {
  readonly scopeId: string;
  readonly address: string;
  readonly outcome: TerraformDriftOutcome | "";
  readonly driftKind: TerraformDriftKind | "";
}

export const EMPTY_TERRAFORM_FILTERS: TerraformDriftFilters = {
  address: "",
  driftKind: "",
  outcome: "",
  scopeId: "",
};

const TERRAFORM_KEYS = [
  ["tf_scope_id", "scopeId"],
  ["tf_address", "address"],
  ["tf_outcome", "outcome"],
  ["tf_drift_kind", "driftKind"],
] as const satisfies readonly (readonly [string, keyof TerraformDriftFilters])[];

/**
 * Reads the applied Terraform filters. defaultScopeId (demo mode) fills an
 * unset tf_scope_id; an unknown outcome or drift kind is dropped rather than
 * sent, because the Go handler would reject the outcome with a 400.
 */
export function terraformFiltersFromSearch(
  params: URLSearchParams,
  defaultScopeId: string,
): TerraformDriftFilters {
  const outcome = params.get("tf_outcome") ?? "";
  const driftKind = params.get("tf_drift_kind") ?? "";
  return {
    address: params.get("tf_address") ?? "",
    driftKind: isTerraformDriftKind(driftKind) ? driftKind : "",
    outcome: isTerraformDriftOutcome(outcome) ? outcome : "",
    scopeId: params.get("tf_scope_id") ?? defaultScopeId,
  };
}

/** Returns params with the tf_* filters replaced; other keys are kept. */
export function searchWithTerraformFilters(
  params: URLSearchParams,
  filters: TerraformDriftFilters,
): URLSearchParams {
  const next = new URLSearchParams(params);
  for (const [key, field] of TERRAFORM_KEYS) {
    const value = filters[field].trim();
    if (value === "") next.delete(key);
    else next.set(key, value);
  }
  return next;
}

export function terraformFiltersKey(filters: TerraformDriftFilters): string {
  return TERRAFORM_KEYS.map(([key, field]) => `${key}=${filters[field].trim()}`).join("&");
}
