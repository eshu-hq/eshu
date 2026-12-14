import { describe, expect, it } from "vitest";

import { clampPage, pageRange, pageSlice, parsePageParam, totalPages } from "./serviceReportPaging";
import {
  buildServiceReportTabSearch,
  parseServiceReportTab,
  SERVICE_REPORT_TAB_SCOPED_KEYS,
  SERVICE_REPORT_TABS,
} from "./serviceReportTabState";
import { serviceContextPathSegment } from "../../api/serviceSelector";

describe("serviceReportTabState", () => {
  it("defaults unknown tabs to the packet tab", () => {
    expect(parseServiceReportTab(null)).toBe("packet");
    expect(parseServiceReportTab("bogus")).toBe("packet");
    expect(parseServiceReportTab("context")).toBe("context");
    expect(parseServiceReportTab("gaps")).toBe("gaps");
  });

  it("defines three workbench tabs and clears scoped keys on switch", () => {
    expect(SERVICE_REPORT_TABS.map((tab) => tab.id)).toEqual(["packet", "context", "gaps"]);
    const next = buildServiceReportTabSearch(new URLSearchParams("page=3&tab=packet"), "context");
    expect(next.get("tab")).toBe("context");
    for (const key of SERVICE_REPORT_TAB_SCOPED_KEYS) {
      expect(next.has(key)).toBe(false);
    }
    const back = buildServiceReportTabSearch(new URLSearchParams("tab=context"), "packet");
    expect(back.has("tab")).toBe(false);
  });
});

describe("serviceReportPaging", () => {
  it("slices pages and clamps out-of-range requests", () => {
    const rows = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12];
    expect(pageSlice(rows, 1, 10)).toHaveLength(10);
    expect(pageSlice(rows, 2, 10)).toEqual([11, 12]);
    expect(totalPages(12, 10)).toBe(2);
    expect(clampPage(9, 12, 10)).toBe(2);
    expect(clampPage(0, 12, 10)).toBe(1);
    expect(parsePageParam("bogus")).toBe(1);
    expect(parsePageParam("2")).toBe(2);
    expect(pageRange(1, 10, 12)).toBe("1–10 of 12");
    expect(pageRange(1, 10, 0)).toBe("0 of 0");
  });

  it("uses canonical service ID for service report context path segments", () => {
    expect(serviceContextPathSegment("runner", "workload:repository:r_1:runner")).toBe(
      "workload:repository:r_1:runner",
    );
    expect(serviceContextPathSegment("runner")).toBe("runner");
  });
});
