// Shared render helpers for the /nodes workbench tests (#12818).
import { render } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";

import type { EshuApiClient } from "../api/client";
import { NodesPage } from "../pages/NodesPage";

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="location">{`${location.pathname}${location.search}`}</output>;
}

export function renderNodes(client: EshuApiClient | undefined, path = "/nodes") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <NodesPage client={client} sourceLabel="live" />
      <LocationProbe />
    </MemoryRouter>,
  );
}

export function param(url: string, key: string): string | null {
  return new URL(url, "https://eshu.example.test").searchParams.get(key);
}

// rowNames reads the entity table's name column.
export function rowNames(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll("tbody td.t-name")).map(
    (cell) => cell.textContent?.trim() ?? "",
  );
}
