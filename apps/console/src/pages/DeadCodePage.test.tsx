import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { StrictMode, type ReactElement } from "react";
import { MemoryRouter, useLocation } from "react-router";
import { vi } from "vitest";

import { DeadCodePage } from "./DeadCodePage";
import type { EshuApiClient } from "../api/client";
import { demoModel } from "../console/demoModel";
import type { ConsoleModel } from "../console/types";
import { readyRepositoryCatalog } from "../repositoryCatalogLifecycle";

function envelope(
  results: readonly Record<string, unknown>[],
  truncation: {
    readonly candidateScanTruncated?: boolean;
    readonly displayTruncated?: boolean;
  } = {},
) {
  return {
    data: {
      analysis: {
        dead_code_language_maturity: { go: "derived", typescript: "experimental" },
      },
      candidate_scan_truncated: truncation.candidateScanTruncated === true,
      display_truncated: truncation.displayTruncated === true,
      limit: 25,
      results,
      truncated: truncation.candidateScanTruncated === true || truncation.displayTruncated === true,
    },
    error: null,
    truth: {
      capability: "code_quality.dead_code",
      freshness: { state: "fresh" },
      level: "derived",
      profile: "production",
    },
  };
}

describe("DeadCodePage", () => {
  it("renders the dedicated dead-code workbench from finding rows", async () => {
    renderDeadCode(<DeadCodePage model={demoModel} />);

    expect(screen.getByRole("heading", { name: "Dead code" })).toBeInTheDocument();
    expect(screen.getByText("Services · Dead Code")).toBeInTheDocument();
    expect(screen.queryByText(/POST \/api\/v0\/code\/dead-code/)).not.toBeInTheDocument();
    expect(screen.getByText(/Select a location to open the source file/)).toBeInTheDocument();
    expect(screen.getByLabelText("Dead-code workbench")).toBeInTheDocument();
    expect(screen.getByText(/Grouped by repository/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /All kinds/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Any" })).toBeInTheDocument();
    expect(await screen.findByText("Unreferenced symbol legacyDiscount")).toBeInTheDocument();
    expect(screen.queryByText("CVE-2024-0001 reachable in prod image")).not.toBeInTheDocument();
  });

  it("filters candidates by analyzer classification", async () => {
    const model: ConsoleModel = {
      ...demoModel,
      findings: [
        ...demoModel.findings.map((finding) =>
          finding.id === "d2" ? { ...finding, detail: "src/discounts.ts · unused" } : finding,
        ),
        {
          id: "d3",
          type: "Dead code",
          entity: "payments-service",
          title: "Unreferenced symbol oldWebhook",
          detail: "src/webhooks.ts · ambiguous",
          truth: "derived",
        },
      ],
    };
    renderDeadCode(<DeadCodePage model={model} />);

    await screen.findByText("Unreferenced symbol legacyDiscount");
    fireEvent.click(screen.getByRole("button", { name: /unused/ }));

    expect(screen.getByText("Unreferenced symbol legacyDiscount")).toBeInTheDocument();
    expect(screen.queryByText("Unreferenced symbol oldWebhook")).not.toBeInTheDocument();
  });

  it("renders an honest empty state when no dead-code candidates exist", () => {
    const empty: ConsoleModel = {
      ...demoModel,
      findings: demoModel.findings.filter((finding) => finding.type !== "Dead code"),
    };

    renderDeadCode(<DeadCodePage model={empty} />);

    expect(screen.getByText("No dead-code candidates from this source.")).toBeInTheDocument();
  });

  it("does not present bootstrap rows as the current live response while loading", () => {
    const post = vi.fn(() => new Promise<never>(() => undefined));
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(<DeadCodePage client={client} model={{ ...demoModel, source: "live" }} />);

    expect(screen.queryByText("Unreferenced symbol legacyDiscount")).not.toBeInTheDocument();
    expect(screen.getByText("Loading dead-code candidates...")).toBeInTheDocument();
    expect(screen.getByText("Candidates shown").closest(".stat-tile")).toHaveTextContent("0");
  });

  it("keeps demo fixtures without issuing a live dead-code request", async () => {
    const post = vi.fn(async () => {
      throw new Error("demo route has no dead-code API fixture");
    });
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(<DeadCodePage client={client} model={demoModel} />);

    expect(await screen.findByText("Unreferenced symbol legacyDiscount")).toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();
    expect(screen.queryByLabelText("Repository selector")).not.toBeInTheDocument();
  });

  it("loads the dedicated live dead-code scan with filters", async () => {
    const get = vi.fn();
    const post = vi.fn(async (_path: string, body: Record<string, unknown>) =>
      envelope(
        [
          {
            classification: "unused",
            entity_id: body.candidate_kind === "Trait" ? "trait:t1" : "function:f1",
            file_path: "server/routes.ts",
            labels: [body.candidate_kind === "Trait" ? "Trait" : "Function"],
            language: "typescript",
            name: body.candidate_kind === "Trait" ? "UnusedTrait" : "unusedRoute",
            repo_id: "repository:r1",
            start_line: 10,
          },
        ],
        { candidateScanTruncated: true },
      ),
    );
    const client = { get, post } as unknown as EshuApiClient;

    renderDeadCode(
      <DeadCodePage
        client={client}
        model={{ ...demoModel, findings: [], source: "live" }}
        repositoryCatalog={readyRepositoryCatalog([
          {
            groupKey: "",
            groupKind: "",
            groupReason: "",
            groupSource: "",
            groupTruth: "",
            id: "repository:r1",
            isDependency: false,
            name: "svc-platform",
            remoteUrl: "",
            repoSlug: "acme/svc-platform",
          },
        ])}
      />,
    );

    await waitFor(() =>
      expect(screen.getByText("Unreferenced symbol unusedRoute")).toBeInTheDocument(),
    );
    expect(screen.getByText("svc-platform")).toBeInTheDocument();
    expect(screen.queryByText("repository:r1")).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Find dead-code candidate"), {
      target: { value: "svc-platform" },
    });
    expect(screen.getByText("Unreferenced symbol unusedRoute")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Find dead-code candidate"), {
      target: { value: "" },
    });
    expect(get).not.toHaveBeenCalled();
    expect(screen.getByText("Repositories represented")).toBeInTheDocument();
    expect(screen.queryByText("Repos affected")).not.toBeInTheDocument();
    expect(
      screen.getByText(/candidate scan window incomplete/i, {
        selector: ".dead-code-scan-status",
      }),
    ).toBeInTheDocument();
    const repoPicker = screen.getByRole("combobox", { name: "Repository selector" });
    expect(repoPicker).toBeInTheDocument();
    fireEvent.focus(repoPicker);
    expect(screen.getByRole("option", { name: /svc-platform/i })).toBeInTheDocument();
    expect(screen.getByLabelText("Language selector")).toHaveAttribute(
      "list",
      "dead-code-language-options",
    );
    expect(document.querySelector('#dead-code-language-options option[value="go"]')).not.toBeNull();
    expect(screen.getByRole("link", { name: "server/routes.ts:10" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar1/source?path=server%2Froutes.ts&lineStart=10",
    );
    expect(screen.getByRole("link", { name: "Open graph" })).toHaveAttribute(
      "href",
      "/code-graph?repo_id=repository%3Ar1&entity_id=function%3Af1",
    );
    expectLastDeadCodePost(post, { limit: 25 });

    fireEvent.change(screen.getByLabelText("Repository selector"), {
      target: { value: "svc-platform" },
    });
    fireEvent.change(screen.getByLabelText("Language selector"), {
      target: { value: "typescript" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() =>
      expectLastDeadCodePost(post, { language: "typescript", limit: 25, repo_id: "repository:r1" }),
    );

    fireEvent.click(screen.getByRole("button", { name: /trait/i }));
    await waitFor(() =>
      expectLastDeadCodePost(post, {
        candidate_kind: "Trait",
        language: "typescript",
        limit: 25,
        repo_id: "repository:r1",
      }),
    );
    expect(await screen.findByText("Unreferenced symbol UnusedTrait")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /trait/i })).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(screen.getByRole("button", { name: "All kinds" }));
    await waitFor(() =>
      expectLastDeadCodePost(post, { language: "typescript", limit: 25, repo_id: "repository:r1" }),
    );
  });

  it("aborts and replays a live scan cleanly during StrictMode effect rehearsal", async () => {
    const signals: AbortSignal[] = [];
    const post = vi.fn(
      async (_path: string, _body: unknown, opts?: { readonly signal?: AbortSignal }) => {
        if (opts?.signal) signals.push(opts.signal);
        return envelope([
          {
            classification: "unused",
            entity_id: "function:f1",
            file_path: "server/routes.ts",
            labels: ["Function"],
            language: "typescript",
            name: "unusedRoute",
            repo_id: "repository:r1",
            start_line: 10,
          },
        ]);
      },
    );
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(
      <StrictMode>
        <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />
      </StrictMode>,
    );

    await screen.findByText("Unreferenced symbol unusedRoute");
    expect(post).toHaveBeenCalled();
    expect(signals.length).toBeGreaterThanOrEqual(1);
    expect(signals[0]).toBeInstanceOf(AbortSignal);
  });

  it("starts a fresh scan when settled filters are applied again", async () => {
    const post = vi.fn(async () =>
      envelope([
        {
          classification: "unused",
          entity_id: `function:f${post.mock.calls.length}`,
          file_path: "server/routes.ts",
          labels: ["Function"],
          language: "typescript",
          name: post.mock.calls.length === 1 ? "firstCandidate" : "refreshedCandidate",
          repo_id: "repository:r1",
          start_line: 10,
        },
      ]),
    );
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(
      <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />,
    );

    await screen.findByText("Unreferenced symbol firstCandidate");
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    expect(await screen.findByText("Unreferenced symbol refreshedCandidate")).toBeInTheDocument();
    expect(post).toHaveBeenCalledTimes(2);
  });

  it("synchronizes the local query when applying live scopes", async () => {
    const post = vi.fn(async () =>
      envelope([
        {
          classification: "unused",
          entity_id: "function:f1",
          file_path: "server/routes.ts",
          labels: ["Function"],
          language: "typescript",
          name: "staleCandidate",
          repo_id: "repository:r1",
          start_line: 10,
        },
      ]),
    );
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(
      <>
        <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />
        <LocationSearch />
      </>,
      ["/dead-code?q=stale"],
    );

    await screen.findByText("Unreferenced symbol staleCandidate");
    fireEvent.change(screen.getByLabelText("Find dead-code candidate"), {
      target: { value: "" },
    });
    fireEvent.change(screen.getByLabelText("Language selector"), {
      target: { value: "typescript" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() =>
      expect(screen.getByTestId("location-search")).toHaveTextContent("?language=typescript"),
    );
  });

  it("opens an actionable current-window repository breakdown", async () => {
    const post = vi.fn(async () =>
      envelope(
        [
          {
            classification: "unused",
            end_line: 14,
            entity_id: "function:f1",
            file_path: "server/routes.ts",
            labels: ["Function"],
            language: "typescript",
            name: "unusedRoute",
            repo_id: "repository:r1",
            start_line: 10,
          },
        ],
        { candidateScanTruncated: true },
      ),
    );
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(
      <DeadCodePage
        client={client}
        model={{ ...demoModel, findings: [], source: "live" }}
        repositoryCatalog={readyRepositoryCatalog([
          {
            groupKey: "",
            groupKind: "",
            groupReason: "",
            groupSource: "",
            groupTruth: "",
            id: "repository:r1",
            isDependency: false,
            name: "svc-platform",
            remoteUrl: "",
            repoSlug: "acme/svc-platform",
          },
        ])}
      />,
    );

    await screen.findByText("Unreferenced symbol unusedRoute");
    fireEvent.click(screen.getByRole("button", { name: "Show repository breakdown" }));

    expect(screen.getByRole("region", { name: "Repository breakdown" })).toBeInTheDocument();
    expect(screen.getByText("repository:r1")).toBeInTheDocument();
    expect(screen.getByText("5 LOC")).toBeInTheDocument();
    const filteredLink = screen.getByRole("link", { name: "View candidates" });
    expect(filteredLink).toHaveAttribute("href", "/dead-code?repo_id=repository%3Ar1");

    fireEvent.click(filteredLink);
    await waitFor(() => expectLastDeadCodePost(post, { limit: 25, repo_id: "repository:r1" }));
  });

  it("preserves active server filters when drilling into a repository", async () => {
    const post = vi.fn(async () =>
      envelope([
        {
          classification: "unused",
          entity_id: "function:f1",
          file_path: "server/routes.ts",
          labels: ["Function"],
          language: "typescript",
          name: "unusedRoute",
          repo_id: "repository:r1",
          start_line: 10,
        },
      ]),
    );
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(
      <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />,
      ["/dead-code?language=typescript&q=unusedRoute"],
    );

    await screen.findByText("Unreferenced symbol unusedRoute");
    fireEvent.click(screen.getByRole("button", { name: /trait/i }));
    await waitFor(() =>
      expectLastDeadCodePost(post, { candidate_kind: "Trait", language: "typescript", limit: 25 }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Show repository breakdown" }));
    const filteredLink = screen.getByRole("link", { name: "View candidates" });
    expect(filteredLink).toHaveAttribute(
      "href",
      "/dead-code?repo_id=repository%3Ar1&language=typescript&candidate_kind=Trait",
    );

    fireEvent.click(filteredLink);
    await waitFor(() => expect(screen.getByLabelText("Find dead-code candidate")).toHaveValue(""));
    await waitFor(() =>
      expectLastDeadCodePost(post, {
        candidate_kind: "Trait",
        language: "typescript",
        limit: 25,
        repo_id: "repository:r1",
      }),
    );
  });

  it("does not invent a canonical repository scope for unresolved ownership", () => {
    const model: ConsoleModel = {
      ...demoModel,
      findings: [
        {
          detail: "server/routes.ts · unused",
          entity: "unresolved repository",
          filePath: "server/routes.ts",
          id: "function:f1",
          language: "typescript",
          title: "Unreferenced symbol unusedRoute",
          truth: "derived",
          type: "Dead code",
        },
      ],
    };

    renderDeadCode(<DeadCodePage model={model} />);
    fireEvent.click(screen.getByRole("button", { name: "Show repository breakdown" }));

    expect(screen.getByText("Canonical identifier unavailable")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "View candidates" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "server/routes.ts" })).not.toBeInTheDocument();
    expect(screen.getByText("server/routes.ts")).toBeInTheDocument();
  });

  it("shows em-dash posture tiles without duplicating the error message when the live scan fails", async () => {
    const post = vi.fn(async () => {
      throw new Error("backend_unavailable: eshu-api: dead-code compute is not configured");
    });
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    renderDeadCode(
      <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />,
    );

    expect(
      await screen.findByText(
        "Failed to load: backend_unavailable: eshu-api: dead-code compute is not configured",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getAllByText(/backend_unavailable: eshu-api: dead-code compute is not configured/),
    ).toHaveLength(1);
    expect(screen.getByText("Candidates shown").closest(".stat-tile")).toHaveTextContent("—");
    expect(screen.getByText("Est. LOC shown").closest(".stat-tile")).toHaveTextContent("—");
    expect(screen.getByText("High confidence shown").closest(".stat-tile")).toHaveTextContent("—");
    const repoTile = screen.getByRole("button", { name: "Show repository breakdown" });
    expect(repoTile).toBeDisabled();
    expect(repoTile).toHaveTextContent("—");
    expect(screen.getByText("Candidates unavailable")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Dead-code candidates table" })).toHaveAttribute(
      "tabindex",
      "0",
    );
  });
});

function renderDeadCode(
  element: ReactElement,
  initialEntries?: string[],
): ReturnType<typeof render> {
  return render(<MemoryRouter initialEntries={initialEntries}>{element}</MemoryRouter>);
}

function LocationSearch(): React.JSX.Element {
  return <output data-testid="location-search">{useLocation().search}</output>;
}

function expectLastDeadCodePost(
  post: ReturnType<typeof vi.fn>,
  body: Record<string, unknown>,
): void {
  const lastCall = post.mock.calls[post.mock.calls.length - 1];
  expect(lastCall?.[0]).toBe("/api/v0/code/dead-code");
  expect(lastCall?.[1]).toEqual(body);
  const opts = lastCall?.[2] as { readonly signal?: unknown } | undefined;
  expect(opts?.signal).toBeInstanceOf(AbortSignal);
}
