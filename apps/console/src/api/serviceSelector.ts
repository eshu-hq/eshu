// api/serviceSelector.ts
// Helpers for disambiguating same-name services across repositories when
// calling /api/v0/services/{name}/* and /api/v0/investigations/services/{name}.
// Live catalogs return canonical repo-scoped IDs (e.g.
// "workload:repository:r_<hash>:<name>"). Passing ?service_id=<id> preserves
// human-readable URLs while preventing HTTP 409 ambiguity errors on live data.

import type { ServiceRow } from "../console/types";

export function canonicalServiceIdParam(serviceId?: string): string | null {
  const trimmed = (serviceId ?? "").trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("workload:repository:") || trimmed.startsWith("service:repository:")) {
    return trimmed;
  }
  return null;
}

export function appendServiceIdQuery(path: string, serviceId?: string): string {
  const canonical = canonicalServiceIdParam(serviceId);
  if (!canonical) return path;
  const separator = path.includes("?") ? "&" : "?";
  return `${path}${separator}service_id=${encodeURIComponent(canonical)}`;
}

export function resolveCatalogServiceId(
  services: readonly ServiceRow[],
  selector: string,
): string | undefined {
  const trimmed = selector.trim();
  if (!trimmed) return undefined;
  const exactId = services.find((row) => row.id === trimmed);
  if (exactId) return exactId.id;
  const byName = services.find((row) => row.name === trimmed);
  return byName?.id;
}
