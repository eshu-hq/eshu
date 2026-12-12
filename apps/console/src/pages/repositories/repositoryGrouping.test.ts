import { describe, expect, it } from "vitest";

import {
  countRepositoryKinds,
  filterGroupsByKind,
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
