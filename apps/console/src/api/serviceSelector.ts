// api/serviceSelector.ts
// Helpers for disambiguating same-name services across repositories when
// calling /api/v0/services/{name}/* and /api/v0/investigations/services/{name}.
// Live catalogs return canonical repo-scoped IDs (e.g.
// "workload:repository:r_<hash>:<name>").
//   - /story and /investigations accept ?service_id=<id>.
//   - /context matches w.id = $service_name directly on the path segment.

import type { ServiceRow } from "../console/types";

export function canonicalServiceIdParam(serviceId?: string): string | null {
  const trimmed = (serviceId ?? "").trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("workload:repository:") || trimmed.startsWith("service:repository:")) {
    return trimmed;
  }
  return null;
}

// disambiguatingServiceIdParam accepts any backend-issued workload/service ID
// (including legacy "workload:<name>" handles returned in 409 ambiguous
// candidate lists) for ?service_id= query disambiguation on /story and
// /investigations routes, while still rejecting bare display names.
export function disambiguatingServiceIdParam(serviceId?: string): string | null {
  const trimmed = (serviceId ?? "").trim();
  if (!trimmed) return null;
  if (
    (trimmed.startsWith("workload:") && trimmed.length > "workload:".length) ||
    (trimmed.startsWith("service:") && trimmed.length > "service:".length)
  ) {
    return trimmed;
  }
  return null;
}

export function appendServiceIdQuery(path: string, serviceId?: string): string {
  const canonical = disambiguatingServiceIdParam(serviceId);
  if (!canonical) return path;
  const separator = path.includes("?") ? "&" : "?";
  return `${path}${separator}service_id=${encodeURIComponent(canonical)}`;
}

// serviceContextPathSegment returns the canonical service ID for the
// /api/v0/services/{service_name}/context path when available (Go's
// GetServiceContext matches w.id = $service_name directly and ignores
// ?service_id=), falling back to the trimmed service name otherwise.
export function serviceContextPathSegment(serviceName: string, serviceId?: string): string {
  return canonicalServiceIdParam(serviceId) ?? serviceName.trim();
}

// resolveCatalogServiceId resolves a selector to a catalog row ID only when
// it matches an exact row ID or a unique service name. When multiple catalog
// rows share the same name, it returns undefined rather than silently picking
// an arbitrary workload.
export function resolveCatalogServiceId(
  services: readonly ServiceRow[],
  selector: string,
): string | undefined {
  const trimmed = selector.trim();
  if (!trimmed) return undefined;
  const exactId = services.find((row) => row.id === trimmed);
  if (exactId) return exactId.id;
  const matches = services.filter((row) => row.name === trimmed);
  if (matches.length !== 1) return undefined;
  return matches[0]?.id;
}
