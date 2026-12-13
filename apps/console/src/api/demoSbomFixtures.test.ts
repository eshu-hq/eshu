import { describe, expect, it } from "vitest";

import { createDemoApiClient } from "./demoClient";
import { DEMO_SBOM_DIGEST_CHECKOUT } from "./demoSbomData";
import { demoSbomResponse } from "./demoSbomFixtures";
import {
  loadSbomAttachmentCount,
  loadSbomAttachmentInventory,
  loadSbomAttachmentsPage,
  loadSbomComponentsPage,
} from "./sbomWorkbench";

describe("demoSbomFixtures", () => {
  it("serves wire-faithful counts, grouped inventory, offset pagination, and scope filtering", async () => {
    const client = createDemoApiClient();
    const count = await loadSbomAttachmentCount(client);
    expect(count.data.totalAttachments).toBe(5);
    expect(count.data.byArtifactKind).toEqual({ sbom: 3, attestation: 2 });
    expect(count.data.byAttachmentStatus).toEqual({
      attached_verified: 3,
      attached_parse_only: 1,
      attached_unverified: 1,
    });

    const p1 = await loadSbomAttachmentInventory(client, {
      groupBy: "subject_digest",
      limit: 2,
      offset: 0,
    });
    expect(p1.data.buckets).toHaveLength(2);
    expect(p1.data.truncated).toBe(true);
    expect(p1.data.nextOffset).toBe(2);

    const p2 = await loadSbomAttachmentInventory(client, {
      groupBy: "subject_digest",
      limit: 2,
      offset: 2,
    });
    expect(p2.data.buckets).toHaveLength(1);
    expect(p2.data.truncated).toBe(false);
    expect(p2.data.nextOffset).toBeNull();

    const byKind = await loadSbomAttachmentInventory(client, { groupBy: "artifact_kind" });
    expect(byKind.data.buckets).toEqual([
      { dimension: "artifact_kind", value: "sbom", count: 3 },
      { dimension: "artifact_kind", value: "attestation", count: 2 },
    ]);
  });

  it("enforces required scope/limit on attachments and supports keyset paging", async () => {
    const noLimit = demoSbomResponse(
      "/api/v0/supply-chain/sbom-attestations/attachments",
      new URLSearchParams("subject_digest=sha256:aaa"),
    );
    expect(noLimit && !noLimit.ok ? noLimit.detail : "").toBe("limit is required");

    const noScope = demoSbomResponse(
      "/api/v0/supply-chain/sbom-attestations/attachments",
      new URLSearchParams("limit=10"),
    );
    expect(noScope && !noScope.ok ? noScope.detail : "").toContain("subject_digest");

    const client = createDemoApiClient();
    const page1 = await loadSbomAttachmentsPage(client, {
      subjectDigest: DEMO_SBOM_DIGEST_CHECKOUT,
      limit: 1,
    });
    expect(page1.data.attachments).toHaveLength(1);
    expect(page1.data.truncated).toBe(true);
    expect(page1.data.nextAfterAttachmentId).toBe("att:checkout:01-sbom");

    const page2 = await loadSbomAttachmentsPage(client, {
      subjectDigest: DEMO_SBOM_DIGEST_CHECKOUT,
      limit: 1,
      afterAttachmentId: page1.data.nextAfterAttachmentId!,
    });
    expect(page2.data.attachments).toHaveLength(1);
    expect(page2.data.attachments[0]?.artifactKind).toBe("attestation");
    expect(page2.data.attachments[0]?.slsaProvenance?.builderId).toContain("github-hosted");
    expect(page2.data.truncated).toBe(false);
  });

  it("serves filter-bound opaque cursor pagination on /sbom-components and rejects mismatched cursors", async () => {
    const client = createDemoApiClient();
    const p1 = await loadSbomComponentsPage(client, { limit: 2 });
    expect(p1.data.components).toHaveLength(2);
    expect(p1.data.truncated).toBe(true);
    expect(p1.data.nextCursor).toBeTruthy();

    const p2 = await loadSbomComponentsPage(client, { limit: 2, cursor: p1.data.nextCursor! });
    expect(p2.data.components).toHaveLength(2);
    expect(p2.data.components[0]?.componentKey).not.toBe(p1.data.components[0]?.componentKey);

    const mismatched = demoSbomResponse(
      "/api/v0/supply-chain/sbom-components",
      new URLSearchParams(
        `limit=2&ecosystem=npm&cursor=${encodeURIComponent(p1.data.nextCursor!)}`,
      ),
    );
    expect(mismatched && !mismatched.ok ? mismatched.detail : "").toContain(
      "cursor is invalid or does not match query filters",
    );
  });
});
