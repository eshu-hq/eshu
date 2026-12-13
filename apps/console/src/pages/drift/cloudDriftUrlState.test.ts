import { describe, expect, it } from "vitest";

import {
  driftSearchWithTab,
  driftTabFromSearch,
  searchWithTerraformFilters,
  terraformFiltersFromSearch,
  terraformFiltersKey,
} from "./cloudDriftUrlState";
import {
  EMPTY_FILTERS,
  filtersFromSearch,
  filtersKey,
  hasBoundedScope,
  queryFor,
  searchWithFilters,
} from "../CloudDriftQuery";

describe("cloud drift tab state", () => {
  it("defaults to runtime and omits ?tab= for it so legacy URLs stay identical", () => {
    const legacy = new URLSearchParams("account_id=123456789012&provider=aws");
    expect(driftTabFromSearch(legacy)).toBe("runtime");
    expect(driftTabFromSearch(new URLSearchParams("tab=bogus"))).toBe("runtime");
    expect(driftSearchWithTab(legacy, "runtime").toString()).toBe(legacy.toString());

    const terraform = driftSearchWithTab(legacy, "terraform");
    expect(terraform.toString()).toBe("account_id=123456789012&provider=aws&tab=terraform");
    expect(driftTabFromSearch(terraform)).toBe("terraform");
    expect(driftSearchWithTab(terraform, "runtime").toString()).toBe(legacy.toString());
    expect(driftTabFromSearch(new URLSearchParams("tab=packet"))).toBe("packet");
  });
});

describe("runtime filter URL state", () => {
  it("reads every scope key, including GCP project and Azure subscription", () => {
    const filters = filtersFromSearch(
      new URLSearchParams("provider=gcp&project_id=demo-project&subscription_id=sub-1"),
      undefined,
    );
    expect(filters).toEqual({
      ...EMPTY_FILTERS,
      projectId: "demo-project",
      provider: "gcp",
      subscriptionId: "sub-1",
    });
    expect(hasBoundedScope(filters)).toBe(true);
    expect(hasBoundedScope({ ...EMPTY_FILTERS, subscriptionId: "sub-1" })).toBe(true);
    expect(hasBoundedScope({ ...EMPTY_FILTERS, region: "us-east-1" })).toBe(false);
    expect(queryFor(filters, 0)).toMatchObject({
      projectId: "demo-project",
      subscriptionId: "sub-1",
    });
  });

  it("falls back to demo defaults field by field and ignores an unknown provider", () => {
    const filters = filtersFromSearch(new URLSearchParams("provider=oracle&region=eu-west-1"), {
      accountId: "demo-account",
      provider: "aws",
      region: "us-east-1",
      scopeId: "aws:demo-account",
    });
    expect(filters).toMatchObject({
      accountId: "demo-account",
      provider: "aws",
      region: "eu-west-1",
      scopeId: "aws:demo-account",
    });
  });

  it("writes trimmed filters, clears empty ones, and keeps tab and tf_* keys", () => {
    const params = new URLSearchParams("tab=terraform&tf_scope_id=state_snapshot:s3:a&region=x");
    const next = searchWithFilters(params, {
      ...EMPTY_FILTERS,
      accountId: " 123456789012 ",
      provider: "aws",
    });
    expect(next.get("account_id")).toBe("123456789012");
    expect(next.get("provider")).toBe("aws");
    expect(next.has("region")).toBe(false);
    expect(next.get("tab")).toBe("terraform");
    expect(next.get("tf_scope_id")).toBe("state_snapshot:s3:a");
    expect(searchWithFilters(next, EMPTY_FILTERS).toString()).toBe(
      "tab=terraform&tf_scope_id=state_snapshot%3As3%3Aa",
    );
    expect(filtersKey({ ...EMPTY_FILTERS, accountId: " a " })).toBe(
      filtersKey({ ...EMPTY_FILTERS, accountId: "a" }),
    );
  });
});

describe("terraform filter URL state", () => {
  it("reads tf_* keys, drops unknown enums, and applies the demo scope only when unset", () => {
    const params = new URLSearchParams(
      "tf_address=aws_instance.api&tf_outcome=stale&tf_drift_kind=attribute_drift",
    );
    expect(terraformFiltersFromSearch(params, "state_snapshot:s3:demo-prod")).toEqual({
      address: "aws_instance.api",
      driftKind: "attribute_drift",
      outcome: "",
      scopeId: "state_snapshot:s3:demo-prod",
    });
    expect(
      terraformFiltersFromSearch(new URLSearchParams("tf_scope_id=&tf_outcome=exact"), "x"),
    ).toMatchObject({ outcome: "exact", scopeId: "" });
  });

  it("writes and clears only tf_* keys", () => {
    const params = new URLSearchParams("tab=terraform&account_id=123456789012");
    const next = searchWithTerraformFilters(params, {
      address: "",
      driftKind: "added_in_state",
      outcome: "derived",
      scopeId: " state_snapshot:s3:a ",
    });
    expect(next.toString()).toBe(
      "tab=terraform&account_id=123456789012&tf_scope_id=state_snapshot%3As3%3Aa&tf_outcome=derived&tf_drift_kind=added_in_state",
    );
    expect(
      searchWithTerraformFilters(next, {
        address: "",
        driftKind: "",
        outcome: "",
        scopeId: "",
      }).toString(),
    ).toBe("tab=terraform&account_id=123456789012");
    expect(terraformFiltersKey({ address: "", driftKind: "", outcome: "", scopeId: " a " })).toBe(
      terraformFiltersKey({ address: "", driftKind: "", outcome: "", scopeId: "a" }),
    );
  });
});
