import { describe, expect, it } from "vitest";

import {
  countKindsInList,
  countRepositoryKinds,
  filterGroupsByKind,
  filterRepositoriesByKind,
  filterRepositoriesByQuery,
  groupAccent,
  groupEvidenceNote,
  repositoryGroups,
  type RepoGroup,
} from "./repositoryGrouping";
import type { RepoListItem } from "../../api/repoCatalog";

function item(overrides: Partial<RepoListItem> & { id: string }): RepoListItem {
  return {
    name: overrides.id,
    repoSlug: "",
    remoteUrl: "",
    isDependency: false,
    groupKey: "Platform",
    groupSource: "repo_slug_namespace",
    groupTruth: "derived",
    groupKind: "source",
    groupReason: "",
    ...overrides,
  };
}

function group(overrides: Partial<RepoGroup>): RepoGroup {
  return {
    key: "g",
    source: "repo_slug_namespace",
    truth: "derived",
    kind: "source",
    reason: "",
    repositories: [],
    ...overrides,
  };
}

describe("groupEvidenceNote", () => {
  it("humanizes snake_case wire enums", () => {
    expect(groupEvidenceNote(group({ source: "dependency_cluster" }))).toBe(
      "derived · dependency cluster",
    );
    expect(groupEvidenceNote(group({ source: "remote_url_owner" }))).toBe(
      "derived · remote url owner",
    );
  });

  it("states missing evidence plainly when truth or source is missing", () => {
    expect(
      groupEvidenceNote(group({ truth: "missing_evidence", source: "missing_evidence" })),
    ).toBe("grouping evidence missing");
    expect(groupEvidenceNote(group({ source: "missing_evidence" }))).toBe(
      "grouping evidence missing",
    );
  });
});

describe("repositoryGroups", () => {
  it("keeps rows without a group key in an explicit missing-evidence group", () => {
    const groups = repositoryGroups([
      item({ id: "a", groupKey: "", groupSource: "", groupTruth: "" }),
    ]);
    expect(groups).toHaveLength(1);
    expect(groups[0]?.key).toBe("Grouping evidence missing");
    expect(groupEvidenceNote(groups[0] as RepoGroup)).toBe("grouping evidence missing");
  });

  it("orders larger groups first, then by key", () => {
    const groups = repositoryGroups([
      item({ id: "a", groupKey: "B" }),
      item({ id: "b", groupKey: "A" }),
      item({ id: "c", groupKey: "C" }),
      item({ id: "d", groupKey: "C" }),
    ]);
    expect(groups.map((g) => g.key)).toEqual(["C", "A", "B"]);
  });
});

describe("repositoryGroups dimensions", () => {
  it("groups by role into meaningful ordered buckets, skipping empty ones", () => {
    const groups = repositoryGroups(
      [
        item({ id: "lib", role: "library" }),
        item({ id: "svc", role: "service" }),
        item({ id: "plain" }),
        item({ id: "tf", role: "iac" }),
      ],
      "role",
    );
    expect(groups.map((g) => g.key)).toEqual([
      "Services & Workers",
      "Infrastructure & GitOps",
      "Shared Libraries",
      "Repositories",
    ]);
  });

  it("groups by platform once per platform with explicit fallback buckets", () => {
    const multi = item({ id: "multi", role: "service", platforms: ["eks", "ecs"] });
    const groups = repositoryGroups(
      [multi, item({ id: "tf", role: "iac" }), item({ id: "plain" })],
      "platform",
    );
    expect(groups.map((g) => g.key)).toContain("EKS");
    expect(groups.map((g) => g.key)).toContain("ECS");
    expect(groups.map((g) => g.key)).toContain("IaC / No Runtime");
    expect(groups.map((g) => g.key)).toContain("No Platform Observed");
    // The flat list stays deduplicated even though grouping repeats the repo.
    expect(filterRepositoriesByKind([multi], "all")).toHaveLength(1);
    expect(countKindsInList([multi])).toEqual({ all: 1, source: 1, dependency: 0 });
  });

  it("groups by org from the slug namespace, group key, or Unattributed", () => {
    const groups = repositoryGroups(
      [
        item({ id: "a", repoSlug: "platform/a", groupKey: "", groupSource: "" }),
        item({ id: "b", repoSlug: "x/b", groupKey: "Platform", groupSource: "remote_url_owner" }),
        item({ id: "c", repoSlug: "", groupKey: "", groupSource: "" }),
      ],
      "org",
    );
    expect(groups.map((g) => g.key).sort()).toEqual(["Platform", "Unattributed", "platform"]);
  });

  it("keeps the cluster dimension on server group evidence and humanizes legacy prefixes", () => {
    const groups = repositoryGroups(
      [
        item({
          id: "a",
          groupKey: "repository:r_001_infra",
          groupSource: "dependency_cluster",
          groupTruth: "derived",
        }),
        item({ id: "b", groupKey: "", groupSource: "", groupTruth: "" }),
      ],
      "cluster",
    );
    expect(groups.map((g) => g.key)).toContain("r_001_infra");
    expect(groups.map((g) => g.key)).toContain("Grouping evidence missing");
  });

  it("filters the flat list by query across name, slug, platform, and role", () => {
    const repos = [
      item({ id: "svc", name: "svc", platforms: ["eks"] }),
      item({ id: "tf", name: "tf", role: "iac" }),
    ];
    expect(filterRepositoriesByQuery(repos, "eks").map((r) => r.id)).toEqual(["svc"]);
    expect(filterRepositoriesByQuery(repos, "iac").map((r) => r.id)).toEqual(["tf"]);
    expect(filterRepositoriesByQuery(repos, "")).toBe(repos);
  });
});

describe("kind filtering", () => {
  const groups = repositoryGroups([
    item({ id: "src", groupKey: "A" }),
    item({ id: "dep", groupKey: "A", isDependency: true }),
    item({ id: "dep-only", groupKey: "B", isDependency: true }),
  ]);

  it("counts source and dependency repositories", () => {
    expect(countRepositoryKinds(groups)).toEqual({ all: 3, source: 1, dependency: 2 });
  });

  it("narrows groups and drops the ones left empty", () => {
    expect(filterGroupsByKind(groups, "all")).toBe(groups);
    const sources = filterGroupsByKind(groups, "source");
    expect(sources.map((g) => g.key)).toEqual(["A"]);
    expect(sources[0]?.repositories.map((r) => r.id)).toEqual(["src"]);
    const deps = filterGroupsByKind(groups, "dependency");
    expect(deps.map((g) => g.key)).toEqual(["A", "B"]);
  });
});

describe("groupAccent", () => {
  it("cycles through the palette", () => {
    expect(groupAccent(0)).toBe(groupAccent(5));
  });
});
