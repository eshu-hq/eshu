import { act, render, renderHook, screen } from "@testing-library/react";
import { useRef } from "react";
import { MemoryRouter, useLocation, useSearchParams } from "react-router";
import { describe, expect, it, vi } from "vitest";

import {
  useCanonicalSearchParam,
  useFocusWhen,
  useTransientFlag,
  useUnmountCleanup,
} from "./usePageLifecycle";

describe("useUnmountCleanup", () => {
  it("invokes the latest cleanup callback only on unmount", () => {
    const first = vi.fn();
    const second = vi.fn();
    const { rerender, unmount } = renderHook(
      ({ fn }: { fn: () => void }) => useUnmountCleanup(fn),
      {
        initialProps: { fn: first },
      },
    );

    rerender({ fn: second });
    expect(first).not.toHaveBeenCalled();
    expect(second).not.toHaveBeenCalled();

    unmount();
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledTimes(1);
  });
});

describe("useFocusWhen", () => {
  it("focuses the target element when active turns true and when triggerKey changes", () => {
    function Harness({ active, triggerKey }: { active: boolean; triggerKey: number }) {
      const ref = useRef<HTMLHeadingElement>(null);
      useFocusWhen(ref, active, triggerKey);
      return (
        <div>
          <button type="button">Other</button>
          <h3 ref={ref} tabIndex={-1}>
            Result heading
          </h3>
        </div>
      );
    }

    const { rerender } = render(<Harness active={false} triggerKey={0} />);
    const heading = screen.getByRole("heading", { name: "Result heading" });
    const other = screen.getByRole("button", { name: "Other" });
    other.focus();
    expect(other).toHaveFocus();

    rerender(<Harness active={true} triggerKey={1} />);
    expect(heading).toHaveFocus();

    other.focus();
    expect(other).toHaveFocus();
    rerender(<Harness active={true} triggerKey={2} />);
    expect(heading).toHaveFocus();
  });
});

describe("useTransientFlag", () => {
  it("activates on trigger, resets after duration, supports clear, and cleans up on unmount", () => {
    vi.useFakeTimers();
    try {
      const { result, unmount } = renderHook(() => useTransientFlag(1600));
      expect(result.current.active).toBe(false);

      act(() => {
        result.current.trigger();
      });
      expect(result.current.active).toBe(true);

      act(() => {
        vi.advanceTimersByTime(1599);
      });
      expect(result.current.active).toBe(true);

      act(() => {
        vi.advanceTimersByTime(1);
      });
      expect(result.current.active).toBe(false);

      act(() => {
        result.current.trigger();
      });
      expect(result.current.active).toBe(true);

      act(() => {
        result.current.clear();
      });
      expect(result.current.active).toBe(false);

      act(() => {
        result.current.trigger();
      });
      unmount();
      act(() => {
        vi.advanceTimersByTime(2000);
      });
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("useCanonicalSearchParam", () => {
  it("replaces an alias query param with its canonical value in place", () => {
    function Probe({ canonical }: { canonical?: string }) {
      const [params, setParams] = useSearchParams();
      const location = useLocation();
      useCanonicalSearchParam("repo", canonical, params, setParams);
      return <span data-testid="search">{location.search}</span>;
    }

    render(
      <MemoryRouter initialEntries={["/semantic-search?repo=acme%2Fapp&q=retry"]}>
        <Probe canonical="repository:r_app" />
      </MemoryRouter>,
    );

    expect(screen.getByTestId("search")).toHaveTextContent("repo=repository%3Ar_app&q=retry");
  });
});
