import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";

import { ImpactPage } from "./ImpactPage";
import type { EshuApiClient } from "../api/client";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";

// Regression coverage for #12722: submitting either form on /impact must keep
// the other form's URL-owned state instead of rebuilding the query string from
// scratch, and a slow packet response must never replace a newer one.

describe("ImpactPage URL state", () => {
  it("keeps deployable-unit packet params when the impact query is submitted", async () => {
    render(
      <MemoryRouter
        initialEntries={[
          "/impact?kind=service&target=checkout-service&scope_id=scope-1&generation_id=gen-1&repository_id=repository%3Acheckout-service",
        ]}
      >
        <ImpactPage client={impactClient()} model={modelFromSnapshot(emptySnapshot("live"))} />
        <LocationProbe />
      </MemoryRouter>,
    );

    const target = await screen.findByLabelText<HTMLInputElement>("Entity target");
    fireEvent.change(target, { target: { value: "payments-api" } });
    fireEvent.click(screen.getByRole("button", { name: "Review impact" }));

    await waitFor(() => expect(searchParam("target")).toBe("payments-api"));
    expect(searchParam("kind")).toBe("service");
    expect(searchParam("scope_id")).toBe("scope-1");
    expect(searchParam("generation_id")).toBe("gen-1");
    expect(searchParam("repository_id")).toBe("repository:checkout-service");
  });

  it("keeps impact query params when the deployable-unit packet form is submitted", async () => {
    render(
      <MemoryRouter
        initialEntries={[
          "/impact?kind=repository&target=checkout-service&repoId=repository%3Acheckout-service&environment=prod&depth=3&limit=10&tab=packet",
        ]}
      >
        <ImpactPage client={impactClient()} model={modelFromSnapshot(emptySnapshot("live"))} />
        <LocationProbe />
      </MemoryRouter>,
    );

    fireEvent.change(await screen.findByLabelText("Packet scope ID"), {
      target: { value: "scope-9" },
    });
    fireEvent.change(screen.getByLabelText("Packet generation ID"), {
      target: { value: "gen-9" },
    });
    fireEvent.change(screen.getByLabelText("Packet repository ID"), {
      target: { value: "repository:payments-api" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load deployable-unit packet" }));

    await waitFor(() => expect(searchParam("scope_id")).toBe("scope-9"));
    expect(searchParam("generation_id")).toBe("gen-9");
    expect(searchParam("repository_id")).toBe("repository:payments-api");
    expect(searchParam("kind")).toBe("repository");
    expect(searchParam("target")).toBe("checkout-service");
    expect(searchParam("repoId")).toBe("repository:checkout-service");
    expect(searchParam("environment")).toBe("prod");
    expect(searchParam("depth")).toBe("3");
    expect(searchParam("limit")).toBe("10");
    expect(searchParam("tab")).toBe("packet");
  });

  it("never lets a slow packet response replace a newer packet request", async () => {
    const pending = new Map<string, Deferred<unknown>>();
    const client = {
      ...impactClient(),
      get: (path: string) => {
        const scope = new URL(path, "http://test.local").searchParams.get("scope_id") ?? "";
        let entry = pending.get(scope);
        if (entry === undefined) {
          entry = deferred<unknown>();
          pending.set(scope, entry);
        }
        return entry.promise;
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/impact?scope_id=scope-a&generation_id=gen-1"]}>
        <ImpactPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    const scopeInput = await screen.findByLabelText("Packet scope ID");
    const packetForm = scopeInput.closest("form") as HTMLFormElement;
    fireEvent.submit(packetForm);
    await waitFor(() => expect(pending.has("scope-a")).toBe(true));

    // Submit through the form, not the button: a busy-disabled button is not
    // a guard, because any newer request (URL change, resubmit) still races.
    fireEvent.change(scopeInput, { target: { value: "scope-b" } });
    fireEvent.submit(packetForm);
    await waitFor(() => expect(pending.has("scope-b")).toBe(true));

    pending.get("scope-b")?.resolve(packetEnvelope("packet:b"));
    expect(await screen.findByText("packet:b")).toBeInTheDocument();
    pending.get("scope-a")?.resolve(packetEnvelope("packet:a"));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(screen.getByText("packet:b")).toBeInTheDocument();
    expect(screen.queryByText("packet:a")).not.toBeInTheDocument();
  });

  it("retries the impact review when Review impact is submitted with unchanged inputs", async () => {
    let calls = 0;
    const client = {
      post: async (path: string) => {
        if (!path.includes("/impact/change-surface/investigate")) {
          return { data: null, error: { code: "not_found", message: "missing" }, truth: null };
        }
        calls += 1;
        if (calls === 1) {
          return {
            data: null,
            error: { code: "backend_unavailable", message: "transient 503" },
            truth: null,
          };
        }
        return {
          data: {
            coverage: { query_shape: "service" },
            direct_impact: [],
            impact: { direct_count: 0, total_count: 0, transitive_count: 0 },
            resolution: {
              selected: {
                id: "service:checkout-service",
                labels: ["Service"],
                name: "checkout-service",
              },
              status: "resolved",
              target_type: "service",
            },
            scope: { target: "checkout-service" },
            transitive_impact: [],
            truncated: false,
          },
          error: null,
          truth: {
            basis: "authoritative_graph",
            capability: "platform_impact.change_surface",
            freshness: { state: "fresh" },
            level: "exact",
            profile: "local_authoritative",
          },
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/impact?kind=service&target=checkout-service"]}>
        <ImpactPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(await screen.findByText(/transient 503/)).toBeInTheDocument();
    expect(calls).toBe(1);

    fireEvent.click(screen.getByRole("button", { name: "Review impact" }));

    await waitFor(() => expect(calls).toBe(2));
    await waitFor(() => expect(screen.queryByText(/transient 503/)).not.toBeInTheDocument());
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="location-search">{location.search}</output>;
}

function searchParam(key: string): string | null {
  const search = screen.getByTestId("location-search").textContent ?? "";
  return new URLSearchParams(search).get(key);
}

function impactClient(): EshuApiClient {
  return {
    post: async (path: string) => ({
      data: null,
      error: { code: "not_found", message: `no fixture for ${path}` },
      truth: null,
    }),
  } as unknown as EshuApiClient;
}

function packetEnvelope(packetId: string): Record<string, unknown> {
  return {
    data: {
      answer: { summary: `Packet ${packetId}`, supported: true, truth_class: "exact" },
      bounds: { max_source_facts: 50, truncated: false },
      identity: { family: "deployable_unit" },
      packet_id: packetId,
      schema: "investigation_evidence_packet.v2",
    },
    error: null,
    truth: {
      basis: "semantic_facts",
      capability: "deployable_unit.packet",
      freshness: { state: "fresh" },
      level: "exact",
      profile: "local_authoritative",
    },
  };
}

interface Deferred<T> {
  readonly promise: Promise<T>;
  readonly resolve: (value: T) => void;
}

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((resolvePromise) => {
    resolve = resolvePromise;
  });
  return { promise, resolve };
}
