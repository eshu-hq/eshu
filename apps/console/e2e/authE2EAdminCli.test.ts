import { describe, expect, it } from "vitest";

import {
  assertReopenDenied,
  assertReopenSucceeded,
  buildAdminCliEnv,
  reopenSetupArgs,
  resetCredentialArgs,
} from "./authE2EAdminCli.ts";

const options = {
  postgresDSN: "postgresql://example/db",
  authSecretEncKey: "key",
  allowReopen: false,
};

describe("buildAdminCliEnv", () => {
  it("strips an inherited ESHU_AUTH_SETUP_REOPEN so a denial proof cannot pass falsely", () => {
    const env = buildAdminCliEnv({ ESHU_AUTH_SETUP_REOPEN: "true", PATH: "/bin" }, options);
    expect(env.ESHU_AUTH_SETUP_REOPEN).toBeUndefined();
    expect(env.PATH).toBe("/bin");
  });

  it("sets ESHU_AUTH_SETUP_REOPEN=true only when the call opts in", () => {
    const env = buildAdminCliEnv({}, { ...options, allowReopen: true });
    expect(env.ESHU_AUTH_SETUP_REOPEN).toBe("true");
  });

  it("injects the stack DSN and data-encryption key over inherited values", () => {
    const env = buildAdminCliEnv(
      { ESHU_POSTGRES_DSN: "other", ESHU_AUTH_SECRET_ENC_KEY: "old" },
      options,
    );
    expect(env.ESHU_POSTGRES_DSN).toBe("postgresql://example/db");
    expect(env.ESHU_AUTH_SECRET_ENC_KEY).toBe("key");
  });

  it("does not mutate the base environment", () => {
    const base = { ESHU_AUTH_SETUP_REOPEN: "true" };
    buildAdminCliEnv(base, options);
    expect(base.ESHU_AUTH_SETUP_REOPEN).toBe("true");
  });
});

describe("admin CLI argument builders", () => {
  it("builds the reset command with the current super-user username", () => {
    expect(resetCredentialArgs("owner-user")).toEqual([
      "admin",
      "reset-initial-credential",
      "--username",
      "owner-user",
    ]);
  });

  it("omits --confirm for the missing-confirmation proof", () => {
    expect(reopenSetupArgs(false)).toEqual(["admin", "reopen-setup"]);
    expect(reopenSetupArgs(true)).toEqual(["admin", "reopen-setup", "--confirm"]);
  });
});

describe("assertReopenDenied", () => {
  const refusal =
    "Error: reopening first-run setup is disabled; set ESHU_AUTH_SETUP_REOPEN=true and pass --confirm";

  it("accepts a non-zero exit that carries the policy refusal", () => {
    expect(assertReopenDenied({ exitCode: 1, stdout: "", stderr: refusal }, "no env")).toBe(
      "no env: refused (exit 1)",
    );
  });

  it("rejects a zero exit", () => {
    expect(() => assertReopenDenied({ exitCode: 0, stdout: "", stderr: "" }, "no env")).toThrow(
      "unexpectedly succeeded",
    );
  });

  it("rejects a non-zero exit that is not the policy refusal (e.g. DB down)", () => {
    expect(() =>
      assertReopenDenied(
        { exitCode: 1, stdout: "", stderr: "ping postgres connection: refused" },
        "x",
      ),
    ).toThrow("no reopen policy refusal");
  });

  it("rejects refusal output that still shows the success banner", () => {
    expect(() =>
      assertReopenDenied({ exitCode: 1, stdout: "first-run setup reopened", stderr: refusal }, "x"),
    ).toThrow("success banner");
  });
});

describe("assertReopenSucceeded", () => {
  it("accepts exit 0 with the audited banner", () => {
    expect(
      assertReopenSucceeded({
        exitCode: 0,
        stdout: "first-run setup reopened (audited as setup_reopened)\n",
        stderr: "",
      }),
    ).toContain("accepted");
  });

  it("rejects a non-zero exit and a bannerless zero exit", () => {
    expect(() => assertReopenSucceeded({ exitCode: 1, stdout: "", stderr: "boom" })).toThrow(
      "failed",
    );
    expect(() => assertReopenSucceeded({ exitCode: 0, stdout: "ok", stderr: "" })).toThrow(
      "banner",
    );
  });
});
