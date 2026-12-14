import { render, waitFor } from "@testing-library/react";
import { StrictMode } from "react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { ChangedSincePage } from "./ChangedSincePage";
import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";

const repository: RepoListItem = {
  groupKey: "",
  groupKind: "",
  groupReason: "",
  groupSource: "",
  groupTruth: "",
  id: "acme/app",
  isDependency: false,
  name: "app",
  remoteUrl: "",
  repoSlug: "acme/app",
};

function pendingDiscoveryClient(requestSignals: AbortSignal[]): EshuApiClient {
  return {
    get: vi.fn(
      (_path: string, options?: { readonly signal?: AbortSignal }) =>
        new Promise<never>((_resolve, reject) => {
          const signal = options?.signal;
          if (!signal) throw new Error("lifecycle discovery requires an abort signal");
          requestSignals.push(signal);
          signal.addEventListener(
            "abort",
            () =>
              reject(
                signal.reason instanceof Error
                  ? signal.reason
                  : new DOMException("lifecycle discovery aborted", "AbortError"),
              ),
            { once: true },
          );
        }),
    ),
  } as unknown as EshuApiClient;
}

describe("ChangedSincePage lifecycle discovery ownership", () => {
  it("aborts abandoned StrictMode mount discovery and cancels synchronously on unmount without timers", async () => {
    const requestSignals: AbortSignal[] = [];
    const view = render(
      <StrictMode>
        <MemoryRouter initialEntries={["/changed-since"]}>
          <ChangedSincePage
            client={pendingDiscoveryClient(requestSignals)}
            repositories={[repository]}
          />
        </MemoryRouter>
      </StrictMode>,
    );

    await waitFor(() => expect(requestSignals.length).toBeGreaterThanOrEqual(2));
    // First StrictMode probe was aborted cleanly on simulated unmount; surviving probe is active.
    expect(requestSignals[0]?.aborted).toBe(true);
    const activeSignal = requestSignals[requestSignals.length - 1];
    expect(activeSignal?.aborted).toBe(false);

    view.unmount();
    expect(activeSignal?.aborted).toBe(true);
  });

  it("aborts stale lifecycle discovery when the repository scope changes", async () => {
    const requestSignals: AbortSignal[] = [];
    const client = pendingDiscoveryClient(requestSignals);
    const view = render(
      <MemoryRouter initialEntries={["/changed-since"]}>
        <ChangedSincePage client={client} repositories={[repository]} />
      </MemoryRouter>,
    );

    await waitFor(() => expect(requestSignals).toHaveLength(1));
    view.rerender(
      <MemoryRouter initialEntries={["/changed-since"]}>
        <ChangedSincePage
          client={client}
          repositories={[{ ...repository, id: "acme/other", repoSlug: "acme/other" }]}
        />
      </MemoryRouter>,
    );

    await waitFor(() => expect(requestSignals).toHaveLength(2));
    expect(requestSignals[0]?.aborted).toBe(true);
    expect(requestSignals[1]?.aborted).toBe(false);
  });

  it("caps StrictMode discovery at five concurrent and 25 repository probes (5 aborted replay + 25 surviving)", async () => {
    const repositories: readonly RepoListItem[] = Array.from({ length: 30 }, (_, index) => ({
      ...repository,
      id: `acme/repository-${index}`,
      repoSlug: `acme/repository-${index}`,
    }));
    let active = 0;
    let maximumActive = 0;
    let aborted = 0;
    let completed = 0;
    let total = 0;
    const probedRepositories = new Set<string>();
    const get = vi.fn(
      (path: string, options?: { readonly signal?: AbortSignal }) =>
        new Promise((resolve, reject) => {
          const signal = options?.signal;
          const repoParam = new URL(path, "http://localhost").searchParams.get("repository");
          if (repoParam) probedRepositories.add(repoParam);
          if (signal?.aborted) {
            aborted += 1;
            reject(new DOMException("aborted", "AbortError"));
            return;
          }
          active += 1;
          total += 1;
          maximumActive = Math.max(maximumActive, active);
          const onAbort = () => {
            active -= 1;
            aborted += 1;
            reject(new DOMException("aborted", "AbortError"));
          };
          signal?.addEventListener("abort", onAbort, { once: true });
          queueMicrotask(() => {
            if (signal?.aborted) return;
            signal?.removeEventListener("abort", onAbort);
            active -= 1;
            completed += 1;
            resolve({
              data: { count: 0, generations: [], limit: 3, truncated: false },
              error: null,
              truth: {
                basis: "semantic_facts",
                capability: "freshness.generation_lifecycle",
                freshness: { state: "fresh" },
                level: "exact",
                profile: "production",
              },
            });
          });
        }),
    );

    render(
      <StrictMode>
        <MemoryRouter initialEntries={["/changed-since"]}>
          <ChangedSincePage
            client={{ get } as unknown as EshuApiClient}
            repositories={repositories}
          />
        </MemoryRouter>
      </StrictMode>,
    );

    await waitFor(() => expect(completed).toBe(25));
    expect(maximumActive).toBeLessThanOrEqual(5);
    expect(active).toBe(0);
    // StrictMode's simulated unmount aborts only the initial 5-probe batch; the
    // surviving mount runs the exact 25-repository cap without touching repos 25..29.
    expect(aborted).toBe(5);
    expect(completed).toBe(25);
    expect(total).toBe(30);
    expect(probedRepositories.size).toBe(25);
    expect(probedRepositories.has("acme/repository-25")).toBe(false);
  });
});
