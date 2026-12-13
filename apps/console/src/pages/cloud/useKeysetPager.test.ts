import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { useKeysetPager } from "./useKeysetPager";

interface Page {
  readonly label: string;
  readonly next: string | null;
}

// deferredLoader records each request and lets the test resolve it later, so
// responses can be delivered out of order.
function deferredLoader() {
  const pending = new Map<string, (page: Page) => void>();
  const calls: string[] = [];
  return {
    calls,
    pending,
    load: (scope: string) => (cursor: string | null) => {
      const key = `${scope}|${cursor ?? ""}`;
      calls.push(key);
      return new Promise<Page>((resolve) => pending.set(key, resolve));
    },
    resolve(key: string, page: Page) {
      const fn = pending.get(key);
      if (!fn) throw new Error(`no pending request ${key}`);
      pending.delete(key);
      fn(page);
    },
  };
}

function usePager(scope: string, loader: ReturnType<typeof deferredLoader>, enabled = true) {
  return useKeysetPager<string, Page>({
    enabled,
    scopeKey: scope,
    load: loader.load(scope),
    nextCursor: (page) => page.next,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed",
  });
}

describe("useKeysetPager", () => {
  it("pages forward and back with the cursor stack", async () => {
    const loader = deferredLoader();
    const { result } = renderHook(() => usePager("a", loader));
    expect(result.current.loading).toBe(true);
    expect(result.current.canNext).toBe(false);
    await act(async () => loader.resolve("a|", { label: "p1", next: "c1" }));
    expect(result.current.page?.label).toBe("p1");
    expect(result.current.canNext).toBe(true);
    expect(result.current.canPrev).toBe(false);

    act(() => result.current.next());
    expect(result.current.pageNumber).toBe(2);
    expect(result.current.page).toBeNull();
    expect(result.current.canPrev).toBe(false);
    await waitFor(() => expect(loader.calls).toContain("a|c1"));
    await act(async () => loader.resolve("a|c1", { label: "p2", next: null }));
    expect(result.current.page?.label).toBe("p2");
    expect(result.current.canNext).toBe(false);

    act(() => result.current.prev());
    expect(result.current.pageNumber).toBe(1);
    await waitFor(() => expect(loader.calls.filter((c) => c === "a|")).toHaveLength(2));
    await act(async () => loader.resolve("a|", { label: "p1-again", next: "c1" }));
    expect(result.current.page?.label).toBe("p1-again");
  });

  it("drops a superseded page when the scope changes mid-flight", async () => {
    const loader = deferredLoader();
    const { result, rerender } = renderHook(({ scope }) => usePager(scope, loader), {
      initialProps: { scope: "a" },
    });
    await act(async () => loader.resolve("a|", { label: "a1", next: "c1" }));
    act(() => result.current.next());
    await waitFor(() => expect(loader.calls).toContain("a|c1"));

    rerender({ scope: "b" });
    expect(result.current.pageNumber).toBe(1);
    await waitFor(() => expect(loader.calls).toContain("b|"));
    await act(async () => loader.resolve("b|", { label: "b1", next: null }));
    expect(result.current.page?.label).toBe("b1");

    await act(async () => loader.resolve("a|c1", { label: "stale-a2", next: null }));
    expect(result.current.page?.label).toBe("b1");
    expect(result.current.pageNumber).toBe(1);
  });

  it("restarts at page 1 when returning to a previous scope", async () => {
    const loader = deferredLoader();
    const { result, rerender } = renderHook(({ scope }) => usePager(scope, loader), {
      initialProps: { scope: "a" },
    });
    await act(async () => loader.resolve("a|", { label: "a1", next: "c1" }));
    act(() => result.current.next());
    await waitFor(() => expect(loader.calls).toContain("a|c1"));
    await act(async () => loader.resolve("a|c1", { label: "a2", next: "c2" }));
    act(() => result.current.next());
    expect(result.current.pageNumber).toBe(3);

    await waitFor(() => expect(loader.calls).toContain("a|c2"));

    rerender({ scope: "b" });
    expect(result.current.pageNumber).toBe(1);
    await waitFor(() => expect(loader.calls[loader.calls.length - 1]).toBe("b|"));
    const before = loader.calls.length;
    rerender({ scope: "a" });
    expect(result.current.pageNumber).toBe(1);
    await waitFor(() => expect(loader.calls[loader.calls.length - 1]).toBe("a|"));
    expect(loader.calls.slice(before)).toEqual(["a|"]);
  });

  it("ignores next/prev while a page is loading", async () => {
    const loader = deferredLoader();
    const { result } = renderHook(() => usePager("a", loader));
    act(() => result.current.next());
    act(() => result.current.prev());
    expect(result.current.pageNumber).toBe(1);
    await act(async () => loader.resolve("a|", { label: "p1", next: "c1" }));
    act(() => result.current.next());
    act(() => result.current.next());
    expect(result.current.pageNumber).toBe(2);
  });

  it("surfaces an error for the current request, allows going back, and retries the failed page in place", async () => {
    const calls: string[] = [];
    let failC1 = true;
    const { result } = renderHook(() =>
      useKeysetPager<string, Page>({
        enabled: true,
        scopeKey: "s",
        load: (cursor) => {
          calls.push(cursor ?? "");
          if (cursor === "c1" && failC1) {
            return Promise.reject(new Error("HTTP 500"));
          }
          return cursor === "c1"
            ? Promise.resolve({ label: "p2-recovered", next: null })
            : Promise.resolve({ label: "p1", next: "c1" });
        },
        nextCursor: (page) => page.next,
        cursorKey: (cursor) => cursor ?? "",
        fallbackError: "failed",
      }),
    );
    await waitFor(() => expect(result.current.page?.label).toBe("p1"));
    act(() => result.current.next());
    await waitFor(() => expect(result.current.error).toBe("HTTP 500"));
    expect(result.current.page).toBeNull();
    expect(result.current.loading).toBe(false);
    expect(result.current.canPrev).toBe(true);
    expect(result.current.pageNumber).toBe(2);

    failC1 = false;
    act(() => result.current.retry());
    await waitFor(() => expect(result.current.page?.label).toBe("p2-recovered"));
    expect(result.current.pageNumber).toBe(2);
    expect(result.current.error).toBeNull();
    expect(calls).toEqual(["", "c1", "c1"]);
  });

  it("stays idle when disabled", () => {
    const loader = deferredLoader();
    const { result } = renderHook(() => usePager("a", loader, false));
    expect(result.current.loading).toBe(false);
    expect(result.current.page).toBeNull();
    expect(loader.calls).toHaveLength(0);
  });
});

describe("useKeysetPager cancellation", () => {
  function signalPager(scope: string, enabled: boolean, resetDataOnReload = false) {
    return {
      enabled,
      scopeKey: scope,
      nextCursor: (page: Page) => page.next,
      cursorKey: (cursor: string | null) => cursor ?? "",
      fallbackError: "failed",
      resetDataOnReload,
    };
  }

  it("passes each request its own signal and aborts it when the scope changes", async () => {
    const signals: AbortSignal[] = [];
    const load = (_cursor: string | null, signal: AbortSignal) => {
      signals.push(signal);
      return new Promise<Page>(() => undefined);
    };
    const { rerender } = renderHook(
      ({ scope }) => useKeysetPager<string, Page>({ ...signalPager(scope, true), load }),
      { initialProps: { scope: "a" } },
    );
    await waitFor(() => expect(signals).toHaveLength(1));

    rerender({ scope: "b" });

    expect(signals[0]?.aborted).toBe(true);
    await waitFor(() => expect(signals).toHaveLength(2));
    expect(signals[1]?.aborted).toBe(false);
  });

  it("aborts the active page and goes idle when disabled", async () => {
    const signals: AbortSignal[] = [];
    const load = (_cursor: string | null, signal: AbortSignal) => {
      signals.push(signal);
      return new Promise<Page>(() => undefined);
    };
    const { result, rerender } = renderHook(
      ({ enabled }) => useKeysetPager<string, Page>({ ...signalPager("a", enabled), load }),
      { initialProps: { enabled: true } },
    );
    await waitFor(() => expect(signals).toHaveLength(1));

    rerender({ enabled: false });

    expect(signals[0]?.aborted).toBe(true);
    expect(result.current.loading).toBe(false);
    expect(result.current.error).toBeNull();
  });

  it("does not revive the previous page after a disable and re-enable when reset is on", async () => {
    const pending: ((page: Page) => void)[] = [];
    const load = () => new Promise<Page>((resolve) => pending.push(resolve));
    const { result, rerender } = renderHook(
      ({ enabled }) => useKeysetPager<string, Page>({ ...signalPager("a", enabled, true), load }),
      { initialProps: { enabled: true } },
    );
    await waitFor(() => expect(pending).toHaveLength(1));
    await act(async () => pending[0]?.({ label: "private", next: null }));
    expect(result.current.page?.label).toBe("private");

    rerender({ enabled: false });
    expect(result.current.page).toBeNull();
    rerender({ enabled: true });

    expect(result.current.page).toBeNull();
    expect(result.current.loading).toBe(true);
  });
});
