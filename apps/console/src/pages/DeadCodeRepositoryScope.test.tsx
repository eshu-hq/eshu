import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import { DeadCodePage } from "./DeadCodePage";
import { RepositoryCoverageTile } from "./DeadCodeRepositoryCoverageTile";
import { demoModel } from "../console/demoModel";
import type { ConsoleModel } from "../console/types";

describe("DeadCodePage repository scoping", () => {
  it("counts unresolved repositories by canonical id instead of display label", async () => {
    const model: ConsoleModel = {
      ...demoModel,
      findings: [
        {
          id: "dead-1",
          type: "Dead code",
          entity: "unresolved repository",
          title: "Unreferenced symbol first",
          detail: "server/first.ts · unused",
          truth: "derived",
          filePath: "server/first.ts",
          repoId: "repository:r_11111111",
        },
        {
          id: "dead-2",
          type: "Dead code",
          entity: "unresolved repository",
          title: "Unreferenced symbol second",
          detail: "server/second.ts · unused",
          truth: "derived",
          filePath: "server/second.ts",
          repoId: "repository:r_22222222",
        },
      ],
    };

    render(
      <MemoryRouter>
        <DeadCodePage model={model} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Repositories represented")).toBeInTheDocument();
    expect(
      await screen.findByRole("button", { name: /Show repository breakdown/ }),
    ).toHaveTextContent("2");
    expect(await screen.findAllByText("unresolved repository")).toHaveLength(2);
  });

  it("disables RepositoryCoverageTile with consistent accessible name and em-dash when unavailable", () => {
    render(<RepositoryCoverageTile count={3} expanded onToggle={() => undefined} unavailable />);

    const button = screen.getByRole("button", { name: /Repositories represented/ });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("aria-expanded", "false");
    expect(button).toHaveTextContent("—");
    expect(button).toHaveTextContent("API not available");
  });
});
