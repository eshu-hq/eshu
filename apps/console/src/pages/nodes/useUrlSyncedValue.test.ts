import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { useUrlSyncedValue } from "./useUrlSyncedValue";

describe("useUrlSyncedValue", () => {
  it("adopts an external URL change during render", () => {
    const { result, rerender } = renderHook(({ url }) => useUrlSyncedValue(url), {
      initialProps: { url: "pay" },
    });
    expect(result.current[0]).toBe("pay");
    rerender({ url: "ledger" });
    expect(result.current[0]).toBe("ledger");
  });

  it("ignores the URL echo of its own edit and keeps the newer keystroke", () => {
    const { result, rerender } = renderHook(({ url }) => useUrlSyncedValue(url), {
      initialProps: { url: "" },
    });
    act(() => result.current[1]("l"));
    act(() => result.current[1]("le"));
    rerender({ url: "le" });
    expect(result.current[0]).toBe("le");
  });

  it("keeps an unsubmitted draft until the URL itself changes", () => {
    const { result, rerender } = renderHook(
      ({ url }) => useUrlSyncedValue(url, { mirrorToUrl: false }),
      { initialProps: { url: "workload:a" } },
    );
    act(() => result.current[1]("workload:typed"));
    rerender({ url: "workload:a" });
    expect(result.current[0]).toBe("workload:typed");
    rerender({ url: "" });
    expect(result.current[0]).toBe("");
  });
});
