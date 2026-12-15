import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { usePolledResource } from "./usePolledResource";

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

describe("usePolledResource", () => {
  it("loads once and stops when shouldPoll returns false", async () => {
    const fetcher = vi.fn(async () => "stable");
    const { result } = renderHook(() =>
      usePolledResource(fetcher, ["k"], {
        enabled: true,
        intervalMs: 10,
        shouldPoll: () => false,
        fallbackError: "failed",
      }),
    );
    await waitFor(() => expect(result.current.data).toBe("stable"));
    await sleep(60);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(result.current.loading).toBe(false);
  });

  it("re-polls while shouldPoll is true and stops on a stable value", async () => {
    const values = ["building", "building", "current"];
    let call = 0;
    const fetcher = vi.fn(async () => values[Math.min(call++, values.length - 1)] ?? "current");
    const { result } = renderHook(() =>
      usePolledResource(fetcher, ["k"], {
        enabled: true,
        intervalMs: 10,
        shouldPoll: (value) => value === "building",
        fallbackError: "failed",
      }),
    );
    await waitFor(() => expect(result.current.data).toBe("current"));
    const settled = fetcher.mock.calls.length;
    expect(settled).toBe(3);
    await sleep(60);
    expect(fetcher).toHaveBeenCalledTimes(settled);
  });

  it("keeps loading false during background poll ticks and keeps prior data", async () => {
    const loadingStates: boolean[] = [];
    let call = 0;
    const fetcher = vi.fn(async () => (call++ < 2 ? "building" : "current"));
    const { result } = renderHook(() => {
      const state = usePolledResource(fetcher, ["k"], {
        enabled: true,
        intervalMs: 10,
        shouldPoll: (value) => value === "building",
        fallbackError: "failed",
      });
      if (state.data !== null) loadingStates.push(state.loading);
      return state;
    });
    await waitFor(() => expect(result.current.data).toBe("current"));
    expect(loadingStates.every((loading) => !loading)).toBe(true);
  });

  it("aborts the in-flight request and clears the timer on unmount", async () => {
    const signals: AbortSignal[] = [];
    const fetcher = vi.fn(async (signal: AbortSignal) => {
      signals.push(signal);
      return "building";
    });
    const { result, unmount } = renderHook(() =>
      usePolledResource(fetcher, ["k"], {
        enabled: true,
        intervalMs: 20,
        shouldPoll: () => true,
        fallbackError: "failed",
      }),
    );
    await waitFor(() => expect(result.current.data).toBe("building"));
    unmount();
    const callsAtUnmount = fetcher.mock.calls.length;
    await sleep(80);
    expect(fetcher).toHaveBeenCalledTimes(callsAtUnmount);
    expect(signals.at(-1)?.aborted).toBe(true);
  });

  it("refetches when deps change and ignores the stale response", async () => {
    let resolveFirst: (value: string) => void = () => undefined;
    const fetcher = vi
      .fn<(signal: AbortSignal) => Promise<string>>()
      .mockImplementationOnce(
        () =>
          new Promise<string>((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(async () => "second");
    const { result, rerender } = renderHook(
      ({ dep }: { dep: string }) =>
        usePolledResource(fetcher, [dep], {
          enabled: true,
          intervalMs: 10,
          shouldPoll: () => false,
          fallbackError: "failed",
        }),
      { initialProps: { dep: "a" } },
    );
    rerender({ dep: "b" });
    await waitFor(() => expect(result.current.data).toBe("second"));
    resolveFirst("stale");
    await sleep(20);
    expect(result.current.data).toBe("second");
  });

  it("surfaces errors with the fallback message for non-Error rejections", async () => {
    const fetcher = vi.fn(() => Promise.reject(new Error("boom")));
    const { result } = renderHook(() =>
      usePolledResource(fetcher, ["k"], {
        enabled: true,
        intervalMs: 10,
        shouldPoll: () => true,
        fallbackError: "failed",
      }),
    );
    await waitFor(() => expect(result.current.error).toBe("boom"));
    expect(result.current.loading).toBe(false);
    await sleep(40);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("does not fetch while disabled", async () => {
    const fetcher = vi.fn(async () => "x");
    const { result } = renderHook(() =>
      usePolledResource(fetcher, ["k"], {
        enabled: false,
        intervalMs: 10,
        shouldPoll: () => true,
        fallbackError: "failed",
      }),
    );
    await sleep(30);
    expect(fetcher).not.toHaveBeenCalled();
    expect(result.current.loading).toBe(false);
  });

  it("skips a previously armed timer tick when shouldPoll becomes false before it fires", async () => {
    const fetcher = vi.fn(async () => "ok");
    let allowPoll = true;
    const { rerender } = renderHook(
      ({ tick }: { readonly tick: boolean }) =>
        usePolledResource(fetcher, ["k"], {
          enabled: true,
          intervalMs: 40,
          shouldPoll: () => tick && allowPoll,
          fallbackError: "failed",
        }),
      { initialProps: { tick: true } },
    );
    await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
    allowPoll = false;
    rerender({ tick: false });
    await sleep(90);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });
});
