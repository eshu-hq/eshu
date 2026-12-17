// pages/catalog/catalogPickerOptions.ts
// Pure helpers that build human-searchable StudioEntityOption lists from the
// loaded repositories, catalog services, and workbench rows so users never
// have to type opaque backend IDs (e.g. "repository:r_2136d26e").

import { shortId, type StudioEntityOption } from "../../components/studio";
import type { ServiceRow } from "../../console/types";

export interface RepositoryOptionSource {
  readonly id: string;
  readonly isDependency?: boolean;
  readonly name: string;
  readonly repoSlug?: string;
  readonly role?: string;
}

const KNOWN_CATALOG_PROVIDERS: readonly string[] = [
  "backstage",
  "opslevel",
  "cortex",
  "port",
  "codeowners",
];

// buildRepositoryOptions maps RepoListItem + ServiceRow repo references to
// human-first combobox options keyed by canonical repository ID.
export function buildRepositoryOptions(
  repositories: readonly RepositoryOptionSource[],
  services: readonly ServiceRow[] = [],
): readonly StudioEntityOption[] {
  const byId = new Map<string, StudioEntityOption>();

  for (const repo of repositories) {
    const id = repo.id.trim();
    if (!id || byId.has(id)) continue;
    const label = repo.name.trim() || id;
    const slug = repo.repoSlug?.trim();
    const badge = repo.role?.trim() || (repo.isDependency ? "dependency" : undefined);
    const subtitle = slug && slug !== label ? slug : label !== id ? shortId(id) : undefined;
    byId.set(id, {
      badge,
      keywords: [repo.name, slug ?? "", id].filter(Boolean),
      label,
      subtitle,
      value: id,
    });
  }

  for (const svc of services) {
    const id = svc.repoId?.trim() ?? "";
    if (!id || byId.has(id)) continue;
    const label = svc.repo?.trim() || id;
    byId.set(id, {
      badge: svc.language || svc.kind || undefined,
      keywords: [svc.name, label, id].filter(Boolean),
      label,
      subtitle: label !== id ? shortId(id) : undefined,
      value: id,
    });
  }

  return Array.from(byId.values()).sort((a, b) => a.label.localeCompare(b.label));
}

// buildServiceOptions maps catalog services to human-searchable combobox
// options keyed by canonical service ID.
export function buildServiceOptions(
  services: readonly ServiceRow[],
): readonly StudioEntityOption[] {
  const byId = new Map<string, StudioEntityOption>();
  for (const svc of services) {
    const id = svc.id.trim();
    if (!id || byId.has(id)) continue;
    byId.set(id, {
      badge: svc.tier || svc.kind || undefined,
      keywords: [svc.name, svc.repo, svc.domain ?? "", svc.language ?? ""].filter(Boolean),
      label: svc.name,
      subtitle: svc.repo || (svc.name !== id ? shortId(id) : undefined),
      value: id,
    });
  }
  return Array.from(byId.values()).sort((a, b) => a.label.localeCompare(b.label));
}

// buildOwnerOptions deduplicates observed owner refs into searchable options.
export function buildOwnerOptions(owners: readonly string[]): readonly StudioEntityOption[] {
  const seen = new Set<string>();
  const out: StudioEntityOption[] = [];
  for (const raw of owners) {
    const owner = raw.trim();
    if (!owner || seen.has(owner)) continue;
    seen.add(owner);
    out.push({ label: owner, value: owner });
  }
  return out.sort((a, b) => a.label.localeCompare(b.label));
}

// buildProviderOptions combines standard catalog providers with any live values.
export function buildProviderOptions(extra: readonly string[] = []): readonly StudioEntityOption[] {
  const seen = new Set<string>();
  const out: StudioEntityOption[] = [];
  for (const raw of [...KNOWN_CATALOG_PROVIDERS, ...extra]) {
    const provider = raw.trim();
    if (!provider || seen.has(provider)) continue;
    seen.add(provider);
    out.push({ label: provider, value: provider });
  }
  return out;
}
