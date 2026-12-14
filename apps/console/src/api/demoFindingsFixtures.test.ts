// api/demoFindingsFixtures.test.ts
import { describe, expect, it } from "vitest";

import { createDemoApiClient } from "./demoClient";
import {
  loadCloudFindingsPage,
  loadCloudFindingsSummary,
  loadCodeScanningAlertsPage,
  loadSecretScanningAlertsPage,
} from "./findingsWorkbench";

describe("demoFindingsFixtures via createDemoApiClient", () => {
  const client = createDemoApiClient();

  it("serves grouped cloud findings summary with offset pagination and validation errors", async () => {
    const summary = await loadCloudFindingsSummary(client, {
      groupBy: "account_id",
      limit: 1,
      offset: 0,
    });
    expect(summary.data.totalFindings).toBe(3);
    expect(summary.data.groups).toHaveLength(1);
    expect(summary.data.truncated).toBe(true);
    expect(summary.data.nextOffset).toBe(1);

    const page2 = await loadCloudFindingsSummary(client, {
      groupBy: "account_id",
      limit: 1,
      offset: 1,
    });
    expect(page2.data.groups).toHaveLength(1);
    expect(page2.data.truncated).toBe(false);

    const bad = await client.get("/api/v0/security/findings/summary?group_by=bogus");
    expect(bad.error?.message).toContain(
      "group_by must be one of account_id, source_service, severity, finding_type, resource_type, category",
    );
  });

  it("serves offset-paginated cloud findings with status, severity, and sort filters", async () => {
    const page1 = await loadCloudFindingsPage(client, { status: "ALL", limit: 2, offset: 0 });
    expect(page1.data.totalCount).toBe(4);
    expect(page1.data.findings).toHaveLength(2);
    expect(page1.data.truncated).toBe(true);
    expect(page1.data.nextOffset).toBe(2);

    const page2 = await loadCloudFindingsPage(client, { status: "ALL", limit: 2, offset: 2 });
    expect(page2.data.findings).toHaveLength(2);
    expect(page2.data.truncated).toBe(false);
    expect(page2.data.findings[1]?.recordState).toBe("ARCHIVED");

    const badSort = await client.get("/api/v0/security/findings?sort=nope");
    expect(badSort.error?.message).toBe(
      "sort must be one of severity, last_seen_desc, event_count_desc",
    );
  });

  it("serves filter-bound cursor pagination for code scanning alerts and rejects mismatched cursors", async () => {
    const p1 = await loadCodeScanningAlertsPage(client, { state: "open", limit: 2 });
    expect(p1.data.alerts).toHaveLength(2);
    expect(p1.data.truncated).toBe(true);
    expect(p1.data.nextCursor).toBeTruthy();

    const p2 = await loadCodeScanningAlertsPage(client, {
      state: "open",
      limit: 2,
      cursor: p1.data.nextCursor!,
    });
    expect(p2.data.alerts).toHaveLength(1);
    expect(p2.data.truncated).toBe(false);

    await expect(
      loadCodeScanningAlertsPage(client, {
        state: "dismissed",
        limit: 2,
        cursor: p1.data.nextCursor!,
      }),
    ).rejects.toThrow("cursor is invalid or does not match query filters");
  });

  it("serves metadata-only secret scanning alerts with cursor pagination", async () => {
    const p1 = await loadSecretScanningAlertsPage(client, { limit: 2 });
    expect(p1.data.metadataOnly).toBe(true);
    expect(p1.data.alerts).toHaveLength(2);
    expect(p1.data.truncated).toBe(true);
    expect(p1.data.nextCursor).toBeTruthy();

    const p2 = await loadSecretScanningAlertsPage(client, {
      limit: 2,
      cursor: p1.data.nextCursor!,
    });
    expect(p2.data.alerts).toHaveLength(1);
    expect(p2.data.truncated).toBe(false);
    expect(p2.data.alerts[0]?.resolution).toBe("revoked");
  });
});
