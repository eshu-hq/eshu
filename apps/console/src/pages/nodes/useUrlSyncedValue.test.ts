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

  it("keeps local edits before a router transition commits, ignores older echoes, and still adopts external URL changes", () => {
    const { result, rerender } = renderHook(({ url }) => useUrlSyncedValue(url), {
      initialProps: { url: "" },
    });
    act(() => result.current[1]("l"));
    expect(result.current[0]).toBe("l");
    act(() => result.current[1]("le"));
    expect(result.current[0]).toBe("le");
    // Delayed echo of earlier keystroke must not clobber newer local value.
    rerender({ url: "l" });
    expect(result.current[0]).toBe("le");
    // Final echo settles cleanly.
    rerender({ url: "le" });
    expect(result.current[0]).toBe("le");
    // Subsequent external URL changes still take over.
    rerender({ url: "ledger" });
    expect(result.current[0]).toBe("ledger");
    rerender({ url: "" });
    expect(result.current[0]).toBe("");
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
