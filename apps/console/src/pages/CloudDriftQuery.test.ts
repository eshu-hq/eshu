import { describe, expect, it } from "vitest";

import {
  EMPTY_FILTERS,
  filtersFromSearch,
  filtersKey,
  hasBoundedScope,
  queryFor,
  searchWithFilters,
  shouldLoadAwsSurfaces,
} from "./CloudDriftQuery";

describe("CloudDriftQuery: URL-owned runtime filters", () => {
  it("reads every runtime key and drops an unknown provider", () => {
    const params = new URLSearchParams(
      "provider=gcp&account_id=a&project_id=gcp:demo-project&subscription_id=s&region=r&scope_id=x",
    );
    expect(filtersFromSearch(params, undefined)).toEqual({
      accountId: "a",
      projectId: "gcp:demo-project",
      provider: "gcp",
      region: "r",
      scopeId: "x",
      subscriptionId: "s",
    });
    expect(filtersFromSearch(new URLSearchParams("provider=oci"), undefined).provider).toBe("");
  });

  it("fills only the fields the URL leaves unset from demo defaults", () => {
    const defaults = {
      accountId: "demo-account",
      provider: "aws" as const,
      scopeId: "aws:demo-account",
    };
    expect(filtersFromSearch(new URLSearchParams("account_id=123456789012"), defaults)).toEqual({
      ...EMPTY_FILTERS,
      accountId: "123456789012",
      provider: "aws",
      scopeId: "aws:demo-account",
    });
    // An explicitly empty URL value wins over the default.
    expect(filtersFromSearch(new URLSearchParams("scope_id="), defaults).scopeId).toBe("");
  });

  it("writes trimmed runtime keys in a stable order and keeps unrelated keys", () => {
    const next = searchWithFilters(new URLSearchParams("tab=packet&scope_id=old"), {
      ...EMPTY_FILTERS,
      accountId: " 123456789012 ",
      provider: "aws",
    });
    expect(next.toString()).toBe("tab=packet&provider=aws&account_id=123456789012");
  });

  it("keys equal filter sets equally regardless of padding", () => {
    const base = { ...EMPTY_FILTERS, scopeId: "aws:123456789012:us-east-1" };
    expect(filtersKey(base)).toBe(filtersKey({ ...base, scopeId: " aws:123456789012:us-east-1 " }));
    expect(filtersKey(base)).not.toBe(filtersKey({ ...base, region: "us-east-1" }));
  });
});

describe("CloudDriftQuery: scope gating and request shape", () => {
  it("treats a project or subscription as a bounded scope", () => {
    expect(hasBoundedScope(EMPTY_FILTERS)).toBe(false);
    expect(hasBoundedScope({ ...EMPTY_FILTERS, region: "us-east-1" })).toBe(false);
    expect(hasBoundedScope({ ...EMPTY_FILTERS, projectId: "gcp:demo-project" })).toBe(true);
    expect(hasBoundedScope({ ...EMPTY_FILTERS, subscriptionId: "azure:demo-subscription" })).toBe(
      true,
    );
  });

  it("loads the AWS-only surfaces only for an AWS provider, account, or aws: scope", () => {
    expect(
      shouldLoadAwsSurfaces({ ...EMPTY_FILTERS, projectId: "gcp:demo-project", provider: "gcp" }),
    ).toBe(false);
    expect(shouldLoadAwsSurfaces({ ...EMPTY_FILTERS, scopeId: "aws:123456789012:us-east-1" })).toBe(
      true,
    );
    expect(shouldLoadAwsSurfaces({ ...EMPTY_FILTERS, accountId: "123456789012" })).toBe(true);
  });

  it("sends project and subscription aliases and omits blank fields", () => {
    expect(
      queryFor({ ...EMPTY_FILTERS, projectId: " gcp:demo-project ", provider: "gcp" }, 50),
    ).toEqual({
      accountId: undefined,
      limit: 50,
      offset: 50,
      projectId: "gcp:demo-project",
      provider: "gcp",
      region: undefined,
      scopeId: undefined,
      subscriptionId: undefined,
    });
  });
});
