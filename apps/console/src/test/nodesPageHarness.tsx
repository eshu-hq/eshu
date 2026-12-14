// Shared render helpers for the /nodes workbench tests (#12818).
import { act, render } from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import type { NavigateFunction } from "react-router";

import type { EshuApiClient } from "../api/client";
import { NodesPage } from "../pages/NodesPage";

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="location">{`${location.pathname}${location.search}`}</output>;
}

// NavigateProbe hands the router's navigate function to the test so it can
// drive an external URL change (back/forward, a pasted deep link) without
// going through the page's own controls.
function NavigateProbe({
  onNavigate,
}: {
  readonly onNavigate: (navigate: NavigateFunction) => void;
}): null {
  onNavigate(useNavigate());
  return null;
}

export function renderNodes(client: EshuApiClient | undefined, path = "/nodes") {
  let navigateFn: NavigateFunction | null = null;
  const result = render(
    <MemoryRouter initialEntries={[path]}>
      <NodesPage client={client} sourceLabel="live" />
      <LocationProbe />
      <NavigateProbe
        onNavigate={(navigate) => {
          navigateFn = navigate;
        }}
      />
    </MemoryRouter>,
  );
  return {
    ...result,
    // navigate performs an in-router URL change, as a browser back/forward or
    // a pasted link would, outside the page's own controls.
    navigate: (to: string): void => {
      act(() => {
        void navigateFn?.(to);
      });
    },
  };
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
