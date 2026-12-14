// e2e/mockApiDeadCode.test.ts
import { describe, expect, it } from "vitest";

import {
  buildCrossRepoDeadCodeResponse,
  buildDeadCodeInvestigationResponse,
  buildDeadCodeScanResponse,
} from "./mockApiDeadCode.ts";

describe("mockApiDeadCode", () => {
  it("builds paginated scan responses and enforces Go-exact validation errors", () => {
    const page = buildDeadCodeScanResponse({ limit: 3, offset: 0 });
    expect(page.status).toBe(200);
    if (page.status === 200) {
      const data = page.data as {
        readonly next_offset: number | null;
        readonly results: readonly unknown[];
      };
      expect(data.results).toHaveLength(3);
      expect(data.next_offset).toBe(3);
    }

    expect(buildDeadCodeScanResponse({ offset: -1 })).toMatchObject({
      error: "offset must be >= 0",
      status: 400,
    });
    expect(buildDeadCodeScanResponse({ offset: 2500 })).toMatchObject({
      error: "offset must be <= 2499",
      status: 400,
    });
    expect(buildDeadCodeScanResponse({ candidate_kind: "Bogus" })).toMatchObject({
      error: "unsupported candidate_kind",
      status: 400,
    });
  });

  it("builds cross-repo responses and enforces repo_id and evidence_detail contracts", () => {
    expect(buildCrossRepoDeadCodeResponse({ limit: 10 })).toMatchObject({
      error: "repo_id is required",
      status: 400,
    });
    expect(
      buildCrossRepoDeadCodeResponse({
        evidence_detail: "compact",
        repo_id: "repository:checkout-service",
      }),
    ).toMatchObject({
      error: 'invalid cross-repo dead-code evidence_detail: "compact" is not one of full, handles',
      status: 400,
    });

    const ok = buildCrossRepoDeadCodeResponse({
      evidence_detail: "handles",
      limit: 10,
      repo_id: "repository:checkout-service",
    });
    expect(ok.status).toBe(200);
  });

  it("builds investigation responses and enforces the 2000 max offset", () => {
    expect(buildDeadCodeInvestigationResponse({ offset: 2001 })).toMatchObject({
      error: "offset must be <= 2000",
      status: 400,
    });
    const ok = buildDeadCodeInvestigationResponse({ limit: 4, offset: 0 });
    expect(ok.status).toBe(200);
  });
});
