import { describe, expect, it } from "vitest";

import {
  formatAccountDisplay,
  formatResourceIdentity,
  shortInstanceProfileName,
} from "./identityFormat";

describe("identityFormat", () => {
  it("pairs account name alongside account ID when both are present", () => {
    expect(formatAccountDisplay("111122223333", "demo-prod")).toEqual({
      primary: "demo-prod",
      secondary: "111122223333",
      combined: "demo-prod (111122223333)",
    });
  });

  it("does not duplicate account ID when name is absent or matches ID", () => {
    expect(formatAccountDisplay("111122223333", "")).toEqual({
      primary: "111122223333",
      secondary: null,
      combined: "111122223333",
    });
    expect(formatAccountDisplay("111122223333", "111122223333")).toEqual({
      primary: "111122223333",
      secondary: null,
      combined: "111122223333",
    });
  });

  it("extracts readable profile name from IAM instance profile ARN", () => {
    expect(
      shortInstanceProfileName(
        "arn:aws:iam::222233334444:instance-profile/web-api.internal.example",
      ),
    ).toBe("web-api.internal.example");
    expect(shortInstanceProfileName("")).toBeNull();
  });

  it("pairs instance profile name beside EC2 instance ID without repeating ID", () => {
    expect(
      formatResourceIdentity({
        id: "i-01004d41f39bf120e",
        name: "i-01004d41f39bf120e",
        instanceProfile: "arn:aws:iam::222233334444:instance-profile/web-api.internal.example",
      }),
    ).toEqual({
      primary: "web-api.internal.example",
      secondary: "i-01004d41f39bf120e",
      combined: "web-api.internal.example (i-01004d41f39bf120e)",
    });
  });

  it("avoids duplicating ID when neither name nor profile differs from ID", () => {
    expect(
      formatResourceIdentity({
        id: "i-04378643f70b8a8df",
        name: "i-04378643f70b8a8df",
      }),
    ).toEqual({
      primary: "i-04378643f70b8a8df",
      secondary: null,
      combined: "i-04378643f70b8a8df",
    });
  });
});
