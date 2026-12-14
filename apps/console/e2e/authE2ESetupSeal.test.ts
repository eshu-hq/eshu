import { describe, expect, it } from "vitest";

import {
  assertSetupOpen,
  assertSetupSealed,
  parseSetupState,
  resolveSetupClaim,
  type SetupState,
} from "./authE2ESetupSeal.ts";

const open = (claim_mode: SetupState["claim_mode"]): SetupState => ({
  needs_setup: true,
  bootstrap_mode: "generated",
  claim_mode,
});
const sealed: SetupState = {
  needs_setup: false,
  bootstrap_mode: "generated",
  claim_mode: "sealed",
};
const credential = { username: "admin", password: "pw-from-cli", recoveryCode: "rc" };

describe("parseSetupState", () => {
  it("parses a valid body", () => {
    expect(
      parseSetupState(
        '{"needs_setup":true,"bootstrap_mode":"generated","claim_mode":"setup_token"}',
      ),
    ).toEqual(open("setup_token"));
  });

  it("throws on invalid JSON, a missing field, or an unknown claim mode", () => {
    expect(() => parseSetupState("<html>")).toThrow("not valid JSON");
    expect(() => parseSetupState('{"needs_setup":true,"bootstrap_mode":"generated"}')).toThrow(
      "unexpected shape",
    );
    expect(() =>
      parseSetupState('{"needs_setup":true,"bootstrap_mode":"generated","claim_mode":"other"}'),
    ).toThrow("unexpected shape");
    expect(() => parseSetupState("null")).toThrow("unexpected shape");
  });
});

describe("assertSetupOpen / assertSetupSealed", () => {
  it("accepts an open state, optionally pinned to a claim mode", () => {
    expect(assertSetupOpen(open("generated_credential"))).toContain("generated_credential");
    expect(assertSetupOpen(open("setup_token"), "setup_token")).toContain("setup_token");
  });

  it("rejects a sealed state or a claim-mode mismatch as open", () => {
    expect(() => assertSetupOpen(sealed)).toThrow("expected first-run setup to be open");
    expect(() => assertSetupOpen(open("generated_credential"), "setup_token")).toThrow(
      "expected claim_mode setup_token",
    );
  });

  it("accepts only needs_setup=false with claim_mode sealed", () => {
    expect(assertSetupSealed(sealed)).toContain("sealed");
    expect(() => assertSetupSealed(open("generated_credential"))).toThrow("expected sealed");
    expect(() => assertSetupSealed({ ...sealed, claim_mode: "generated_credential" })).toThrow(
      "expected sealed",
    );
  });
});

describe("resolveSetupClaim", () => {
  it("claims with the generated credential when the stack advertises it", () => {
    expect(resolveSetupClaim(open("generated_credential"), "", credential)).toEqual({
      mode: "generated_credential",
      username: "admin",
      password: "pw-from-cli",
    });
  });

  it("claims with a trimmed setup token when the stack advertises setup_token", () => {
    expect(resolveSetupClaim(open("setup_token"), "  token-value  ", null)).toEqual({
      mode: "setup_token",
      setupToken: "token-value",
    });
  });

  it("fails loudly instead of falling back to the other mode", () => {
    expect(() => resolveSetupClaim(open("setup_token"), "", credential)).toThrow(
      "ESHU_E2E_SETUP_TOKEN is not set",
    );
    expect(() => resolveSetupClaim(open("generated_credential"), "tok", null)).toThrow(
      "no credential was read",
    );
    expect(() => resolveSetupClaim(sealed, "tok", credential)).toThrow("cannot claim setup");
  });
});
