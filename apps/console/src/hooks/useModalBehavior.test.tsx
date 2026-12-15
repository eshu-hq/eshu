import { fireEvent, render } from "@testing-library/react";
import { useRef } from "react";
import { describe, expect, it, vi } from "vitest";

import { useModalBehavior } from "./useModalBehavior";

function Harness({ onClose }: { readonly onClose: () => void }): React.JSX.Element {
  const closeRef = useRef<HTMLButtonElement>(null);
  useModalBehavior(closeRef, onClose);
  return (
    <button ref={closeRef} type="button">
      Close
    </button>
  );
}

describe("useModalBehavior", () => {
  it("focuses initial control on mount and invokes onClose on Escape", () => {
    const onClose = vi.fn();
    const { getByRole } = render(<Harness onClose={onClose} />);
    expect(document.activeElement).toBe(getByRole("button", { name: "Close" }));

    fireEvent.keyDown(window, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
