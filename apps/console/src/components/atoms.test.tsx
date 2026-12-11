import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { StatTile } from "./atoms";

describe("StatTile", () => {
  it("renders a semantic top border and decorative indicator dot when color is provided", () => {
    const { container } = render(
      <StatTile label="Critical findings" value={42} sub="across 3 accounts" color="var(--crit)" />,
    );

    const tile = container.querySelector<HTMLElement>(".stat-tile");
    expect(tile).not.toBeNull();
    expect(tile?.style.borderTop).toBe("3px solid var(--crit)");

    const dot = container.querySelector<HTMLElement>('.stat-tile-head span[aria-hidden="true"]');
    expect(dot).not.toBeNull();
    expect(dot?.style.background).toBe("var(--crit)");

    const valueEl = screen.getByText("42");
    expect(valueEl.tagName).toBe("STRONG");
    expect(valueEl.style.color).toBe("");
    expect(screen.getByText("across 3 accounts")).toBeInTheDocument();
  });

  it("omits border accent and dot when no color is provided", () => {
    const { container } = render(
      <StatTile label="Total repos" value={12} trend={{ dir: "up", text: "+2" }} />,
    );

    const tile = container.querySelector<HTMLElement>(".stat-tile");
    expect(tile?.style.borderTop).toBe("");
    expect(container.querySelector('.stat-tile-head span[aria-hidden="true"]')).toBeNull();
    expect(screen.getByText("+2")).toHaveClass("trend", "up");
  });
});
