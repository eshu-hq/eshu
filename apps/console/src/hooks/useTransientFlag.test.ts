import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useTransientFlag } from "./useTransientFlag";

describe("useTransientFlag", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("activates on trigger and resets after durationMs", () => {
    const { result } = renderHook(() => useTransientFlag(1400));
    expect(result.current[0]).toBe(false);

    act(() => {
      result.current[1]();
    });
    expect(result.current[0]).toBe(true);

    act(() => {
      vi.advanceTimersByTime(1400);
    });
    expect(result.current[0]).toBe(false);
  });

  it("clears pending timer cleanly on unmount and does not fire afterward", () => {
    const clearSpy = vi.spyOn(globalThis, "clearTimeout");
    const { result, unmount } = renderHook(() => useTransientFlag(1400));

    act(() => {
      result.current[1]();
    });
    expect(vi.getTimerCount()).toBe(1);
    unmount();
    expect(clearSpy).toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
    act(() => {
      vi.advanceTimersByTime(2000);
    });
  });

  it("supports clearing the flag and cancelling the pending timer immediately", () => {
    const { result } = renderHook(() => useTransientFlag(1400));

    act(() => {
      result.current[1]();
    });
    expect(result.current[0]).toBe(true);
    expect(vi.getTimerCount()).toBe(1);

    act(() => {
      result.current[2]();
    });
    expect(result.current[0]).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
  });
});
