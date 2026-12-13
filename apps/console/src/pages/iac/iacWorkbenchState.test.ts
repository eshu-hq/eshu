import { describe, expect, it } from "vitest";

import {
  iacSearchFromView,
  iacSearchWithTab,
  iacTabFromSearch,
  iacViewFromSearch,
  iacViewKey,
  matchesIacRow,
} from "./iacFilters";
import { iacModuleImpactPath, iacResourcePivots, iacSourcePath } from "./iacLinks";
import {
  catalogScopeKey,
  EMPTY_PROVIDER_FILTERS,
  moduleFilterError,
  providerCatalogQuery,
  providerFilterError,
} from "./terraformCatalogFilters";
import type { IacResourceRow } from "../../console/types";

const row: IacResourceRow = {
  category: "",
  id: "m1",
  kind: "module",
  lineNumber: 4,
  module: "",
  name: "vpc",
  provider: "",
  relativePath: "network.tf",
  repoId: "repository:r1",
  resourceName: "",
  service: "",
  source: "registry.example.test/sample/vpc/aws",
  type: "",
  version: "5.1.2",
};

describe("iac URL state", () => {
  it("reads all five kinds and falls back to resource for unknown kinds", () => {
    for (const kind of ["resource", "module", "data-source", "state-resource", "backend"]) {
      expect(iacViewFromSearch(new URLSearchParams({ kind })).filters.kind).toBe(kind);
    }
    expect(iacViewFromSearch(new URLSearchParams({ kind: "provider" })).filters.kind).toBe(
      "resource",
    );
  });

  it("omits the default tab and preserves other params when switching tabs", () => {
    const params = new URLSearchParams("q=logs&kind=resource");
    expect(iacSearchWithTab(params, "modules").toString()).toBe("q=logs&kind=resource&tab=modules");
    expect(iacSearchWithTab(new URLSearchParams("tab=modules&q=a"), "resources").toString()).toBe(
      "q=a",
    );
    expect(iacTabFromSearch(new URLSearchParams("tab=providers"))).toBe("providers");
    expect(iacTabFromSearch(new URLSearchParams("tab=bogus"))).toBe("resources");
  });

  it("gives equal views equal keys regardless of the tab param", () => {
    const view = iacViewFromSearch(new URLSearchParams("q=logs&tab=resources"));
    expect(iacViewKey(view)).toBe("q=logs&kind=resource");
    expect(iacViewKey(view)).toBe(iacSearchFromView(view.filters, view.query).toString());
  });

  it("matches module source and version in local search", () => {
    const filters = iacViewFromSearch(new URLSearchParams("kind=module")).filters;
    expect(matchesIacRow(row, "sample/vpc", filters)).toBe(true);
    expect(matchesIacRow(row, "5.1.2", filters)).toBe(true);
    expect(matchesIacRow(row, "missing", filters)).toBe(false);
  });
});

describe("iac pivots and links", () => {
  it("anchors source links only at positive lines", () => {
    expect(iacSourcePath("repository:r1", "main.tf", 12)).toBe(
      "/repositories/repository%3Ar1/source?path=main.tf&lineStart=12",
    );
    expect(iacSourcePath("repository:r1", "main.tf", 0)).toBe(
      "/repositories/repository%3Ar1/source?path=main.tf",
    );
    expect(iacSourcePath("repository:r1")).toBe("/repositories/repository%3Ar1/source");
  });

  it("targets the module name for module rows and the module address for members", () => {
    expect(iacResourcePivots(row).map((pivot) => pivot.label)).toEqual([
      "Open in Graph Explorer",
      "Investigate blast radius",
      "Repository source",
      "Cloud & IaC drift",
    ]);
    const member = { ...row, kind: "resource", module: "checkout", name: "aws_iam_role.this" };
    expect(iacResourcePivots(member)[1]?.to).toBe(iacModuleImpactPath("checkout", row.repoId));
    expect(iacModuleImpactPath("checkout", "repository:r1")).toBe(
      "/impact?kind=terraform_module&target=checkout&repoId=repository%3Ar1",
    );
    expect(iacModuleImpactPath("checkout")).toBe("/impact?kind=terraform_module&target=checkout");
    const bare = { ...row, kind: "resource", module: "", repoId: "" };
    expect(iacResourcePivots(bare).map((pivot) => pivot.label)).toEqual([
      "Open in Graph Explorer",
      "Cloud & IaC drift",
    ]);
  });
});

describe("terraform catalog filters", () => {
  it("validates the comparison bound for the chosen mode", () => {
    expect(
      providerFilterError({ ...EMPTY_PROVIDER_FILTERS, bound: "5.10", comparison: "major_below" }),
    ).toMatch(/non-negative integer/);
    expect(
      providerFilterError({
        ...EMPTY_PROVIDER_FILTERS,
        bound: "5.10",
        comparison: "version_below",
      }),
    ).toBeNull();
    expect(providerFilterError({ ...EMPTY_PROVIDER_FILTERS, bound: "junk" })).toBeNull();
    expect(
      moduleFilterError({
        groupBy: "none",
        repoId: "",
        source: "",
        sourceKind: "",
        versionBelow: "1.2.3.4",
      }),
    ).toMatch(/digits separated by dots/);
  });

  it("builds one comparison and ignores a stale bound when comparison is off", () => {
    expect(
      providerCatalogQuery(
        { ...EMPTY_PROVIDER_FILTERS, bound: "6", comparison: "major_below" },
        null,
      ).comparison,
    ).toEqual({ major: 6, mode: "major_below" });
    expect(providerCatalogQuery({ ...EMPTY_PROVIDER_FILTERS, bound: "6" }, "c1")).toMatchObject({
      comparison: undefined,
      cursor: "c1",
      limit: 50,
    });
  });

  it("keys scopes by every filter and the retry nonce", () => {
    const base = catalogScopeKey(EMPTY_PROVIDER_FILTERS, 0);
    expect(catalogScopeKey({ ...EMPTY_PROVIDER_FILTERS }, 0)).toBe(base);
    expect(catalogScopeKey({ ...EMPTY_PROVIDER_FILTERS, groupBy: "repo" }, 0)).not.toBe(base);
    expect(catalogScopeKey(EMPTY_PROVIDER_FILTERS, 1)).not.toBe(base);
  });
});
