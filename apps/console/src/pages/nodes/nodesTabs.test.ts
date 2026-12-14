import { describe, expect, it } from "vitest";

import { chipLabel, NODES_TABS, parseNodesTab, withParam } from "./nodesTabs";

describe("nodesTabs", () => {
  it("defaults an absent or unknown ?tab= to the inventory", () => {
    expect(parseNodesTab(null)).toBe("inventory");
    expect(parseNodesTab("bogus")).toBe("inventory");
    expect(parseNodesTab(" Context ")).toBe("context");
    expect(NODES_TABS.map((tab) => tab.id)).toEqual(["inventory", "context"]);
  });

  it("falls back to the raw key for a backend-added facet", () => {
    expect(chipLabel("services")).toBe("Services");
    expect(chipLabel("identity_iam")).toBe("Identity & IAM");
    expect(chipLabel("future_kind")).toBe("future_kind");
  });

  it("sets and clears one param without disturbing the others", () => {
    const base = new URLSearchParams("kind=services&q=api");
    expect(withParam(base, "entity", "workload:a").toString()).toBe(
      "kind=services&q=api&entity=workload%3Aa",
    );
    expect(withParam(base, "q", "").toString()).toBe("kind=services");
    expect(withParam(base, "kind", null).toString()).toBe("q=api");
    expect(base.toString()).toBe("kind=services&q=api");
  });
});
