// components/studio/studioEntityOptions.ts
// Shared human-searchable picker option builders for repositories and services.
// Preserves full metadata on first registration and never exposes raw internal
// IDs as the primary label when a human name is available.

import type { StudioEntityOption } from "./StudioEntityPicker";

export interface RepoPickerSource {
  readonly id: string;
  readonly name: string;
  readonly repoSlug?: string;
  readonly role?: string;
}

export interface ServicePickerSource {
  readonly domain?: string;
  readonly id?: string;
  readonly lang?: string;
  readonly name: string;
  readonly owner?: string;
  readonly repo?: string;
}

export function buildRepoPickerOptions(
  repositories: readonly RepoPickerSource[],
): readonly StudioEntityOption[] {
  const seen = new Set<string>();
  const options: StudioEntityOption[] = [];
  for (const repo of repositories) {
    const id = repo.id.trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    const name = repo.name.trim() || id;
    const slug = repo.repoSlug?.trim();
    const subtitle = slug && slug !== name ? slug : id !== name ? id : undefined;
    const keywords = [id, slug, repo.role].filter((v): v is string => Boolean(v));
    options.push({
      badge: repo.role?.trim() || undefined,
      keywords: keywords.length > 0 ? keywords : undefined,
      label: name,
      subtitle,
      value: id,
    });
  }
  return options.sort((a, b) => a.label.localeCompare(b.label));
}

export function buildServicePickerOptions(
  services: readonly ServicePickerSource[],
  valueMode: "id" | "name" = "name",
): readonly StudioEntityOption[] {
  const seen = new Set<string>();
  const options: StudioEntityOption[] = [];
  for (const svc of services) {
    const name = svc.name.trim();
    const id = svc.id?.trim() ?? "";
    const value = valueMode === "id" ? id || name : name || id;
    if (!value || seen.has(value)) continue;
    seen.add(value);
    const label = name || value;
    const subtitleParts = [svc.domain, svc.owner, svc.repo].filter((v): v is string =>
      Boolean(v?.trim()),
    );
    const subtitle =
      subtitleParts.length > 0
        ? subtitleParts.slice(0, 2).join(" · ")
        : id && id !== label
          ? id
          : undefined;
    const keywords = [id, svc.domain, svc.owner, svc.repo, svc.lang].filter((v): v is string =>
      Boolean(v?.trim()),
    );
    options.push({
      badge: svc.lang?.trim() || undefined,
      keywords: keywords.length > 0 ? keywords : undefined,
      label,
      subtitle,
      value,
    });
  }
  return options.sort((a, b) => a.label.localeCompare(b.label));
}
