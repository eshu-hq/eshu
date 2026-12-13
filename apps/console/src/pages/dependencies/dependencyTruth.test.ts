import { describe, expect, it } from "vitest";

import { errorMessage, uiFresh, uiTruth } from "./dependencyTruth";

describe("dependencyTruth", () => {
  it("maps truth levels onto chip levels, defaulting to inferred", () => {
    expect(uiTruth("exact")).toBe("exact");
    expect(uiTruth("derived")).toBe("derived");
    expect(uiTruth("partial")).toBe("inferred");
    expect(uiTruth(undefined)).toBe("inferred");
  });

  it("maps freshness onto chip states, defaulting to stale", () => {
    const truth = (state: "fresh" | "building" | "stale") => ({
      capability: "x",
      level: "exact" as const,
      profile: "production" as const,
      freshness: { state },
    });
    expect(uiFresh(truth("fresh"))).toBe("fresh");
    expect(uiFresh(truth("building"))).toBe("lagging");
    expect(uiFresh(truth("stale"))).toBe("stale");
    expect(uiFresh(null)).toBe("stale");
  });

  it("renders caught errors as text", () => {
    expect(errorMessage(new Error("boom"))).toBe("boom");
    expect(errorMessage("nope")).toBe("failed");
  });
});
