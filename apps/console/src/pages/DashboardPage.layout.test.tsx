import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { DashboardPage } from "./DashboardPage";
import { demoModel } from "../console/demoModel";

describe("DashboardPage layout and KPI formatting", () => {
  it("formats fleet workload and instance sub-counts via fmt() and wraps findings in an accessible scroll region", () => {
    expect(readFileSync(resolve(__dirname, "DashboardPage.tsx"), "utf8")).toMatch(
      /import\s+["']\.\/liveInventory\.css["'];/,
    );
    const css = readFileSync(resolve(__dirname, "liveInventory.css"), "utf8");
    expect(css).toMatch(/\.table-scroll:focus-visible\s*\{/);
    const styleEl = document.createElement("style");
    styleEl.textContent = css;
    document.head.appendChild(styleEl);
    try {
      render(
        <DashboardPage
          model={{
            ...demoModel,
            runtime: {
              ...demoModel.runtime,
              repositories: 3500,
              workloads: 1250,
              instances: 2400,
            },
          }}
        />,
        { wrapper: MemoryRouter },
      );

      expect(screen.getByText("1.3k services · 2.4k workloads")).toBeInTheDocument();
      const region = screen.getByRole("region", { name: "Highest-severity findings table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
