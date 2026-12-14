// pages/changedSince/changedSinceTabState.test.ts
import { describe, expect, it } from "vitest";

import {
  buildChangedSinceTabSearch,
  extractAmbiguousScopeDisambiguation,
  extractAmbiguousScopeIds,
  parseBoundedDeltaOffset,
  parseBoundedGenerationLimit,
  parseBoundedGenerationOffset,
  parseBoundedSampleLimit,
  parseChangedSinceTab,
  parseGenerationStatus,
} from "./changedSinceTabState";
import { EshuApiHttpError } from "../../api/client";
import { EshuEnvelopeError } from "../../api/envelope";
import { hasChangedSinceUserScope } from "../changedSinceQuery";

describe("changedSinceTabState", () => {
  it("resolves active tabs from ?tab= and falls back to service for legacy ?mode=service URLs", () => {
    expect(parseChangedSinceTab(new URLSearchParams())).toBe("delta");
    expect(parseChangedSinceTab(new URLSearchParams("tab=delta"))).toBe("delta");
    expect(parseChangedSinceTab(new URLSearchParams("tab=service"))).toBe("service");
    expect(parseChangedSinceTab(new URLSearchParams("tab=packet"))).toBe("packet");
    expect(parseChangedSinceTab(new URLSearchParams("mode=service&service_id=checkout"))).toBe(
      "service",
    );
    expect(parseChangedSinceTab(new URLSearchParams("tab=packet&mode=service"))).toBe("packet");
  });

  it("clears pagination offsets and incompatible scope params across delta -> service -> delta", () => {
    const fromDelta = new URLSearchParams(
      "mode=repository&repository=repository:checkout-service&since_generation_id=gen-1&offset=25&gen_offset=10&gen_limit=25&gen_status=active",
    );
    const toService = buildChangedSinceTabSearch(fromDelta, "service");
    expect(toService.get("tab")).toBe("service");
    expect(toService.get("mode")).toBe("service");
    expect(toService.get("repository")).toBeNull();
    expect(toService.get("since_generation_id")).toBeNull();
    expect(toService.get("offset")).toBeNull();
    expect(toService.get("gen_offset")).toBeNull();
    expect(toService.get("gen_limit")).toBeNull();

    const toPacket = buildChangedSinceTabSearch(fromDelta, "packet");
    expect(toPacket.get("tab")).toBe("packet");
    expect(toPacket.get("repository")).toBe("repository:checkout-service");
    expect(toPacket.get("since_generation_id")).toBe("gen-1");
    expect(toPacket.get("offset")).toBeNull();

    // Switching delta -> service -> delta without choosing a repository strips bare mode=repository
    // so Generation Delta default discovery runs instead of showing an empty state.
    const roundTripDelta = buildChangedSinceTabSearch(toService, "delta");
    expect(roundTripDelta.get("tab")).toBeNull();
    expect(roundTripDelta.get("mode")).toBeNull();
    expect(roundTripDelta.get("service_id")).toBeNull();
    expect(roundTripDelta.get("since_generation_id")).toBeNull();
    expect(hasChangedSinceUserScope(roundTripDelta)).toBe(false);
    expect(hasChangedSinceUserScope(new URLSearchParams("mode=repository"))).toBe(false);
    expect(hasChangedSinceUserScope(new URLSearchParams("repository=repository:a"))).toBe(true);

    const backToDelta = buildChangedSinceTabSearch(
      new URLSearchParams(
        "tab=service&mode=service&service_id=checkout-service&since_generation_id=s1&scope_id=scope:1",
      ),
      "delta",
    );
    expect(backToDelta.get("tab")).toBeNull();
    expect(backToDelta.get("mode")).toBeNull();
    expect(backToDelta.get("service_id")).toBeNull();
    expect(backToDelta.get("since_generation_id")).toBeNull();
    expect(backToDelta.get("scope_id")).toBeNull();
    expect(hasChangedSinceUserScope(backToDelta)).toBe(false);
  });

  it("enforces Go-exact bounds on sample limit, generation limit, offsets, and status filters", () => {
    expect(parseBoundedSampleLimit(null)).toBe(25);
    expect(parseBoundedSampleLimit("abc")).toBe(25);
    expect(parseBoundedSampleLimit("0")).toBe(1);
    expect(parseBoundedSampleLimit("-5")).toBe(1);
    expect(parseBoundedSampleLimit("201")).toBe(200);
    expect(parseBoundedSampleLimit("500")).toBe(200);
    expect(parseBoundedSampleLimit("50")).toBe(50);

    expect(parseBoundedDeltaOffset(null)).toBe(0);
    expect(parseBoundedDeltaOffset("-5")).toBe(0);
    expect(parseBoundedDeltaOffset("10001")).toBe(0);
    expect(parseBoundedDeltaOffset("25")).toBe(25);

    expect(parseBoundedGenerationLimit(null)).toBe(10);
    expect(parseBoundedGenerationLimit("500")).toBe(10);
    expect(parseBoundedGenerationLimit("25")).toBe(25);

    expect(parseBoundedGenerationOffset("10")).toBe(10);
    expect(parseBoundedGenerationOffset("99999")).toBe(0);

    expect(parseGenerationStatus("superseded")).toBe("superseded");
    expect(parseGenerationStatus("invalid")).toBe("");
  });

  it("extracts admitted scope_ids and truncation flag from 409 ambiguous envelope and HTTP errors", () => {
    const envErr = new EshuEnvelopeError({
      code: "ambiguous",
      details: { scope_ids: ["scope:a", "scope:b"], truncated: true },
      message: "ambiguous service_id",
    });
    expect(extractAmbiguousScopeIds(envErr)).toEqual(["scope:a", "scope:b"]);
    expect(extractAmbiguousScopeDisambiguation(envErr)).toEqual({
      scopeIds: ["scope:a", "scope:b"],
      truncated: true,
    });

    const httpErr = new EshuApiHttpError(409, {
      code: "ambiguous",
      details: { scope_ids: ["scope:c"], truncated: false },
      message: "ambiguous service_id",
    });
    expect(extractAmbiguousScopeIds(httpErr)).toEqual(["scope:c"]);
    expect(extractAmbiguousScopeDisambiguation(httpErr)).toEqual({
      scopeIds: ["scope:c"],
      truncated: false,
    });
    expect(extractAmbiguousScopeDisambiguation(new Error("other"))).toEqual({
      scopeIds: [],
      truncated: false,
    });
  });
});
