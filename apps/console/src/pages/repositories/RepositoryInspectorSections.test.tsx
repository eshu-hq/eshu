// Repository inspector sections (#12804 review round 1):
//   - the deployed-infrastructure total is a lower bound ("N+") only when Go
//     reports candidate_cap_reached, never merely because more pages exist;
//   - with no API client every section says the connection is unavailable
//     instead of spinning forever or claiming an empty result.
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { RepositoryDeployedInfraSection } from "./RepositoryDeployedInfraSection";
import { RepositoryContextSection, RepositoryCoverageSection } from "./RepositoryInsightSections";
import { RepositoryInspector } from "./RepositoryInspector";
import { RepositoryManifestSection } from "./RepositoryManifestSection";
import type { EshuApiClient } from "../../api/client";
import { repositoryWorkbenchClient } from "../../test/repositoryWorkbenchClient";

const REPO_ID = "repository:checkout-service";
const UNAVAILABLE = "Live Eshu API connection unavailable.";

// candidateCapClient serves the wire-faithful demo page, then marks the result
// the way Go does when a per-leg candidate bound fired (store.go,
// handler.go): partial_reasons gains candidate_cap_reached and pagination
// reports a lower-bound total.
function candidateCapClient(): EshuApiClient {
  const inner = repositoryWorkbenchClient().client;
  return {
    get: async (path: string, init?: { readonly signal?: AbortSignal }) => {
      const env = (await inner.get(path, init)) as { data: Record<string, unknown> | null };
      if (env.data === null || !path.includes("/deployed-infrastructure")) return env;
      return {
        ...env,
        data: {
          ...env.data,
          partial_reasons: ["candidate_cap_reached"],
          pagination: { total_count_accuracy: "lower_bound" },
        },
      };
    },
  } as unknown as EshuApiClient;
}

function matchedLine(): HTMLElement {
  return screen.getByText((_, element) =>
    element?.tagName === "P" ? /\bmatched\b/.test(element.textContent ?? "") : false,
  );
}

describe("RepositoryDeployedInfraSection total accuracy", () => {
  it("shows an exact total on page 1 of a multi-page, non-capped result", async () => {
    const fake = repositoryWorkbenchClient();
    render(<RepositoryDeployedInfraSection client={fake.client} repositoryId={REPO_ID} />);
    expect(await screen.findByLabelText("Deployed infrastructure pagination")).toBeInTheDocument();
    expect(matchedLine().textContent).toMatch(/^33 matched/);
    expect(matchedLine().textContent).not.toMatch(/33\+/);
  });

  it("marks the total as a lower bound when Go reports candidate_cap_reached", async () => {
    render(<RepositoryDeployedInfraSection client={candidateCapClient()} repositoryId={REPO_ID} />);
    expect(await screen.findByLabelText("Deployed infrastructure pagination")).toBeInTheDocument();
    expect(matchedLine().textContent).toMatch(/^33\+ matched/);
  });
});

describe("inspector sections without an API client", () => {
  it.each([
    ["context", () => <RepositoryContextSection repositoryId={REPO_ID} />],
    ["coverage", () => <RepositoryCoverageSection repositoryId={REPO_ID} />],
    ["deployed infrastructure", () => <RepositoryDeployedInfraSection repositoryId={REPO_ID} />],
    ["manifests", () => <RepositoryManifestSection repositoryId={REPO_ID} />],
  ])("%s says the connection is unavailable instead of loading", (_, element) => {
    render(element());
    expect(screen.getByText(UNAVAILABLE)).toBeInTheDocument();
    expect(screen.queryByText(/Loading/)).not.toBeInTheDocument();
    expect(screen.queryByText(/^No /)).not.toBeInTheDocument();
  });

  it("the inspector overview says the connection is unavailable instead of spinning", () => {
    render(
      <MemoryRouter>
        <RepositoryInspector selectedId={REPO_ID} selectedRow={null} />
      </MemoryRouter>,
    );
    expect(screen.getByText(UNAVAILABLE)).toBeInTheDocument();
    expect(screen.queryByText("Loading detail…")).not.toBeInTheDocument();
  });
});
