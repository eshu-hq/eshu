import { render, screen, within } from "@testing-library/react";

import { ServiceDeploymentLaneMap } from "./ServiceDeploymentLaneMap";
import type { ServiceSpotlight } from "../api/serviceSpotlight";

describe("ServiceDeploymentLaneMap", () => {
  it("exposes the lane graph as a named group of buttons, not an image", () => {
    const spotlight = {
      lanes: [
        {
          environments: ["prod"],
          evidenceCount: 1,
          label: "Kubernetes GitOps",
          relationshipTypes: ["DEPLOYS_FROM"],
          resolvedCount: 1,
          sourceRepos: ["helm-charts"],
        },
      ],
      name: "catalog-api",
    } as unknown as ServiceSpotlight;

    render(<ServiceDeploymentLaneMap spotlight={spotlight} />);

    const graph = screen.getByRole("group", { name: "catalog-api deployment lanes" });
    expect(
      within(graph).getByRole("button", { name: "Kubernetes GitOps prod lane" }),
    ).toBeVisible();
    expect(screen.queryByRole("img", { name: "catalog-api deployment lanes" })).toBeNull();
  });
});
