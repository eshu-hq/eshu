import { describe, expect, it } from "vitest";

import { allTests } from "./allPageTests.ts";

describe("service-report page registration", () => {
  it("registers the bare and detail service-report paths", () => {
    const paths = allTests.map((test) => test.path);
    for (const path of [
      "/service-report",
      "/service-report/ledger-service",
      "/service-report/payments-api",
      "/service-report/checkout-service",
    ]) {
      expect(paths).toContain(path);
    }
  });
});
