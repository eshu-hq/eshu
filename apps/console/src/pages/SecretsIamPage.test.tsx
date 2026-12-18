import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import { SecretsIamPage } from "./SecretsIamPage";
import type { EshuApiClient } from "../api/client";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";

describe("SecretsIamPage", () => {
  it("lazy-loads only posture-summary on Overview with S3 grants and truth bar", async () => {
    const calls: string[] = [];
    const client = {
      get: async (path: string) => {
        calls.push(path);
        return {
          data: summaryPayload(true),
          error: null,
          truth: truthEnvelope("secrets_iam.posture_summary.read", "hybrid"),
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod&state=partial&limit=25"]}>
        <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("heading", { name: "Secrets/IAM posture" })).toBeInTheDocument();
    expect(await screen.findByTestId("secrets-iam-grant-posture")).toBeInTheDocument();
    expect(calls).toEqual(["/api/v0/secrets-iam/posture-summary?scope_id=scope-prod"]);
    expect(screen.getByText("read model")).toBeInTheDocument();
    expect(screen.getByText("Graph projection gated")).toBeInTheDocument();
    expect(screen.getByText("secrets_iam.posture_summary.read")).toBeInTheDocument();
    expect(screen.getByText("4 S3 grants (1 public)")).toBeInTheDocument();
    expect(screen.getAllByRole("tab")).toHaveLength(5);
  });

  it("does not call the API until a scope is provided and offers demo quick-fill in demo mode", async () => {
    const calls: string[] = [];
    const client = {
      get: vi.fn(async (path: string) => {
        calls.push(path);
        return {
          data: summaryPayload(false),
          error: null,
          truth: truthEnvelope("secrets_iam.posture_summary.read"),
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/secrets-iam"]}>
        <SecretsIamPage
          client={client}
          model={{ ...modelFromSnapshot(emptySnapshot("live")), source: "demo" }}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("heading", { name: "Secrets/IAM posture" })).toBeInTheDocument();
    expect(client.get).not.toHaveBeenCalled();
    expect(
      screen.getByText("Add scope_id to load reducer-owned secrets/IAM posture."),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Load demo scope (scope-prod)" }));
    await waitFor(() =>
      expect(calls).toEqual(["/api/v0/secrets-iam/posture-summary?scope_id=scope-prod"]),
    );
    expect(
      await screen.findByText(/S3 external-principal grant posture is omitted/i),
    ).toBeInTheDocument();
  });

  it("submits bounded filters into a deep-linkable URL and retries on unchanged submit", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: summaryPayload(false),
        error: null,
        truth: truthEnvelope("secrets_iam.posture_summary.read"),
      })),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/secrets-iam"]}>
        <Routes>
          <Route
            element={
              <>
                <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
                <LocationProbe />
              </>
            }
            path="/secrets-iam"
          />
        </Routes>
      </MemoryRouter>,
    );

    await screen.findByRole("heading", { name: "Secrets/IAM posture" });
    fireEvent.change(screen.getByLabelText("Scope id"), { target: { value: "scope-prod" } });
    fireEvent.change(screen.getByLabelText("State"), { target: { value: "permission_hidden" } });
    fireEvent.change(screen.getByLabelText("Limit"), { target: { value: "50" } });
    fireEvent.click(screen.getByRole("button", { name: "Load posture" }));

    expect(await screen.findByTestId("secrets-iam-location")).toHaveTextContent(
      "/secrets-iam?scope_id=scope-prod&state=permission_hidden&limit=50",
    );
    await waitFor(() => expect(client.get).toHaveBeenCalledTimes(1));

    // Unchanged submit still forces a fresh reload via reloadNonce
    fireEvent.click(screen.getByRole("button", { name: "Load posture" }));
    await waitFor(() => expect(client.get).toHaveBeenCalledTimes(2));
  });

  it("surfaces summary errors explicitly with Retry summary and renders unavailable tab errors", async () => {
    let summaryCalls = 0;
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/posture-summary")) {
          summaryCalls += 1;
          if (summaryCalls === 1) {
            return {
              data: null,
              error: { code: "service_unavailable", message: "summary store offline" },
              truth: null,
            };
          }
          return {
            data: summaryPayload(false),
            error: null,
            truth: truthEnvelope("secrets_iam.posture_summary.read"),
          };
        }
        return {
          data: null,
          error: {
            code: "unsupported_capability",
            message: "identity trust chains require local-authoritative profile",
          },
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod&tab=chains"]}>
        <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(
      await screen.findByText("service_unavailable: summary store offline"),
    ).toBeInTheDocument();
    expect(
      await screen.findByText(
        "unsupported_capability: identity trust chains require local-authoritative profile",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("No secrets/IAM posture data loaded.")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry summary" }));
    await waitFor(() =>
      expect(
        screen.queryByText("service_unavailable: summary store offline"),
      ).not.toBeInTheDocument(),
    );
  });

  it("supports roving keyboard navigation across all 5 tabs", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/posture-summary")) {
          return {
            data: summaryPayload(false),
            error: null,
            truth: truthEnvelope("secrets_iam.posture_summary.read"),
          };
        }
        return {
          data: {
            count: 0,
            limit: 25,
            truncated: false,
            identity_trust_chains: [],
            secret_access_paths: [],
            privilege_posture_observations: [],
            posture_gaps: [],
          },
          error: null,
          truth: truthEnvelope("secrets_iam.test.list"),
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod"]}>
        <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    const overviewTab = await screen.findByRole("tab", { name: "Overview", selected: true });
    expect(overviewTab).toBeInTheDocument();

    fireEvent.keyDown(overviewTab, { key: "ArrowRight" });
    const chainsTab = await screen.findByRole("tab", { name: "Trust chains", selected: true });
    expect(chainsTab).toBeInTheDocument();

    fireEvent.keyDown(chainsTab, { key: "End" });
    const gapsTab = await screen.findByRole("tab", { name: "Posture gaps", selected: true });
    expect(gapsTab).toBeInTheDocument();

    fireEvent.keyDown(gapsTab, { key: "Home" });
    expect(
      await screen.findByRole("tab", { name: "Overview", selected: true }),
    ).toBeInTheDocument();
  });

  it("renders unknown summary buckets as non-clickable rows and clears drill-down filters on scope change", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/posture-summary")) {
          return {
            data: {
              ...summaryPayload(false),
              summary: {
                ...(summaryPayload(false).summary as Record<string, unknown>),
                privilege_observations_by_risk_type: [
                  { bucket: "broad_role", count: 2 },
                  { bucket: "unknown", count: 1 },
                ],
              },
            },
            error: null,
            truth: truthEnvelope("secrets_iam.posture_summary.read"),
          };
        }
        return {
          data: { count: 0, limit: 25, truncated: false, identity_trust_chains: [] },
          error: null,
          truth: truthEnvelope("secrets_iam.identity_trust_chains.list"),
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod&chain_id=chain:001"]}>
        <Routes>
          <Route
            element={
              <>
                <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
                <LocationProbe />
              </>
            }
            path="/secrets-iam"
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("unknown")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /unknown/i })).not.toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Scope id"), { target: { value: "scope-staging" } });
    fireEvent.click(screen.getByRole("button", { name: "Load posture" }));

    expect(await screen.findByTestId("secrets-iam-location")).toHaveTextContent(
      "/secrets-iam?scope_id=scope-staging",
    );
  });

  it("renders Studio header and clickable Bento posture tiles that switch to their workbench tabs", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/posture-summary")) {
          return {
            data: summaryPayload(true),
            error: null,
            truth: truthEnvelope("secrets_iam.posture_summary.read"),
          };
        }
        return {
          data: { count: 0, limit: 25, truncated: false, posture_gaps: [] },
          error: null,
          truth: truthEnvelope("secrets_iam.posture_gaps.list"),
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod"]}>
        <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Security · Secrets & IAM")).toBeInTheDocument();
    const strip = screen.getByRole("region", { name: "Secrets and IAM posture summary" });
    expect(strip).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Posture gaps/i }));
    expect(
      await screen.findByRole("tab", { name: "Posture gaps", selected: true }),
    ).toBeInTheDocument();
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="secrets-iam-location">{location.pathname + location.search}</output>;
}

function truthEnvelope(capability: string, basis = "semantic_facts") {
  return {
    basis,
    capability,
    freshness: { state: "fresh" },
    level: "exact",
    profile: "local_authoritative",
  };
}

function summaryPayload(withGrants: boolean): Record<string, unknown> {
  return {
    scope_id: "scope-prod",
    summary: {
      identity_trust_chains_by_state: [
        { bucket: "exact", count: 3 },
        { bucket: "partial", count: 1 },
      ],
      posture_gaps_by_gap_type: [{ bucket: "missing_evidence", count: 2 }],
      privilege_observations_by_risk_type: [{ bucket: "broad_role", count: 2 }],
      privilege_observations_by_severity: [{ bucket: "high", count: 1 }],
      secret_access_paths_by_state: [{ bucket: "exact", count: 2 }],
      ...(withGrants
        ? {
            s3_external_principal_grant_posture: {
              total_grants: 4,
              public_grants: 1,
              cross_account_grants: 2,
              service_principal_grants: 1,
              grants_by_outcome: [{ bucket: "allow_public", count: 1 }],
              grants_by_resolution_mode: [{ bucket: "exact_bucket_policy", count: 4 }],
            },
          }
        : {}),
    },
  };
}
