import { describe, expect, it } from "vitest";

import {
  EMPTY_CLOUD_FILTERS,
  activeCloudTab,
  cloudFilterKey,
  cloudResourceFilter,
  cloudSearchParams,
  filtersFromParams,
  hasActiveCloudFilters,
  toggleCloudFilter,
} from "./cloudFilters";

describe("cloud filter URL state", () => {
  it("round-trips every filter and the tab through search params", () => {
    const filters = {
      q: "checkout",
      provider: "aws",
      resourceType: "aws_s3_bucket",
      region: "us-east-1",
      accountId: "123456789012",
      managementOrigin: "applied" as const,
      owningRepoId: "repository:checkout-service",
    };
    const params = cloudSearchParams("topology", filters);
    expect(params.toString()).toBe(
      "tab=topology&q=checkout&provider=aws&resource_type=aws_s3_bucket&region=us-east-1&account_id=123456789012&management_origin=applied&owning_repo_id=repository%3Acheckout-service",
    );
    expect(filtersFromParams(params)).toEqual(filters);
    expect(activeCloudTab(params)).toBe("topology");
  });

  it("omits the default tab and empty filters", () => {
    expect(cloudSearchParams("resources", EMPTY_CLOUD_FILTERS).toString()).toBe("");
    expect(activeCloudTab(new URLSearchParams("tab=bogus"))).toBe("resources");
    expect(activeCloudTab(new URLSearchParams("tab=inventory"))).toBe("inventory");
  });

  it("drops values the server would reject", () => {
    const filters = filtersFromParams(
      new URLSearchParams("q=ab&management_origin=terraform&provider=%20aws%20"),
    );
    expect(filters).toEqual({ ...EMPTY_CLOUD_FILTERS, provider: "aws" });
    expect(
      filtersFromParams(new URLSearchParams("management_origin=OBSERVED")).managementOrigin,
    ).toBe("observed");
  });

  it("keys are stable across equivalent filter objects", () => {
    const a = filtersFromParams(new URLSearchParams("provider=aws&region=us-east-1"));
    const b = filtersFromParams(new URLSearchParams("region=us-east-1&provider=aws"));
    expect(cloudFilterKey(a)).toBe(cloudFilterKey(b));
    expect(cloudFilterKey(a)).not.toBe(cloudFilterKey(EMPTY_CLOUD_FILTERS));
    expect(cloudFilterKey({ ...a, provider: "" })).not.toBe(cloudFilterKey({ ...a, region: "" }));
  });

  it("toggles facet filters on and off", () => {
    const on = toggleCloudFilter(EMPTY_CLOUD_FILTERS, "accountId", "acct-1");
    expect(on.accountId).toBe("acct-1");
    expect(hasActiveCloudFilters(on)).toBe(true);
    const off = toggleCloudFilter(on, "accountId", "acct-1");
    expect(off.accountId).toBe("");
    expect(hasActiveCloudFilters(off)).toBe(false);
    expect(toggleCloudFilter(on, "accountId", "acct-2").accountId).toBe("acct-2");
  });

  it("maps applied filters to the API filter with empties as undefined", () => {
    expect(cloudResourceFilter({ ...EMPTY_CLOUD_FILTERS, region: "us-east-1", q: "ab" })).toEqual({
      q: undefined,
      provider: undefined,
      resourceType: undefined,
      region: "us-east-1",
      accountId: undefined,
      managementOrigin: undefined,
      owningRepoId: undefined,
    });
  });
});
