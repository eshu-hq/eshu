import { fireEvent, render, screen, waitFor } from "@testing-library/react";

import PackageDependencyBrowser, {
  appendUniqueRows,
  dependencyEmptyMessage,
} from "./PackageDependencyBrowser";
import type { EshuApiClient } from "../../api/client";
import type { DependencyRow } from "../../api/eshuConsoleLive";

const truth = {
  profile: "production",
  level: "exact",
  capability: "dependencies.list",
  basis: "authoritative_graph",
  freshness: { state: "fresh" },
};

function record(edge: string, related: string, anchor = "@sample/core") {
  return {
    direction: "forward",
    anchor_package: anchor,
    anchor_package_id: `npm://r/${anchor}`,
    declaring_version: "1.0.0",
    related_package: related,
    related_package_id: `npm://r/${related}`,
    related_ecosystem: "npm",
    dependency_range: "^1.0.0",
    dependency_type: "runtime",
    optional: false,
    edge_id: edge,
  };
}

function page(records: unknown[], cursor?: { after_name: string; after_edge: string }) {
  return {
    data: {
      dependencies: records,
      direction: "forward",
      truncated: Boolean(cursor),
      next_cursor: cursor,
    },
    error: null,
    truth,
  };
}

interface Deferred {
  readonly path: string;
  resolve: (value: unknown) => void;
}

// deferredClient records every request and lets the test resolve each one in
// any order, which is how stale-response races are reproduced.
function deferredClient(): { client: EshuApiClient; calls: Deferred[] } {
  const calls: Deferred[] = [];
  const client = {
    get: (path: string) =>
      new Promise((resolve) => {
        calls.push({ path, resolve });
      }),
  } as unknown as EshuApiClient;
  return { client, calls };
}

describe("PackageDependencyBrowser", () => {
  it("renders forward rows with the truth chip", async () => {
    const client = {
      get: async () => page([record("edge-1", "left-pad")]),
    } as unknown as EshuApiClient;
    render(<PackageDependencyBrowser client={client} />);

    expect(await screen.findByRole("button", { name: "left-pad" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Forward dependencies" })).toBeInTheDocument();
    expect(screen.getByTitle("Truth: exact")).toBeInTheDocument();
  });

  it("drops a stale forward response that lands after switching to a reverse lookup", async () => {
    const { client, calls } = deferredClient();
    render(<PackageDependencyBrowser client={client} />);
    await waitFor(() => expect(calls).toHaveLength(1));

    fireEvent.change(screen.getByLabelText("Package name"), { target: { value: "left-pad" } });
    fireEvent.click(screen.getByRole("button", { name: "Dependents of" }));
    fireEvent.click(screen.getByRole("button", { name: "Look up" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1].path).toContain("direction=reverse");
    expect(calls[1].path).toContain("package=left-pad");

    calls[1].resolve(page([record("edge-r", "consumer-app", "left-pad")]));
    expect(await screen.findByRole("button", { name: "consumer-app" })).toBeInTheDocument();
    // The older forward response resolves last and must not overwrite.
    calls[0].resolve(page([record("edge-stale", "stale-package")]));
    await waitFor(() => expect(screen.getByRole("heading", { name: "Reverse dependents" })));
    expect(screen.queryByText("stale-package")).not.toBeInTheDocument();
  });

  it("disables Load more while fetching and deduplicates appended edges", async () => {
    const { client, calls } = deferredClient();
    render(<PackageDependencyBrowser client={client} />);
    await waitFor(() => expect(calls).toHaveLength(1));
    calls[0].resolve(
      page([record("edge-1", "alpha")], { after_name: "alpha", after_edge: "edge-1" }),
    );

    const more = await screen.findByRole("button", { name: "Load more" });
    fireEvent.click(more);
    const busy = await screen.findByRole("button", { name: "Loading…" });
    expect(busy).toBeDisabled();
    fireEvent.click(busy);
    expect(calls).toHaveLength(2);
    expect(calls[1].path).toContain("after_name=alpha");
    expect(calls[1].path).toContain("after_edge=edge-1");

    // The next page repeats edge-1 at the boundary; it must render once.
    calls[1].resolve(page([record("edge-1", "alpha"), record("edge-2", "beta")]));
    expect(await screen.findByRole("button", { name: "beta" })).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "alpha" })).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
  });

  it("keeps loaded rows and reports a failed Load more", async () => {
    const { client, calls } = deferredClient();
    render(<PackageDependencyBrowser client={client} />);
    await waitFor(() => expect(calls).toHaveLength(1));
    calls[0].resolve(
      page([record("edge-1", "alpha")], { after_name: "alpha", after_edge: "edge-1" }),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
    calls[1].resolve({
      data: null,
      error: { code: "backend_timeout", message: "slow" },
      truth: null,
    });

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load more");
    expect(screen.getByRole("button", { name: "alpha" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Load more" })).toBeEnabled();
  });

  it("pivots to a package lookup when a package name is clicked", async () => {
    const paths: string[] = [];
    const client = {
      get: async (path: string) => {
        paths.push(path);
        return path.includes("package=left-pad")
          ? page([record("edge-2", "tiny-dep", "left-pad")])
          : page([record("edge-1", "left-pad")]);
      },
    } as unknown as EshuApiClient;
    render(<PackageDependencyBrowser client={client} />);

    fireEvent.click(await screen.findByRole("button", { name: "left-pad" }));
    expect(await screen.findByRole("button", { name: "tiny-dep" })).toBeInTheDocument();
    expect(screen.getByLabelText("Package name")).toHaveValue("left-pad");
    expect(screen.getByLabelText("Ecosystem")).toHaveValue("npm");
    expect(paths.at(-1)).toContain("package=left-pad");
    expect(paths.at(-1)).toContain("ecosystem=npm");
  });

  it("requires a package anchor before issuing a reverse lookup", async () => {
    let calls = 0;
    const client = {
      get: async () => {
        calls += 1;
        return page([record("edge-1", "left-pad")]);
      },
    } as unknown as EshuApiClient;
    render(<PackageDependencyBrowser client={client} />);
    await screen.findByRole("button", { name: "left-pad" });
    const before = calls;

    fireEvent.click(screen.getByRole("button", { name: "Dependents of" }));
    expect(
      await screen.findByText("Enter a package name to find its dependents."),
    ).toBeInTheDocument();
    expect(calls).toBe(before);
  });

  it("shows the failure text when the first page errors", async () => {
    const client = {
      get: async () => ({
        data: null,
        error: { code: "unsupported_runtime_profile", message: "unavailable" },
        truth: null,
      }),
    } as unknown as EshuApiClient;
    render(<PackageDependencyBrowser client={client} />);
    expect(
      await screen.findByText(/Failed to load: unsupported_runtime_profile/),
    ).toBeInTheDocument();
  });

  it("renders the unavailable empty state without a client", () => {
    render(<PackageDependencyBrowser />);
    expect(screen.getAllByText("unavailable").length).toBeGreaterThan(0);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });
});

describe("PackageDependencyBrowser helpers", () => {
  const row = (edgeId: string): DependencyRow => ({
    direction: "forward",
    anchorPackage: "a",
    anchorPackageId: "",
    declaringVersion: "",
    relatedPackage: edgeId,
    relatedPackageId: "",
    ecosystem: "",
    range: "",
    dependencyType: "",
    optional: false,
    edgeId,
  });

  it("appends only unseen edges and keeps the previous array when nothing is new", () => {
    const prev = [row("e1")];
    expect(appendUniqueRows(prev, [row("e1")])).toBe(prev);
    expect(appendUniqueRows(prev, [row("e2"), row("e2")]).map((r) => r.edgeId)).toEqual([
      "e1",
      "e2",
    ]);
  });

  it("explains each empty view", () => {
    expect(dependencyEmptyMessage("reverse", "")).toMatch(/Enter a package name/);
    expect(dependencyEmptyMessage("reverse", "x")).toMatch(/No packages depend on x/);
    expect(dependencyEmptyMessage("forward", "")).toMatch(/package registry collector/);
    expect(dependencyEmptyMessage("forward", "x")).toMatch(/x has no recorded dependencies/);
  });
});
