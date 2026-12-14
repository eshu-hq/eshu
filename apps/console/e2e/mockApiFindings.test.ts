// e2e/mockApiFindings.test.ts
import { createHash } from "node:crypto";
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

    // Go parity: exact finding_type, source_services membership, strict RFC 3339 since, q on finding_id (not account_id).
    const badSince = buildCloudFindingsListResponse(new URLSearchParams("since=2026-01-01"));
    expect(badSince.status).toBe(400);
    if (badSince.status === 400) {
      expect(badSince.error).toBe("since must be a valid RFC 3339 timestamp");
    }

    const partialFt = buildCloudFindingsListResponse(
      new URLSearchParams("finding_type=package_vuln"),
    );
    expect(partialFt.status).toBe(200);
    if (partialFt.status === 200) {
      expect((partialFt.data as { findings: unknown[] }).findings).toHaveLength(0);
    }

    const viaSourceServices = buildCloudFindingsListResponse(
      new URLSearchParams("source_service=securityhub"),
    );
    expect(viaSourceServices.status).toBe(200);
    if (viaSourceServices.status === 200) {
      const ids = (viaSourceServices.data as { findings: { finding_id: string }[] }).findings.map(
        (f) => f.finding_id,
      );
      expect(ids).toEqual(["gd-e2e-1", "sh-e2e-3"]);
    }

    const qAccount = buildCloudFindingsListResponse(new URLSearchParams("q=111111111111"));
    expect(qAccount.status).toBe(200);
    if (qAccount.status === 200) {
      expect((qAccount.data as { findings: unknown[] }).findings).toHaveLength(0);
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

    // Filter digest matches Go's alertFilterDigest: sha256(json.Marshal([]string{...}))[:12] hex.
    const expectedDigest = createHash("sha256")
      .update(JSON.stringify(["code_scanning", "", "open", "", "", "", "", "", "", ""]))
      .digest("hex")
      .slice(0, 24);
    const decodedCursor = JSON.parse(
      Buffer.from(d1.next_cursor!, "base64url").toString("utf8"),
    ) as { f: string };
    expect(decodedCursor.f).toBe(expectedDigest);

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
