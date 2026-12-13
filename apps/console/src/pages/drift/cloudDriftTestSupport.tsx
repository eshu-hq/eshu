// Shared helpers for the /cloud-drift workbench tests (#12733).
import { render } from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { CloudDriftPage } from "../CloudDriftPage";
import type { CloudDriftDemoDefaults } from "../CloudDriftPage";

export function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <span data-testid="drift-location">{`${location.pathname}${location.search}`}</span>
      <button type="button" onClick={() => void navigate(-1)}>
        history back
      </button>
    </>
  );
}

export function renderDriftPage(
  url: string,
  client: EshuApiClient | undefined,
  demoDefaults?: CloudDriftDemoDefaults,
): void {
  render(
    <MemoryRouter initialEntries={[url]}>
      <CloudDriftPage client={client} demoDefaults={demoDefaults} />
      <LocationProbe />
    </MemoryRouter>,
  );
}

export function envelope(data: unknown, capability = "cloud_runtime_drift.readback.list") {
  return {
    data,
    error: null,
    truth: {
      capability,
      freshness: { state: "fresh" },
      level: "exact",
      profile: "production",
    },
  };
}

/** A client whose every runtime surface answers an empty, non-truncated page. */
export function emptyRuntimeClient(): EshuApiClient & {
  readonly post: ReturnType<typeof vi.fn>;
  readonly get: ReturnType<typeof vi.fn>;
} {
  return {
    get: vi.fn(async () => envelope({ packet_id: "packet:empty" })),
    post: vi.fn(async () =>
      envelope({ drift_findings: [], findings: [], candidates: [], total_findings_count: 0 }),
    ),
  } as unknown as EshuApiClient & {
    readonly post: ReturnType<typeof vi.fn>;
    readonly get: ReturnType<typeof vi.fn>;
  };
}
