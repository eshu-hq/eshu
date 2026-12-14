import { describe, expect, it } from "vitest";

import { expectedSsoButtonText, hasTenantHint } from "./authE2EBranding.ts";

describe("expectedSsoButtonText", () => {
  it("prefixes a plain brand label", () => {
    expect(expectedSsoButtonText("GitHub")).toBe("Continue with GitHub");
    expect(expectedSsoButtonText("Okta")).toBe("Continue with Okta");
  });

  it("trims whitespace around the label", () => {
    expect(expectedSsoButtonText("  Okta  ")).toBe("Continue with Okta");
  });

  it("keeps a label already phrased as an action verbatim", () => {
    expect(expectedSsoButtonText("Continue with Okta")).toBe("Continue with Okta");
    expect(expectedSsoButtonText("Sign in with GitHub")).toBe("Sign in with GitHub");
    expect(expectedSsoButtonText("sign in with Example IdP")).toBe("sign in with Example IdP");
  });

  it("falls back to the generic SSO label for an empty label", () => {
    expect(expectedSsoButtonText("   ")).toBe("Continue with SSO");
  });
});

describe("hasTenantHint", () => {
  it("is false for the default-tenant login URLs", () => {
    expect(hasTenantHint("http://127.0.0.1:5185/")).toBe(false);
    expect(hasTenantHint("http://127.0.0.1:5185/?local=1")).toBe(false);
  });

  it("is true when a tenant_id parameter is present", () => {
    expect(hasTenantHint("http://127.0.0.1:5185/login?tenant_id=default")).toBe(true);
    expect(hasTenantHint("/?local=1&tenant_id=acme")).toBe(true);
  });
});
