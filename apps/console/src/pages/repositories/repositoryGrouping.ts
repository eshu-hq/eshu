// pages/repositories/repositoryGrouping.ts
// Pure grouping, filtering, and evidence-label helpers for the Repositories
// page. Groups come from source-backed evidence on each repository record;
// rows without evidence stay explicit rather than being folded into a guess.
import type { RepoListItem } from "../../api/repoCatalog";

export interface RepoGroup {
  readonly key: string;
  readonly source: string;
  readonly truth: string;
  readonly kind: string;
  readonly reason: string;
  readonly repositories: readonly RepoListItem[];
}

export type RepoKindFilter = "all" | "source" | "dependency";

export interface RepoKindCounts {
  readonly all: number;
  readonly source: number;
  readonly dependency: number;
}

const MISSING_EVIDENCE = "missing_evidence";

export function repositoryGroupKey(repository: RepoListItem): string {
  return repository.groupKey.trim() || "Grouping evidence missing";
}

export function repositoryGroups(repositories: readonly RepoListItem[]): readonly RepoGroup[] {
  const grouped = new Map<string, RepoListItem[]>();
  for (const repository of repositories) {
    const key = repositoryGroupKey(repository);
    grouped.set(key, [...(grouped.get(key) ?? []), repository]);
  }
  return [...grouped.entries()]
    .map(([key, groupRepos]) => ({
      key,
      source: repositoryGroupSource(groupRepos),
      truth: repositoryGroupTruth(groupRepos),
      kind: repositoryGroupKind(groupRepos),
      reason: repositoryGroupReason(groupRepos),
      repositories: groupRepos,
    }))
    .sort((a, b) => b.repositories.length - a.repositories.length || a.key.localeCompare(b.key));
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
  return `${repository.name} ${repository.repoSlug}`.toLowerCase().includes(query);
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
