import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { StudioBentoStrip } from "./StudioBentoStrip";

describe("StudioBentoStrip", () => {
  it("renders inline sparklines when spark points are provided and omits them when empty", () => {
    render(
      <StudioBentoStrip
        ariaLabel="Runtime sparklines"
        tiles={[
          {
            id: "queue",
            kicker: "Queue outstanding",
            spark: [4, 7, 12, 9],
            sub: "2 in-flight",
            tone: "violet",
            value: "9",
          },
          {
            id: "empty-series",
            kicker: "Dead letters",
            spark: [],
            sub: "needs replay",
            tone: "crit",
            value: "0",
          },
          {
            id: "warn-series",
            kicker: "Lagging collectors",
            spark: [1, 2, 3],
            sub: "warn tone",
            tone: "warn",
            value: "3",
          },
        ]}
      />,
    );

    const region = screen.getByRole("region", { name: "Runtime sparklines" });
    const sparklines = region.querySelectorAll(".studio-bento-spark svg");
    expect(sparklines).toHaveLength(2);
    expect(
      screen.getByText("Queue outstanding").closest(".studio-bento-tile")?.querySelector("svg"),
    ).not.toBeNull();
    expect(
      screen.getByText("Dead letters").closest(".studio-bento-tile")?.querySelector("svg"),
    ).toBeNull();
    const warnPath = screen
      .getByText("Lagging collectors")
      .closest(".studio-bento-tile")
      ?.querySelector("svg path[fill='none']");
    expect(warnPath).toHaveAttribute("stroke", "var(--med)");
  });
});
