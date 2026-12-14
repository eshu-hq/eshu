import { describe, expect, it } from "vitest";

import {
  buildExplorerTabSearch,
  parseExplorerTab,
  parseOffset,
  parsePageSize,
  withParams,
} from "./explorerTabState";

describe("explorerTabState", () => {
  it("falls back to the graph tab for unknown or missing values", () => {
    expect(parseExplorerTab(null)).toBe("graph");
    expect(parseExplorerTab("nope")).toBe("graph");
    expect(parseExplorerTab("context")).toBe("context");
  });

  it("keeps q and entity_id across a tab switch but clears paging keys", () => {
    const next = buildExplorerTabSearch(
      new URLSearchParams("q=handleRequest&entity_id=e1&offset=20&limit=25"),
      "matches",
    );
    expect(next.toString()).toBe("q=handleRequest&entity_id=e1&tab=matches");
    expect(buildExplorerTabSearch(next, "graph").toString()).toBe("q=handleRequest&entity_id=e1");
  });

  it("clamps offsets and accepts only offered page sizes", () => {
    expect(parseOffset("30", 199)).toBe(30);
    expect(parseOffset("-5", 199)).toBe(0);
    expect(parseOffset("2.5", 199)).toBe(0);
    expect(parseOffset("900", 199)).toBe(199);
    expect(parsePageSize("25", [10, 25, 50], 10)).toBe(25);
    expect(parsePageSize("1000", [10, 25, 50], 10)).toBe(10);
  });

  it("sets and deletes params without mutating the input", () => {
    const current = new URLSearchParams("q=a&offset=10");
    expect(withParams(current, { offset: null, entity_id: "x" }).toString()).toBe(
      "q=a&entity_id=x",
    );
    expect(current.toString()).toBe("q=a&offset=10");
  });
});
