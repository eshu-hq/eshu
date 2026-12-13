import { fireEvent, render, screen } from "@testing-library/react";
import { vi } from "vitest";

import { ImpactSelectedEdges } from "./ImpactSelectedEdges";

describe("ImpactSelectedEdges", () => {
  it("uses graph labels and a human relationship verb before canonical identities", () => {
    render(
      <ImpactSelectedEdges
        edges={[
          {
            layer: "deploy",
            s: "repository:r_config",
            t: "repository:r_catalog",
            verb: "DEPLOYS_FROM",
          },
        ]}
        nodes={[
          { col: 0, id: "repository:r_config", kind: "repo", label: "deployment-config" },
          { col: 1, id: "repository:r_catalog", kind: "repo", label: "catalog-api" },
        ]}
        selectedID="repository:r_config"
      />,
    );

    expect(
      screen.getByRole("listitem", { name: "deployment-config deploys from catalog-api" }),
    ).toBeInTheDocument();
    expect(screen.getByText("repository:r_config → repository:r_catalog")).toBeInTheDocument();
  });

  it("selects the far endpoint of an edge on the graph when it is rendered", () => {
    const onSelectNode = vi.fn();
    render(
      <ImpactSelectedEdges
        edges={[
          {
            layer: "deploy",
            s: "repository:r_config",
            t: "repository:r_catalog",
            verb: "DEPLOYS_FROM",
          },
          {
            layer: "deploy",
            s: "repository:r_config",
            t: "repository:r_missing",
            verb: "DEPLOYS_FROM",
          },
        ]}
        nodes={[
          { col: 0, id: "repository:r_config", kind: "repo", label: "deployment-config" },
          { col: 1, id: "repository:r_catalog", kind: "repo", label: "catalog-api" },
        ]}
        onSelectNode={onSelectNode}
        selectedID="repository:r_config"
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Select catalog-api on graph" }));
    expect(onSelectNode).toHaveBeenCalledWith("repository:r_catalog");
    expect(
      screen.queryByRole("button", { name: "Select deployment-config on graph" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Select repository:r_missing on graph" }),
    ).not.toBeInTheDocument();
  });
});
