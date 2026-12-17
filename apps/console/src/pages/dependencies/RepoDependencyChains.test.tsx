import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import RepoDependencyChains, {
  appendUniqueChains,
  chainEmptyMessage,
  chainKey,
} from "./RepoDependencyChains";
import type { EshuApiClient } from "../../api/client";
import type { DependencyChain } from "../../api/eshuDependencyChains";
import { readyRepositoryCatalog } from "../../repositoryCatalogLifecycle";

const truth = {
  profile: "production",
  level: "exact",
  capability: "package_registry.dependency_chains.list",
  basis: "semantic_facts",
  freshness: { state: "fresh" },
};

function chain(id: string, name: string, publishers: unknown[], ambiguous = false) {
  return {
    consumer_repository_id: "repo-consumer",
    package_id: `pkg:npm://registry.example/${name}`,
    package_name: name,
    ecosystem: "npm",
    dependency_range: "^1.0.0",
    consumption_correlation_id: id,
    consumption_provenance_only: false,
    consumption_canonical_writes: 1,
    ambiguous,
    publishers,
  };
}

function envelope(chains: unknown[], after?: string) {
  return {
    data: {
      chains,
      repository_id: "repo-consumer",
      truncated: Boolean(after),
      next_cursor: after ? { after_correlation_id: after } : undefined,
    },
    error: null,
    truth,
  };
}

function renderPanel(client: EshuApiClient | undefined, repository = "repo-consumer") {
  const onRepositoryChange = vi.fn();
  render(
    <MemoryRouter>
      <RepoDependencyChains
        client={client}
        repository={repository}
        onRepositoryChange={onRepositoryChange}
      />
    </MemoryRouter>,
  );
  return onRepositoryChange;
}

function deferredClient(): {
  client: EshuApiClient;
  calls: { path: string; resolve: (v: unknown) => void }[];
} {
  const calls: { path: string; resolve: (v: unknown) => void }[] = [];
  const client = {
    get: (path: string) => new Promise((resolve) => calls.push({ path, resolve })),
  } as unknown as EshuApiClient;
  return { client, calls };
}

describe("RepoDependencyChains", () => {
  it("links a publisher with a repository id and keeps the inferred and ambiguous labels", async () => {
    const client = {
      get: async () =>
        envelope([
          chain(
            "consume-1",
            "@sample/team-api",
            [
              { correlation_id: "p1", repository_id: "repo:pub a", repository_name: "team-api" },
              { correlation_id: "p2", repository_name: "team-api-fork" },
            ],
            true,
          ),
        ]),
    } as unknown as EshuApiClient;
    renderPanel(client);

    const link = await screen.findByRole("link", { name: "team-api" });
    expect(link).toHaveAttribute("href", "/repositories/repo%3Apub%20a/source");
    // A publisher without a repository id is named but never linked.
    expect(screen.getByText("team-api-fork")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "team-api-fork" })).not.toBeInTheDocument();
    expect(screen.getAllByTitle("Truth: inferred")).toHaveLength(2);
    expect(screen.getAllByText("ambiguous")).toHaveLength(2);
    expect(screen.getByText("@sample/team-api")).toBeInTheDocument();
  });

  it("renders the honest no-publisher row", async () => {
    const client = {
      get: async () => envelope([chain("consume-1", "orphan-lib", [])]),
    } as unknown as EshuApiClient;
    renderPanel(client);
    expect(await screen.findByText("no publisher correlation")).toBeInTheDocument();
  });

  it("pages with after_correlation_id, disables Load more in flight, and deduplicates", async () => {
    const { client, calls } = deferredClient();
    renderPanel(client);
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].path).not.toContain("after_correlation_id");
    calls[0].resolve(envelope([chain("consume-1", "alpha", [])], "consume-1"));

    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
    const busy = await screen.findByRole("button", { name: "Loading…" });
    expect(busy).toBeDisabled();
    fireEvent.click(busy);
    expect(calls).toHaveLength(2);
    expect(calls[1].path).toContain("after_correlation_id=consume-1");

    calls[1].resolve(envelope([chain("consume-1", "alpha", []), chain("consume-2", "beta", [])]));
    expect(await screen.findByText("beta")).toBeInTheDocument();
    expect(screen.getAllByText("alpha")).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
  });

  it("drops a load-more response that lands after the panel unmounts", async () => {
    const { client, calls } = deferredClient();
    const { unmount } = render(
      <MemoryRouter>
        <RepoDependencyChains
          client={client}
          repository="repo-consumer"
          onRepositoryChange={vi.fn()}
        />
      </MemoryRouter>,
    );
    await waitFor(() => expect(calls).toHaveLength(1));
    calls[0].resolve(envelope([chain("consume-1", "alpha", [])], "consume-1"));
    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
    unmount();
    calls[1].resolve(envelope([chain("consume-2", "beta", [])]));
    await Promise.resolve();
    expect(screen.queryByText("beta")).not.toBeInTheDocument();
  });

  it("asks for a repository without issuing a request and submits a new one", async () => {
    let calls = 0;
    const client = {
      get: async () => {
        calls += 1;
        return envelope([]);
      },
    } as unknown as EshuApiClient;
    const onRepositoryChange = renderPanel(client, "");

    expect(
      screen.getByText("Enter a repository to load its package-evidenced chains."),
    ).toBeInTheDocument();
    expect(calls).toBe(0);

    fireEvent.change(screen.getByLabelText("Repository"), { target: { value: "  repo-other " } });
    fireEvent.click(screen.getByRole("button", { name: "Load chains" }));
    expect(onRepositoryChange).toHaveBeenCalledWith("repo-other");
  });

  it("does not resubmit the repository already loaded", async () => {
    const client = { get: async () => envelope([]) } as unknown as EshuApiClient;
    const onRepositoryChange = renderPanel(client);
    expect(screen.getByLabelText("Repository")).toHaveValue("repo-consumer");
    fireEvent.click(screen.getByRole("button", { name: "Load chains" }));
    expect(onRepositoryChange).not.toHaveBeenCalled();
    expect(
      await screen.findByText(/No package-evidenced dependency chains for repo-consumer/),
    ).toBeInTheDocument();
  });

  it("shows the error envelope text", async () => {
    const client = {
      get: async () => ({
        data: null,
        error: { code: "repository_not_found", message: "missing" },
        truth: null,
      }),
    } as unknown as EshuApiClient;
    renderPanel(client);
    expect(await screen.findByText(/Failed to load: repository_not_found/)).toBeInTheDocument();
  });

  it("resolves human repository picker selections to canonical IDs and renders Bento posture", () => {
    const src = readFileSync(resolve(__dirname, "RepoDependencyChains.tsx"), "utf8");
    expect(src).toMatch(
      /^import\s+["']\.\.\/\.\.\/components\/studio\/studioPrimitives\.css["'];/m,
    );

    const onRepositoryChange = vi.fn();
    const repositoryCatalog = readyRepositoryCatalog([
      {
        groupKey: "payments",
        groupKind: "product",
        groupReason: "fixture",
        groupSource: "repo_slug_namespace",
        groupTruth: "derived",
        id: "repository:r_checkout",
        isDependency: false,
        name: "checkout-service",
        remoteUrl: "",
        repoSlug: "payments/checkout-service",
      },
    ]);

    render(
      <MemoryRouter>
        <RepoDependencyChains
          client={undefined}
          onRepositoryChange={onRepositoryChange}
          repository=""
          repositoryCatalog={repositoryCatalog}
        />
      </MemoryRouter>,
    );

    expect(screen.getByRole("region", { name: "Dependency chains posture" })).toBeInTheDocument();
    const picker = screen.getByRole("combobox", { name: "Repository" });
    // Type human name without pressing Enter, then click Load chains -> resolves to canonical ID.
    fireEvent.focus(picker);
    fireEvent.change(picker, { target: { value: "checkout-service" } });
    fireEvent.click(screen.getByRole("button", { name: "Load chains" }));
    expect(onRepositoryChange).toHaveBeenCalledWith("repository:r_checkout");
  });
});

describe("RepoDependencyChains helpers", () => {
  const c = (id: string, packageId = ""): DependencyChain => ({
    consumerRepositoryId: "",
    consumerRepositoryName: "",
    packageId,
    packageName: "",
    ecosystem: "",
    dependencyRange: "",
    consumptionCorrelationId: id,
    consumptionProvenanceOnly: false,
    consumptionCanonicalWrites: 0,
    ambiguous: false,
    publishers: [],
  });

  it("keys chains by consumption correlation, then package id", () => {
    expect(chainKey(c("consume-1", "pkg"))).toBe("consume-1");
    expect(chainKey(c("", "pkg"))).toBe("pkg");
  });

  it("appends only unseen chains", () => {
    const prev = [c("a")];
    expect(appendUniqueChains(prev, [c("a")])).toBe(prev);
    expect(appendUniqueChains(prev, [c("b"), c("b")]).map(chainKey)).toEqual(["a", "b"]);
  });

  it("explains each empty state", () => {
    expect(chainEmptyMessage("unavailable", "boom", "r")).toBe("Failed to load: boom");
    expect(chainEmptyMessage("unavailable", "", "r")).toMatch(/unavailable from this source/);
    expect(chainEmptyMessage("idle", "", "")).toMatch(/Enter a repository/);
    expect(chainEmptyMessage("empty", "", "r")).toMatch(
      /No package-evidenced dependency chains for r/,
    );
  });
});
