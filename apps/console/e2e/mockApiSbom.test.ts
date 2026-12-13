import { describe, expect, it } from "vitest";

import { buildSbomMockReply } from "./mockApiSbom.ts";
import { MOCK_SBOM_DIGEST_CHECKOUT } from "./mockApiSbomFixtures.ts";

describe("mockApiSbom", () => {
  const COUNT = "/eshu-api/api/v0/supply-chain/sbom-attestations/attachments/count";
  const INV = "/eshu-api/api/v0/supply-chain/sbom-attestations/attachments/inventory";
  const LIST = "/eshu-api/api/v0/supply-chain/sbom-attestations/attachments";
  const COMPS = "/eshu-api/api/v0/supply-chain/sbom-components";

  it("validates count and inventory enums and bounds matching Go error text", () => {
    const badStatus = buildSbomMockReply(COUNT, new URLSearchParams("attachment_status=bogus"));
    expect(badStatus?.status).toBe(400);
    expect(badStatus?.body.detail).toContain("attachment_status must be one of");

    const badKind = buildSbomMockReply(COUNT, new URLSearchParams("artifact_kind=container"));
    expect(badKind?.status).toBe(400);
    expect(badKind?.body.detail).toBe("artifact_kind must be one of sbom, attestation");

    const badGroup = buildSbomMockReply(INV, new URLSearchParams("group_by=repo"));
    expect(badGroup?.status).toBe(400);
    expect(badGroup?.body.detail).toBe(
      "group_by must be one of attachment_status, artifact_kind, subject_digest",
    );

    const badLimit = buildSbomMockReply(INV, new URLSearchParams("limit=501"));
    expect(badLimit?.status).toBe(400);
    expect(badLimit?.body.detail).toBe("limit exceeds maximum");

    const badOffset = buildSbomMockReply(INV, new URLSearchParams("offset=10001"));
    expect(badOffset?.status).toBe(400);
    expect(badOffset?.body.detail).toBe("offset exceeds maximum");
  });

  it("enforces list required limit/scope, accepts digest alias, and keyset-pages attachments", () => {
    expect(buildSbomMockReply(LIST, new URLSearchParams("subject_digest=sha256:a"))?.status).toBe(
      400,
    );
    expect(buildSbomMockReply(LIST, new URLSearchParams("limit=10"))?.status).toBe(400);

    const p1 = buildSbomMockReply(
      LIST,
      new URLSearchParams(`digest=${encodeURIComponent(MOCK_SBOM_DIGEST_CHECKOUT)}&limit=1`),
    );
    expect(p1?.status).toBe(200);
    const data1 = p1?.body.data as Record<string, unknown>;
    expect(data1.truncated).toBe(true);
    const cursor = (data1.next_cursor as Record<string, string>).after_attachment_id;
    expect(cursor).toBe("att:checkout:01-sbom");

    const p2 = buildSbomMockReply(
      LIST,
      new URLSearchParams(
        `subject_digest=${encodeURIComponent(MOCK_SBOM_DIGEST_CHECKOUT)}&limit=1&after_attachment_id=${encodeURIComponent(cursor)}`,
      ),
    );
    expect(p2?.status).toBe(200);
    const data2 = p2?.body.data as Record<string, unknown>;
    expect(data2.truncated).toBe(false);
    expect((data2.attachments as { attachment_id: string }[])[0]?.attachment_id).toBe(
      "att:checkout:02-slsa",
    );
  });

  it("filters and cursor-pages /sbom-components and rejects mismatched cursors", () => {
    const badLimit = buildSbomMockReply(COMPS, new URLSearchParams("limit=201"));
    expect(badLimit?.status).toBe(400);

    const p1 = buildSbomMockReply(COMPS, new URLSearchParams("ecosystem=golang&limit=1"));
    expect(p1?.status).toBe(200);
    const d1 = p1?.body.data as Record<string, unknown>;
    expect(d1.count).toBe(1);
    expect(d1.truncated).toBe(true);
    const nextCursor = d1.next_cursor as string;
    expect(typeof nextCursor).toBe("string");

    const p2 = buildSbomMockReply(
      COMPS,
      new URLSearchParams(`ecosystem=golang&limit=1&cursor=${encodeURIComponent(nextCursor)}`),
    );
    expect(p2?.status).toBe(200);
    expect((p2?.body.data as Record<string, unknown>).truncated).toBe(false);

    const mismatch = buildSbomMockReply(
      COMPS,
      new URLSearchParams(`ecosystem=npm&limit=1&cursor=${encodeURIComponent(nextCursor)}`),
    );
    expect(mismatch?.status).toBe(400);
    expect(mismatch?.body.detail).toContain("cursor is invalid or does not match query filters");
  });
});
