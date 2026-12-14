// e2e/mockApiFindings.test.ts
import { describe, expect, it } from "vitest";

import {
  buildCloudFindingsListResponse,
  buildCloudFindingsSummaryResponse,
  buildScanningAlertsResponse,
} from "./mockApiFindings.ts";

describe("mockApiFindings wire-faithful Go handlers", () => {
  it("validates and groups cloud findings summary with offset pagination", () => {
    const bad = buildCloudFindingsSummaryResponse(new URLSearchParams("group_by=bad"));
    expect(bad.status).toBe(400);
    if (bad.status === 400) {
      expect(bad.error).toContain("group_by must be one of");
    }

    const ok = buildCloudFindingsSummaryResponse(
      new URLSearchParams("group_by=account_id&limit=1&offset=0"),
    );
    expect(ok.status).toBe(200);
    if (ok.status === 200) {
      const data = ok.data as {
        groups: unknown[];
        next_offset: number | null;
        total_findings: number;
        truncated: boolean;
      };
      expect(data.total_findings).toBe(3);
      expect(data.groups).toHaveLength(1);
      expect(data.truncated).toBe(true);
      expect(data.next_offset).toBe(1);
    }
  });

  it("filters, sorts, and pages cloud findings with exact Go validation errors", () => {
    const badLimit = buildCloudFindingsListResponse(new URLSearchParams("limit=0"));
    expect(badLimit.status).toBe(400);
    if (badLimit.status === 400) {
      expect(badLimit.error).toBe("limit must be an integer between 1 and 200");
    }

    const ok = buildCloudFindingsListResponse(
      new URLSearchParams("status=ALL&sort=event_count_desc&limit=2&offset=0"),
    );
    expect(ok.status).toBe(200);
    if (ok.status === 200) {
      const data = ok.data as {
        findings: { finding_id: string }[];
        pagination: { next_args?: { offset: number }; total_count: number };
        truncated: boolean;
      };
      expect(data.findings.map((f) => f.finding_id)).toEqual(["gd-e2e-1", "insp-e2e-2"]);
      expect(data.pagination.total_count).toBe(4);
      expect(data.pagination.next_args?.offset).toBe(2);
      expect(data.truncated).toBe(true);
    }
  });

  it("enforces filter-bound SHA-256 cursors for code and secret scanning alerts", () => {
    const badLimit = buildScanningAlertsResponse(new URLSearchParams("limit=999"), "code_scanning");
    expect(badLimit.status).toBe(400);
    if (badLimit.status === 400) {
      expect(badLimit.error).toBe("limit must be between 1 and 200");
    }

    const p1 = buildScanningAlertsResponse(
      new URLSearchParams("state=open&limit=2"),
      "code_scanning",
    );
    expect(p1.status).toBe(200);
    if (p1.status !== 200) throw new Error("expected 200");
    const d1 = p1.data as {
      alerts: { alert_key: string }[];
      next_cursor?: string;
      truncated: boolean;
    };
    expect(d1.alerts).toHaveLength(2);
    expect(d1.truncated).toBe(true);
    expect(d1.next_cursor).toBeTruthy();

    const p2 = buildScanningAlertsResponse(
      new URLSearchParams(`state=open&limit=2&cursor=${encodeURIComponent(d1.next_cursor!)}`),
      "code_scanning",
    );
    expect(p2.status).toBe(200);
    if (p2.status === 200) {
      const d2 = p2.data as { alerts: { alert_key: string }[]; truncated: boolean };
      expect(d2.alerts).toHaveLength(1);
      expect(d2.truncated).toBe(false);
    }

    const mismatch = buildScanningAlertsResponse(
      new URLSearchParams(`state=dismissed&limit=2&cursor=${encodeURIComponent(d1.next_cursor!)}`),
      "code_scanning",
    );
    expect(mismatch.status).toBe(400);
    if (mismatch.status === 400) {
      expect(mismatch.error).toBe(
        "cursor is invalid or does not match query filters; restart paging without it",
      );
    }

    const sec = buildScanningAlertsResponse(new URLSearchParams("limit=10"), "secret_scanning");
    expect(sec.status).toBe(200);
    if (sec.status === 200) {
      const ds = sec.data as { alerts: unknown[]; metadata_only?: boolean };
      expect(ds.metadata_only).toBe(true);
      expect(ds.alerts).toHaveLength(3);
    }
  });
});
