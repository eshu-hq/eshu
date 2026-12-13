import { describe, expect, it } from "vitest";

import {
  activeImpactTab,
  clampParam,
  IMPACT_DEPTH,
  IMPACT_LIMIT,
  impactQueryFromSearch,
  impactQueryKey,
  impactReviewInput,
  impactSearchWithPacket,
  impactSearchWithQuery,
  impactSearchWithTab,
  packetQueryFromSearch,
} from "./impactQueryState";

const liveDefaults = { environment: "", kind: null, target: "" } as const;

describe("impactQueryFromSearch", () => {
  it("clamps depth and limit into their bounds and ignores junk", () => {
    const query = impactQueryFromSearch(
      new URLSearchParams("kind=repository&target=checkout-service&depth=99&limit=0"),
      liveDefaults,
    );
    expect(query).toMatchObject({ depth: 8, kind: "repository", limit: 1 });
    expect(
      impactQueryFromSearch(new URLSearchParams("depth=abc&limit=2.9"), liveDefaults),
    ).toMatchObject({ depth: 4, limit: 2 });
    expect(clampParam("-3", IMPACT_DEPTH)).toBe(1);
    expect(clampParam(null, IMPACT_LIMIT)).toBe(25);
  });

  it("applies defaults only for absent keys and falls back to service for unknown kinds", () => {
    const demo = { environment: "prod", kind: "service", target: "checkout-service" } as const;
    expect(impactQueryFromSearch(new URLSearchParams(), demo)).toMatchObject({
      environment: "prod",
      kind: "service",
      target: "checkout-service",
    });
    expect(
      impactQueryFromSearch(new URLSearchParams("kind=bogus&target=x&environment="), demo),
    ).toMatchObject({ environment: "", kind: "service", target: "x" });
  });

  it("builds review input with bounds and drops an empty target", () => {
    const query = impactQueryFromSearch(
      new URLSearchParams("target=%20payments-api%20&depth=2&limit=10"),
      liveDefaults,
    );
    expect(impactReviewInput(query)).toMatchObject({
      limit: 10,
      maxDepth: 2,
      target: "payments-api",
      targetKind: "service",
    });
    expect(impactReviewInput({ ...query, target: "  " })).toBeNull();
  });

  it("keys only the review-affecting fields", () => {
    const base = new URLSearchParams("kind=service&target=checkout-service");
    const withTab = new URLSearchParams(
      "kind=service&target=checkout-service&tab=packet&scope_id=s",
    );
    expect(impactQueryKey(impactQueryFromSearch(base, liveDefaults))).toBe(
      impactQueryKey(impactQueryFromSearch(withTab, liveDefaults)),
    );
  });
});

describe("impact URL rewrites", () => {
  it("rewrites the impact keys and keeps packet params and the tab", () => {
    const current = new URLSearchParams(
      "kind=service&target=old&repoId=r&depth=3&scope_id=s1&generation_id=g1&repository_id=repository%3Ax&tab=packet",
    );
    const next = impactSearchWithQuery(current, {
      depth: 4,
      environment: "prod",
      kind: "repository",
      limit: 50,
      repoId: "",
      target: " payments-api ",
    });
    expect(Object.fromEntries(next)).toEqual({
      environment: "prod",
      generation_id: "g1",
      kind: "repository",
      limit: "50",
      repository_id: "repository:x",
      scope_id: "s1",
      tab: "packet",
      target: "payments-api",
    });
  });

  it("rewrites the packet keys and keeps every impact param", () => {
    const current = new URLSearchParams(
      "kind=repository&target=checkout-service&repoId=r&environment=prod&depth=3&limit=10&tab=affected&repo_id=legacy",
    );
    const next = impactSearchWithPacket(current, {
      generationId: "g2",
      repositoryId: "",
      scopeId: "s2",
    });
    expect(Object.fromEntries(next)).toEqual({
      depth: "3",
      environment: "prod",
      generation_id: "g2",
      kind: "repository",
      limit: "10",
      repoId: "r",
      scope_id: "s2",
      tab: "affected",
      target: "checkout-service",
    });
  });

  it("reads the legacy repo_id alias for the packet repository", () => {
    expect(packetQueryFromSearch(new URLSearchParams("repo_id=repo%3A%2F%2Fteam%2Fapi"))).toEqual({
      generationId: "",
      repositoryId: "repo://team/api",
      scopeId: "",
    });
  });
});

describe("activeImpactTab", () => {
  it("honors an explicit tab and opens the packet tab for packet deep links", () => {
    expect(activeImpactTab(new URLSearchParams())).toBe("affected");
    expect(activeImpactTab(new URLSearchParams("tab=deployment"))).toBe("deployment");
    expect(activeImpactTab(new URLSearchParams("scope_id=s&generation_id=g"))).toBe("packet");
    expect(activeImpactTab(new URLSearchParams("scope_id=s"))).toBe("affected");
    expect(activeImpactTab(new URLSearchParams("scope_id=s&generation_id=g&tab=affected"))).toBe(
      "affected",
    );
    expect(activeImpactTab(new URLSearchParams("tab=nope"))).toBe("affected");
    expect(Object.fromEntries(impactSearchWithTab(new URLSearchParams("a=1"), "packet"))).toEqual({
      a: "1",
      tab: "packet",
    });
  });
});
