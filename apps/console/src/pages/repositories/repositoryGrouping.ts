// pages/repositories/repositoryGrouping.ts
// Pure grouping, filtering, and evidence-label helpers for the Repositories
// page. Groups come from source-backed evidence on each repository record;
// rows without evidence stay explicit rather than being folded into a guess.
import {
  humanizeGroupKey,
  repoInfraFamilies,
  repoPlatforms,
  repoRole,
  type RepoListItem,
} from "../../api/repoCatalog";

export interface RepoGroup {
  readonly key: string;
  readonly source: string;
  readonly truth: string;
  readonly kind: string;
  readonly reason: string;
  readonly repositories: readonly RepoListItem[];
}

export type RepoKindFilter = "all" | "source" | "dependency";

export type RepoGroupBy = "role" | "platform" | "org" | "cluster";

export const REPO_GROUP_BY_OPTIONS: ReadonlyArray<{
  readonly id: RepoGroupBy;
  readonly label: string;
}> = [
  { id: "role", label: "Role" },
  { id: "platform", label: "Platform" },
  { id: "org", label: "Org / Namespace" },
  { id: "cluster", label: "Dependency cluster" },
];

export interface RepoKindCounts {
  readonly all: number;
  readonly source: number;
  readonly dependency: number;
}

const MISSING_EVIDENCE = "missing_evidence";

export function repositoryGroupKey(repository: RepoListItem): string {
  return (
    humanizeGroupKey(repository.groupKey, repository.groupSource) || "Grouping evidence missing"
  );
}

const ROLE_BUCKETS: ReadonlyArray<{ readonly role: string; readonly key: string }> = [
  { role: "service", key: "Services & Workers" },
  { role: "iac", key: "Infrastructure & GitOps" },
  { role: "library", key: "Shared Libraries" },
  { role: "repository", key: "Repositories" },
];

function groupKeysFor(repository: RepoListItem, groupBy: RepoGroupBy): readonly string[] {
  if (groupBy === "role") {
    const role = repoRole(repository);
    return [ROLE_BUCKETS.find((bucket) => bucket.role === role)?.key ?? "Repositories"];
  }
  if (groupBy === "platform") {
    const platforms = repoPlatforms(repository);
    if (platforms.length > 0) return platforms.map((platform) => platform.toUpperCase());
    return [repoRole(repository) === "iac" ? "IaC / No Runtime" : "No Platform Observed"];
  }
  if (groupBy === "org") {
    if (
      (repository.groupSource === "repo_slug_namespace" ||
        repository.groupSource === "remote_url_owner") &&
      repository.groupKey.trim() !== ""
    ) {
      return [repository.groupKey.trim()];
    }
    const first = repository.repoSlug.split(/[\\/]/).filter(Boolean)[0] ?? "";
    return [first || "Unattributed"];
  }
  return [repositoryGroupKey(repository)];
}

function derivedGroupMeta(groupBy: RepoGroupBy): {
  source: string;
  truth: string;
  kind: string;
  reason: string;
} {
  if (groupBy === "role")
    return {
      source: "repository_role",
      truth: "derived",
      kind: "role",
      reason: "Grouped by the repository role from the live inventory.",
    };
  if (groupBy === "platform")
    return {
      source: "repository_platform",
      truth: "derived",
      kind: "platform",
      reason: "Grouped by observed runtime platform from the live inventory.",
    };
  if (groupBy === "org")
    return {
      source: "repo_slug_namespace",
      truth: "derived",
      kind: "org",
      reason: "Grouped by repository slug namespace or remote owner.",
    };
  return {
    source: MISSING_EVIDENCE,
    truth: MISSING_EVIDENCE,
    kind: "unknown",
    reason: "No source-backed grouping evidence is available.",
  };
}

export function repositoryGroups(
  repositories: readonly RepoListItem[],
  groupBy: RepoGroupBy = "cluster",
): readonly RepoGroup[] {
  const grouped = new Map<string, RepoListItem[]>();
  for (const repository of repositories) {
    for (const key of groupKeysFor(repository, groupBy)) {
      grouped.set(key, [...(grouped.get(key) ?? []), repository]);
    }
  }
  const groups = [...grouped.entries()].map(([key, groupRepos]) => {
    if (groupBy === "cluster") {
      return {
        key,
        source: repositoryGroupSource(groupRepos),
        truth: repositoryGroupTruth(groupRepos),
        kind: repositoryGroupKind(groupRepos),
        reason: repositoryGroupReason(groupRepos),
        repositories: groupRepos,
      };
    }
    const meta = derivedGroupMeta(groupBy);
    // The platform fallback buckets have no observed platform evidence, so
    // they state that plainly instead of borrowing the derived label.
    if (groupBy === "platform" && (key === "IaC / No Runtime" || key === "No Platform Observed")) {
      return {
        key,
        source: MISSING_EVIDENCE,
        truth: "derived",
        kind: meta.kind,
        reason: "No runtime platform was observed for these repositories.",
        repositories: groupRepos,
      };
    }
    if (groupBy === "org" && key === "Unattributed") {
      return {
        key,
        source: MISSING_EVIDENCE,
        truth: MISSING_EVIDENCE,
        kind: meta.kind,
        reason: "No repository slug namespace or remote owner is available.",
        repositories: groupRepos,
      };
    }
    return { key, ...meta, repositories: groupRepos };
  });
  if (groupBy === "role") {
    const order = ROLE_BUCKETS.map((bucket) => bucket.key);
    return groups.sort((a, b) => order.indexOf(a.key) - order.indexOf(b.key));
  }
  return groups.sort(
    (a, b) => b.repositories.length - a.repositories.length || a.key.localeCompare(b.key),
  );
}

export function filterRepositoryGroups(
  groups: readonly RepoGroup[],
  query: string,
): readonly RepoGroup[] {
  if (query === "") return groups;
  const filtered: RepoGroup[] = [];
  for (const group of groups) {
    if (group.key.toLowerCase().includes(query)) {
      filtered.push(group);
      continue;
    }
    const repositories = group.repositories.filter((repository) =>
      repositoryMatchesQuery(repository, query),
    );
    if (repositories.length > 0) filtered.push({ ...group, repositories });
  }
  return filtered;
}

// filterGroupsByKind narrows every group to source or dependency repositories
// and drops groups left empty. "all" returns the input unchanged.
export function filterGroupsByKind(
  groups: readonly RepoGroup[],
  kind: RepoKindFilter,
): readonly RepoGroup[] {
  if (kind === "all") return groups;
  const wantDependency = kind === "dependency";
  const filtered: RepoGroup[] = [];
  for (const group of groups) {
    const repositories = group.repositories.filter(
      (repository) => repository.isDependency === wantDependency,
    );
    if (repositories.length > 0) filtered.push({ ...group, repositories });
  }
  return filtered;
}

export function countRepositoryKinds(groups: readonly RepoGroup[]): RepoKindCounts {
  let dependency = 0;
  let total = 0;
  for (const group of groups) {
    for (const repository of group.repositories) {
      total += 1;
      if (repository.isDependency) dependency += 1;
    }
  }
  return { all: total, source: total - dependency, dependency };
}

// groupEvidenceNote renders the group's evidence as readable lowercase words.
// The raw wire enums stay available to operators through the title attribute
// the caller sets from group.reason.
export function groupEvidenceNote(group: RepoGroup): string {
  if (group.truth === MISSING_EVIDENCE || group.source === MISSING_EVIDENCE) {
    return "grouping evidence missing";
  }
  return `${humanizeEnum(group.truth)} · ${humanizeEnum(group.source)}`;
}

export function groupAccent(index: number): string {
  const colors = ["var(--teal)", "var(--ember)", "var(--blue)", "var(--violet)", "var(--med)"];
  return colors[index % colors.length];
}

function humanizeEnum(value: string): string {
  return value.replace(/[_-]+/g, " ").trim().toLowerCase();
}

function repositoryMatchesQuery(repository: RepoListItem, query: string): boolean {
  const haystack = [
    repository.name,
    repository.repoSlug,
    repository.groupKey,
    repoRole(repository),
    ...repoPlatforms(repository),
    ...repoInfraFamilies(repository),
  ]
    .join(" ")
    .toLowerCase();
  return haystack.includes(query);
}

// List-level filtering keeps the Table view honest when a grouping dimension
// (platform) places one repository in several groups: rows and counts come
// from the flat list, never from flattening groups.
export function filterRepositoriesByQuery(
  repositories: readonly RepoListItem[],
  query: string,
): readonly RepoListItem[] {
  if (query === "") return repositories;
  return repositories.filter(
    (repository) =>
      repositoryMatchesQuery(repository, query) ||
      repositoryGroupKey(repository).toLowerCase().includes(query),
  );
}

export function filterRepositoriesByKind(
  repositories: readonly RepoListItem[],
  kind: RepoKindFilter,
): readonly RepoListItem[] {
  if (kind === "all") return repositories;
  const wantDependency = kind === "dependency";
  return repositories.filter((repository) => repository.isDependency === wantDependency);
}

export function countKindsInList(repositories: readonly RepoListItem[]): RepoKindCounts {
  const dependency = repositories.filter((repository) => repository.isDependency).length;
  return { all: repositories.length, source: repositories.length - dependency, dependency };
}

function repositoryGroupSource(repositories: readonly RepoListItem[]): string {
  return firstGroupField(repositories, (repository) => repository.groupSource) || MISSING_EVIDENCE;
}

function repositoryGroupTruth(repositories: readonly RepoListItem[]): string {
  return firstGroupField(repositories, (repository) => repository.groupTruth) || MISSING_EVIDENCE;
}

function repositoryGroupKind(repositories: readonly RepoListItem[]): string {
  return firstGroupField(repositories, (repository) => repository.groupKind) || "unknown";
}

function repositoryGroupReason(repositories: readonly RepoListItem[]): string {
  return (
    firstGroupField(repositories, (repository) => repository.groupReason) ||
    "No source-backed grouping evidence is available."
  );
}

function firstGroupField(
  repositories: readonly RepoListItem[],
  select: (repository: RepoListItem) => string,
): string {
  for (const repository of repositories) {
    const value = select(repository).trim();
    if (value !== "") return value;
  }
  return "";
}
