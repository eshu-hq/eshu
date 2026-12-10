import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { useAsyncResource } from "./useAsyncResource";

describe("useAsyncResource", () => {
  it("loads data, updates loaded flag, and invokes onSuccess", async () => {
    const onSuccess = vi.fn();
    const fetcher = vi.fn(async () => ({ count: 7 }));

    const { result } = renderHook(() =>
      useAsyncResource(fetcher, ["k1"], {
        enabled: true,
        initialLoading: true,
        fallbackError: "load failed",
        onSuccess,
      }),
    );

    expect(result.current.loading).toBe(true);
    await waitFor(() => expect(result.current.loading).toBe(false));

    expect(result.current.data).toEqual({ count: 7 });
    expect(result.current.loaded).toBe(true);
    expect(result.current.error).toBeNull();
    expect(onSuccess).toHaveBeenCalledWith({ count: 7 });
  });

  it("clears loading, error, and data (when resetDataOnReload is true) when enabled flips false", async () => {
    const fetcher = vi.fn(async () => "payload");

    const { result, rerender } = renderHook(
      ({ enabled }: { enabled: boolean }) =>
        useAsyncResource(fetcher, ["k1"], {
          enabled,
          resetDataOnReload: true,
          fallbackError: "load failed",
        }),
      { initialProps: { enabled: true } },
    );

    await waitFor(() => expect(result.current.data).toBe("payload"));

    rerender({ enabled: false });

    await waitFor(() => expect(result.current.data).toBeNull());
    expect(result.current.loading).toBe(false);
    expect(result.current.error).toBeNull();
  });

  it("ignores stale responses when deps change before an earlier request settles", async () => {
    let resolveFirst!: (value: string) => void;
    let resolveSecond!: (value: string) => void;
    const fetcher = vi
      .fn<() => Promise<string>>()
      .mockImplementationOnce(
        () =>
          new Promise<string>((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise<string>((resolve) => {
            resolveSecond = resolve;
          }),
      );

    const { result, rerender } = renderHook(
      ({ dep }: { dep: string }) =>
        useAsyncResource(fetcher, [dep], {
          enabled: true,
          fallbackError: "load failed",
        }),
      { initialProps: { dep: "a" } },
    );

    rerender({ dep: "b" });
    resolveSecond("fresh");
    await waitFor(() => expect(result.current.data).toBe("fresh"));

    resolveFirst("stale");
    await Promise.resolve();
    expect(result.current.data).toBe("fresh");
  });

  it("surfaces Error messages and fallback strings on rejection", async () => {
    const failingError = vi.fn<() => Promise<string>>(async () => {
      throw new Error("boom");
    });

    const { result, rerender } = renderHook(
      ({ fn, key }: { fn: () => Promise<string>; key: string }) =>
        useAsyncResource(fn, [key], {
          enabled: true,
          fallbackError: "fallback error",
        }),
      { initialProps: { fn: failingError, key: "err" } },
    );

    await waitFor(() => expect(result.current.error).toBe("boom"));

    const failingNonError = vi.fn(
      () =>
        new Promise<string>((_resolve, reject) => {
          // eslint-disable-next-line @typescript-eslint/prefer-promise-reject-errors -- exercises non-Error rejection fallback
          reject("non-error");
        }),
    );
    rerender({ fn: failingNonError, key: "non-err" });

    await waitFor(() => expect(result.current.error).toBe("fallback error"));
  });
});
