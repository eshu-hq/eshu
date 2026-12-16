import { render, renderHook, screen } from "@testing-library/react";
import { StrictMode, useRef } from "react";
import { MemoryRouter, useLocation, useSearchParams } from "react-router";
import { describe, expect, it, vi } from "vitest";

import {
  useCanonicalSearchParam,
  useFocusWhen,
  useIsMountedRef,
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

describe("useIsMountedRef", () => {
  it("stays true under React StrictMode and flips false only on real unmount", () => {
    const { result, unmount } = renderHook(() => useIsMountedRef(), {
      wrapper: StrictMode,
    });
    expect(result.current.current).toBe(true);
    unmount();
    expect(result.current.current).toBe(false);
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
