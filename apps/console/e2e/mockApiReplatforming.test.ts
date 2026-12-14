// e2e/mockApiReplatforming.test.ts
// Companion contract test for the Playwright replatforming mock (#12820):
// the mock must answer exactly what the Go handlers answer, including the
// plain-vs-envelope 400 shapes, so the mocked E2E proves the real contract.
import { describe, expect, it } from "vitest";

import {
  buildReplatformingMockResponse,
  MOCK_REPLATFORMING_FINDINGS,
} from "./mockApiReplatforming.ts";

const none = new URLSearchParams();
const account = { account_id: "123456789012" };

describe("mockApiReplatforming", () => {
  it("serves more than one default page for the default anchored account", () => {
    const first = buildReplatformingMockResponse(
      "POST",
      "/api/v0/replatforming/rollups",
      none,
      account,
    );
    expect(first?.status).toBe(200);
    const data = (first?.body as { data: Record<string, unknown> }).data;
    expect(data).toMatchObject({ limit: 100, next_offset: 100, offset: 0, truncated: true });
    expect(data.total_findings_count as number).toBeGreaterThan(100);
    expect(MOCK_REPLATFORMING_FINDINGS.length).toBe(240);
  });

  it("writes Go's plain WriteError body for POST validation failures", () => {
    expect(
      buildReplatformingMockResponse("POST", "/api/v0/replatforming/ownership-packets", none, {
        ...account,
        scope_kind: "account",
      }),
    ).toEqual({
      body: { detail: 'invalid JSON: json: unknown field "scope_kind"', error: "Bad Request" },
      status: 400,
    });
    expect(
      buildReplatformingMockResponse("POST", "/api/v0/replatforming/plans", none, account),
    ).toEqual({ body: { detail: "scope_kind is required", error: "Bad Request" }, status: 400 });
  });

  it("writes Go's error envelope for selector query validation failures", () => {
    const res = buildReplatformingMockResponse(
      "GET",
      "/api/v0/replatforming/selectors",
      new URLSearchParams("limit=0"),
      null,
    );
    expect(res?.status).toBe(400);
    expect(res?.body).toMatchObject({
      data: null,
      error: {
        code: "invalid_argument",
        message: "limit must be an integer between 1 and 200",
      },
    });
  });

  it("serves posture and rogue-resources endpoints with target cloud portability", () => {
    const posture = buildReplatformingMockResponse(
      "GET",
      "/api/v0/replatforming/posture",
      new URLSearchParams("target_cloud=azure"),
      null,
    );
    expect(posture?.status).toBe(200);
    const pData = (posture?.body as { data: Record<string, unknown> }).data;
    expect(pData.target_cloud).toBe("azure");

    const rogue = buildReplatformingMockResponse(
      "GET",
      "/api/v0/replatforming/rogue-resources",
      new URLSearchParams("target_cloud=gcp&account_id=111111111111"),
      null,
    );
    expect(rogue?.status).toBe(200);
    const rData = (rogue?.body as { data: { resources: unknown[] } }).data;
    expect(rData.resources.length).toBeGreaterThan(0);
  });

  it("ignores routes outside the replatforming surface", () => {
    expect(buildReplatformingMockResponse("GET", "/api/v0/iac/resources", none, null)).toBeNull();
    expect(
      buildReplatformingMockResponse("GET", "/api/v0/replatforming/rollups", none, null),
    ).toBeNull();
  });
});
