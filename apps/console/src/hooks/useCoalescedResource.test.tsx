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

  it("ignores late resolution and rejection from a superseded load after switching ownerToken", async () => {
    let resolveA!: (v: string) => void;
    let resolveB!: (v: string) => void;
    let rejectC!: (err: Error) => void;
    let resolveD!: (v: string) => void;

    const tokenA = { id: "a" };
    const tokenB = { id: "b" };
    const tokenC = { id: "c" };
    const tokenD = { id: "d" };

    const { result, rerender } = renderHook(
      ({ token }: { token: { id: string } }) =>
        useCoalescedResource(
          () => {
            if (token === tokenA)
              return new Promise<string>((resolve) => {
                resolveA = resolve;
              });
            if (token === tokenB)
              return new Promise<string>((resolve) => {
                resolveB = resolve;
              });
            if (token === tokenC) {
              return new Promise<string>((_, reject) => {
                rejectC = reject;
              });
            }
            return new Promise<string>((resolve) => {
              resolveD = resolve;
            });
          },
          token,
          "k1",
          true,
        ),
      { initialProps: { token: tokenA } },
    );

    // Switch from A to B while A is still pending.
    rerender({ token: tokenB });
    expect(result.current.data).toBeNull();
    expect(result.current.loading).toBe(true);

    // A resolves late after the token switch: stale value must be dropped.
    await act(async () => {
      resolveA("stale-from-a");
      await Promise.resolve();
    });
    expect(result.current.data).toBeNull();
    expect(result.current.loading).toBe(true);

    // B resolves cleanly.
    await act(async () => {
      resolveB("fresh-from-b");
      await Promise.resolve();
    });
    expect(result.current.data).toBe("fresh-from-b");
    expect(result.current.loading).toBe(false);

    // Switch to C (which stays pending), then to D, then reject C late.
    rerender({ token: tokenC });
    rerender({ token: tokenD });
    await act(async () => {
      rejectC(new Error("stale-error-from-c"));
      await Promise.resolve();
    });
    expect(result.current.error).toBeNull();
    expect(result.current.loading).toBe(true);

    await act(async () => {
      resolveD("fresh-from-d");
      await Promise.resolve();
    });
    expect(result.current.data).toBe("fresh-from-d");
    expect(result.current.error).toBeNull();
    expect(result.current.loading).toBe(false);
  });
});
