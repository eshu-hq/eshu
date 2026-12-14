import { describe, expect, it } from "vitest";

import {
  buildServiceStoryTabSearch,
  pageWindow,
  parseOffset,
  parsePageSize,
  parseServiceStoryTab,
  withParams,
} from "./serviceStoryTabState";

describe("serviceStoryTabState", () => {
  it("parses tabs, page sizes, and offsets defensively", () => {
    expect(parseServiceStoryTab(null)).toBe("story");
    expect(parseServiceStoryTab(" LANES ")).toBe("lanes");
    expect(parseServiceStoryTab("context")).toBe("context");
    expect(parseServiceStoryTab("bogus")).toBe("story");
    expect(parsePageSize("10")).toBe(10);
    expect(parsePageSize("999")).toBe(25);
    expect(parsePageSize("abc")).toBe(25);
    expect(parseOffset("-5")).toBe(0);
    expect(parseOffset("40")).toBe(40);
    expect(parseOffset(null)).toBe(0);
  });

  it("clears tab-scoped keys on a tab switch and omits the default tab", () => {
    const current = new URLSearchParams("tab=lanes&lane=runtime&offset=10&limit=10&service=x");
    expect(buildServiceStoryTabSearch(current, "context").toString()).toBe("tab=context&service=x");
    expect(buildServiceStoryTabSearch(current, "story").toString()).toBe("service=x");
  });

  it("withParams drops empty and null values", () => {
    const next = withParams(new URLSearchParams("a=1&b=2"), { a: null, b: "", c: "3" });
    expect(next.toString()).toBe("c=3");
  });

  it("pageWindow clamps the offset and reports neighbours", () => {
    expect(pageWindow(0, 5, 25)).toMatchObject({ end: 0, hasNext: false, start: 0 });
    expect(pageWindow(50, 0, 25)).toMatchObject({ end: 25, hasNext: true, hasPrevious: false });
    expect(pageWindow(50, 25, 25)).toMatchObject({
      end: 50,
      hasNext: false,
      hasPrevious: true,
      previousOffset: 0,
    });
    // A stale deep-link offset past the end snaps to the last row, not an empty page.
    expect(pageWindow(30, 500, 25)).toMatchObject({ end: 30, start: 29 });
    expect(pageWindow(10, 3, 25).previousOffset).toBe(0);
  });
});
