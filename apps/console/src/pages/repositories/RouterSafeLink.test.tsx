import { describe, expect, it } from "vitest";

import { RouterSafeLink } from "./RouterSafeLink";
import { RouterSafeLink as CanonicalRouterSafeLink } from "../../components/RouterSafeLink";

describe("pages/repositories RouterSafeLink re-export", () => {
  it("re-exports the shared components/RouterSafeLink unchanged", () => {
    expect(RouterSafeLink).toBe(CanonicalRouterSafeLink);
  });
});
