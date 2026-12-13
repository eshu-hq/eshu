import {
  activeCicdTab,
  correlationFiltersFromSearch,
  correlationSearchParams,
  EMPTY_CORRELATION_FORM,
  parseLimitInput,
  safeExternalHref,
} from "./cicdUrlState";

describe("cicdUrlState", () => {
  it("resolves active tab and omits tab param for default correlations view", () => {
    expect(activeCicdTab(new URLSearchParams())).toBe("correlations");
    expect(activeCicdTab(new URLSearchParams("tab=correlations"))).toBe("correlations");
    expect(activeCicdTab(new URLSearchParams("tab=runs"))).toBe("runs");
    expect(activeCicdTab(new URLSearchParams("tab=deployments"))).toBe("deployments");
    expect(activeCicdTab(new URLSearchParams("tab=unknown"))).toBe("correlations");

    expect(
      correlationSearchParams("correlations", {
        ...EMPTY_CORRELATION_FORM,
        repositoryId: "repo-api",
      }).toString(),
    ).toBe("repository_id=repo-api");
    expect(
      correlationSearchParams("runs", {
        ...EMPTY_CORRELATION_FORM,
        inventoryGroup: "environment",
        limit: "50",
        repositoryId: "repo-api",
      }).toString(),
    ).toBe("tab=runs&repository_id=repo-api&group_by=environment&limit=50");
  });

  it("applies demo defaults unless demoCleared is set", () => {
    const seeded = correlationFiltersFromSearch(new URLSearchParams(), true, false);
    expect(seeded.repositoryId).toBe("repository:checkout-service");
    expect(seeded.environment).toBe("prod");

    const cleared = correlationFiltersFromSearch(new URLSearchParams(), true, true);
    expect(cleared.repositoryId).toBe("");
    expect(cleared.environment).toBe("");
  });

  it("accepts only http/https URLs in safeExternalHref", () => {
    expect(safeExternalHref("https://github.example.test/org/repo/actions/runs/123")).toBe(
      "https://github.example.test/org/repo/actions/runs/123",
    );
    expect(safeExternalHref("http://localhost:8080/logs")).toBe("http://localhost:8080/logs");
    expect(safeExternalHref("javascript:alert(1)")).toBeNull();
    expect(safeExternalHref("data:text/html,hi")).toBeNull();
    expect(safeExternalHref("//evil.example.test/path")).toBeNull();
    expect(safeExternalHref("/relative/path")).toBeNull();
    expect(safeExternalHref("")).toBeNull();
  });

  it("parses limit inputs without collapsing empty strings to 0", () => {
    expect(parseLimitInput("", 25)).toBe(25);
    expect(parseLimitInput("   ", 25)).toBe(25);
    expect(parseLimitInput("abc", 25)).toBe(25);
    expect(parseLimitInput("50", 25)).toBe(50);
  });
});
