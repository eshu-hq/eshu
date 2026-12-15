import { act, renderHook, waitFor } from "@testing-library/react";
import { StrictMode } from "react";
import { describe, expect, it, vi } from "vitest";

import { useCoalescedResource } from "./useCoalescedResource";

describe("useCoalescedResource", () => {
  it("coalesces StrictMode double-mount into a single load and resolves data", async () => {
    const load = vi.fn(async () => "payload-1");
    const token = { id: "client-1" };

    const { result } = renderHook(() => useCoalescedResource(load, token, "key-a", true), {
      wrapper: StrictMode,
    });

    await waitFor(() => expect(result.current.data).toBe("payload-1"));
    expect(result.current.loading).toBe(false);
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("clears stale data immediately when ownerToken changes and cancels prior load on unmount", async () => {
    vi.useFakeTimers();
    try {
      const cancelChecks: (() => boolean)[] = [];
      let resolveFirst!: (v: string) => void;
      const tokenA = { id: "a" };
      const tokenB = { id: "b" };

      const { result, rerender, unmount } = renderHook(
        ({ token, k }: { token: object; k: string }) =>
          useCoalescedResource(
            (isCancelled) => {
              cancelChecks.push(isCancelled);
              return new Promise<string>((resolve) => {
                resolveFirst = resolve;
              });
            },
            token,
            k,
            true,
          ),
        { initialProps: { token: tokenA, k: "k1" } },
      );

      await act(async () => {
        resolveFirst("from-a");
        await Promise.resolve();
      });
      expect(result.current.data).toBe("from-a");

      rerender({ token: tokenB, k: "k1" });
      expect(result.current.data).toBeNull();
      expect(result.current.loading).toBe(true);
      expect(cancelChecks[0]?.()).toBe(true);

      unmount();
      act(() => {
        vi.advanceTimersByTime(10);
      });
      expect(cancelChecks[1]?.()).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
});
