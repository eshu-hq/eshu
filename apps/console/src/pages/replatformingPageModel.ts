import type { ReplatformingFormState } from "./ReplatformingFilters";
import type { ReplatformingInput, ReplatformingScopeKind } from "../api/replatforming";
import type { ReplatformingSelectorInventory } from "../api/replatformingSelectors";

const scopeKinds: readonly ReplatformingScopeKind[] = ["account", "region", "service"];

function normalizedOffset(raw: string | null): string {
  const trimmed = raw?.trim() ?? "";
  if (!/^[0-9]+$/.test(trimmed)) return "0";
  const parsed = Number(trimmed);
  return Number.isSafeInteger(parsed) && parsed >= 0 ? String(parsed) : "0";
}

export function formFromSearch(params: URLSearchParams): ReplatformingFormState {
  return {
    accountId: params.get("account_id") ?? "",
    findingKinds: params.get("finding_kinds") ?? "",
    limit: params.get("limit") ?? "100",
    offset: normalizedOffset(params.get("offset")),
    region: params.get("region") ?? "",
    scopeId: params.get("scope_id") ?? "",
    scopeKind: scopeKind(params.get("scope_kind")),
  };
}

export function inputFromForm(form: ReplatformingFormState): ReplatformingInput {
  return {
    accountId: form.accountId,
    findingKinds: form.findingKinds
      .split(",")
      .map((kind) => kind.trim())
      .filter(Boolean),
    limit: optionalNumber(form.limit),
    offset: optionalNumber(form.offset),
    region: form.region,
    scopeId: form.scopeId,
    scopeKind: form.scopeKind,
  };
}

// searchFromForm serializes the submitted scope. `tab` is written only for a
// non-default workbench tab, so the default Rollups URL keeps its pre-#12820
// shape (scope_kind=...&account_id=...&offset=...).
export function searchFromForm(form: ReplatformingFormState, tab?: string): URLSearchParams {
  const params = new URLSearchParams();
  params.set("scope_kind", form.scopeKind);
  addParam(params, "scope_id", form.scopeId);
  addParam(params, "account_id", form.accountId);
  addParam(params, "region", form.region);
  addParam(params, "finding_kinds", form.findingKinds);
  if (tab !== undefined && tab !== "" && tab !== "rollups") params.set("tab", tab);
  if (form.limit.trim() !== "" && form.limit.trim() !== "100") {
    params.set("limit", form.limit.trim());
  }
  if (form.offset.trim() !== "" && form.offset.trim() !== "0") {
    params.set("offset", form.offset.trim());
  }
  return params;
}

export function hasAnchor(form: ReplatformingFormState): boolean {
  if (form.scopeKind === "service") return form.scopeId.trim() !== "";
  if (form.scopeKind === "region") {
    return form.accountId.trim() !== "" && form.region.trim() !== "";
  }
  return form.accountId.trim() !== "";
}

// inventoryStatus describes the selector inventory only; each workbench tab
// reports its own loading, zero-finding, and truncation state.
export function inventoryStatus(
  inventory: ReplatformingSelectorInventory | null,
  inventoryLoading: boolean,
  anchored: boolean,
): string {
  if (inventoryLoading) return "Loading selector inventory...";
  if (inventory?.readiness.state === "collector_evidence_absent") {
    return (
      inventory.readiness.detail ||
      "No active AWS collector evidence is available for replatforming review."
    );
  }
  if (inventory?.readiness.state === "no_authorized_scopes") {
    return inventory.readiness.detail || "No AWS collector scopes are authorized for this session.";
  }
  if (inventory !== null && inventory.truncated) {
    return `Showing the first ${inventory.limit} authorized scopes. Narrow the selection or use an exact authorized scope if the required choice is not listed.`;
  }
  if (!anchored && inventory !== null) {
    return (
      inventory.readiness.nextAction ||
      "Choose an account, region, or source scope to review a bounded plan."
    );
  }
  return "";
}

export function optionalNumber(value: string): number | undefined {
  const trimmed = value.trim();
  if (trimmed.length === 0) return undefined;
  const parsed = Number(trimmed);
  return Number.isFinite(parsed) ? parsed : undefined;
}

export function formatLabel(value: string): string {
  return value.replace(/_/g, " ");
}

export function classToken(value: string): string {
  return value.toLowerCase().replace(/[^a-z0-9_-]/g, "-");
}

export function shortStableId(value: string): string {
  if (value.length <= 72) return value;
  return `${value.slice(0, 69)}...`;
}

function scopeKind(value: string | null): ReplatformingScopeKind {
  return scopeKinds.includes(value as ReplatformingScopeKind)
    ? (value as ReplatformingScopeKind)
    : "account";
}

function addParam(params: URLSearchParams, key: string, value: string): void {
  const trimmed = value.trim();
  if (trimmed.length > 0) params.set(key, trimmed);
}
