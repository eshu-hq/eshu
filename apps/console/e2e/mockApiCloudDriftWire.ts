// mockApiCloudDriftWire.ts — Shared decoding and response shaping for the
// /cloud-drift Playwright mocks (mockApiCloudDrift.ts). decodeStrict mirrors
// querycontract.ReadJSON (DisallowUnknownFields plus Go's type-mismatch text),
// normalizeKinds mirrors iac.NormalizeManagementFindingKinds, and the group
// helpers mirror the Go response group builders they name.

import { envelope } from "./mockApi.ts";

export type Wire = Readonly<Record<string, unknown>>;
export type FieldType = "string" | "int" | "[]string";

export interface CloudDriftMockResponse {
  readonly body: unknown;
  readonly status: number;
}

const ALLOWED_KINDS = new Set([
  "ambiguous_cloud_resource",
  "image_version_drift",
  "orphaned_cloud_resource",
  "unknown_cloud_resource",
  "unmanaged_cloud_resource",
  "value_comparison_inconclusive",
]);

export function evidenceGroups(evidence: readonly Wire[]): readonly Wire[] | null {
  if (evidence.length === 0) return null;
  const byLayer = new Map<string, Wire[]>();
  for (const atom of evidence) {
    const layer = evidenceLayer(String(atom.evidence_type));
    byLayer.set(layer, [...(byLayer.get(layer) ?? []), atom]);
  }
  return [...byLayer.keys()].sort().map((layer) => ({
    count: byLayer.get(layer)?.length ?? 0,
    evidence: byLayer.get(layer),
    layer,
  }));
}

// evidenceLayer mirrors managementEvidenceLayer in management_surface.go.
export function evidenceLayer(type: string): string {
  const kind = type.trim().toLowerCase();
  if (kind.startsWith("aws_raw_tag")) return "raw_tags";
  if (kind.startsWith("aws_cloud")) return "cloud";
  if (kind.startsWith("terraform_state")) return "terraform_state";
  if (kind.startsWith("terraform_config")) return "terraform_config";
  if (kind.includes("ambiguous") || kind.includes("coverage_gap")) return "management_status";
  return "other";
}

export function decodeStrict(
  body: unknown,
  goType: string,
  fields: Readonly<Record<string, FieldType>>,
): { readonly ok: true; readonly record: Wire } | { readonly ok: false; readonly detail: string } {
  if (body === undefined) return fail("invalid JSON: EOF");
  if (body === null) return { ok: true, record: {} };
  if (typeof body !== "object" || Array.isArray(body)) {
    return fail(
      `invalid JSON: json: cannot unmarshal ${jsonKind(body)} into Go value of type ${goType}`,
    );
  }
  const record = body as Wire;
  for (const [key, value] of Object.entries(record)) {
    const type = fields[key];
    if (type === undefined) return fail(`invalid JSON: json: unknown field "${key}"`);
    if (value === null || typesMatch(type, value)) continue;
    const element = type === "[]string" && Array.isArray(value) ? "string" : type;
    const kind =
      type === "[]string" && Array.isArray(value)
        ? jsonKind(value.find((v) => typeof v !== "string"))
        : jsonKind(value);
    return fail(
      `invalid JSON: json: cannot unmarshal ${kind} into Go struct field ${goType}.${key} of type ${element}`,
    );
  }
  return { ok: true, record };
}

export function typesMatch(type: FieldType, value: unknown): boolean {
  if (type === "string") return typeof value === "string";
  if (type === "int") return Number.isInteger(value);
  return Array.isArray(value) && value.every((item) => typeof item === "string");
}

export function jsonKind(value: unknown): string {
  if (typeof value === "number") return "number";
  if (typeof value === "boolean") return "bool";
  if (typeof value === "string") return "string";
  return Array.isArray(value) ? "array" : "object";
}

export function normalizeKinds(
  raw: unknown,
):
  | { readonly ok: true; readonly kinds: readonly string[] }
  | { readonly ok: false; readonly detail: string } {
  const list = Array.isArray(raw) ? (raw as string[]) : [];
  const kinds = new Set<string>();
  for (const entry of list) {
    const kind = entry.trim().toLowerCase();
    if (kind === "") continue;
    if (!ALLOWED_KINDS.has(kind)) return fail(`unsupported finding_kind "${kind}"`);
    kinds.add(kind);
  }
  return { kinds: [...kinds].sort(), ok: true };
}

export function bounds(req: Wire): { readonly limit: number; readonly offset: number } {
  const rawLimit = typeof req.limit === "number" ? req.limit : 0;
  const rawOffset = typeof req.offset === "number" ? req.offset : 0;
  return { limit: rawLimit <= 0 ? 100 : Math.min(rawLimit, 500), offset: Math.max(rawOffset, 0) };
}

export function groupBy(
  rows: readonly Wire[],
  key: string,
  member: string,
  membersKey: string,
): readonly Wire[] {
  const groups = new Map<string, string[]>();
  for (const row of rows) {
    const value = String(row[key] ?? "");
    groups.set(value, [...(groups.get(value) ?? []), String(row[member] ?? "")]);
  }
  return [...groups.keys()].sort().map((value) => ({
    count: groups.get(value)?.length ?? 0,
    [key]: value,
    [membersKey]: [...(groups.get(value) ?? [])].sort(),
  }));
}

// findingGroups mirrors managementFindingGroups: one group per (status, kind).
export function findingGroups(rows: readonly Wire[]): readonly Wire[] {
  const groups = new Map<string, { status: string; kind: string; arns: string[] }>();
  for (const row of rows) {
    const status = String(row.management_status ?? "");
    const kind = String(row.finding_kind ?? "");
    const key = `${status}\u0000${kind}`;
    const group = groups.get(key) ?? { arns: [], kind, status };
    group.arns.push(String(row.arn ?? ""));
    groups.set(key, group);
  }
  return [...groups.keys()].sort().map((key) => {
    const group = groups.get(key) ?? { arns: [], kind: "", status: "" };
    return {
      arns: [...group.arns].sort(),
      count: group.arns.length,
      finding_kind: group.kind,
      management_status: group.status,
    };
  });
}

export function nextOffset(offset: number, returned: number, total: number): number | null {
  return offset + returned < total ? offset + returned : null;
}

export function text(record: Wire, key: string): string {
  const value = record[key];
  return typeof value === "string" ? value.trim() : "";
}

export function fail(detail: string): { readonly ok: false; readonly detail: string } {
  return { detail, ok: false };
}

export function ok(data: unknown, capability: string): CloudDriftMockResponse {
  return { body: envelope(data, capability), status: 200 };
}

export function badRequest(detail: string): CloudDriftMockResponse {
  return { body: { detail, error: "Bad Request" }, status: 400 };
}

export function contractError(message: string, capability: string): CloudDriftMockResponse {
  return {
    body: {
      data: null,
      error: {
        capability,
        code: "invalid_argument",
        message,
        profiles: { current: "e2e", required: "local_authoritative" },
      },
      truth: null,
    },
    status: 400,
  };
}
