import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { usePageHistory } from "./usePageHistory";

describe("usePageHistory", () => {
  it("walks two hops forward and back to the exact prior tokens", () => {
    const { result } = renderHook(() => usePageHistory("scope-a", ""));
    expect(result.current.token).toBe("");
    act(() => result.current.next("c2"));
    act(() => result.current.next("c3"));
    expect(result.current.token).toBe("c3");
    expect(result.current.depth).toBe(2);
    act(() => result.current.previous());
    expect(result.current.token).toBe("c2");
    act(() => result.current.previous());
    expect(result.current.token).toBe("");
    expect(result.current.depth).toBe(0);
  });

  it("resets the stack during render when the scope changes", () => {
    const { result, rerender } = renderHook(({ scope }) => usePageHistory(scope, 0), {
      initialProps: { scope: "a" },
    });
    act(() => result.current.next(25));
    expect(result.current.token).toBe(25);
    rerender({ scope: "b" });
    expect(result.current.token).toBe(0);
    expect(result.current.depth).toBe(0);
  });

  it("reset returns to the first page without changing scope", () => {
    const { result } = renderHook(() => usePageHistory("a", 0));
    act(() => result.current.next(50));
    act(() => result.current.reset());
    expect(result.current.token).toBe(0);
  });
});
