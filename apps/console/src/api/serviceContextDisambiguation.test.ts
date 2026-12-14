import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { loadEntityStoryGraph } from "./eshuGraphDeployment";
import { loadServiceContextWorkbench } from "./serviceContextWorkbench";
import { loadServiceReportContext } from "./serviceReportContext";
import { loadTopologyCanvasData, loadTopologyDependenciesData } from "./topologyWorkbench";
import type { ServiceRow } from "../console/types";

const CANONICAL_ID = "workload:repository:r_abc123:runner";
const ENCODED_ID = encodeURIComponent(CANONICAL_ID);

describe("service /context canonical path disambiguation across all callers", () => {
  it("routes /context through canonical service ID for canvas, dependencies, story-context, report-context, and explorer deployment graph", async () => {
    const paths: string[] = [];
    const client = {
      get: vi.fn(async (path: string) => {
        paths.push(path);
        return {
          data: {
            id: CANONICAL_ID,
            name: "runner",
            instances: [],
            network_paths: [],
            entrypoints: [],
            hostnames: [],
            dependents: [],
            consumer_repositories: [],
            dependencies: [],
            cloud_resources: [],
            infrastructure: [],
          },
          error: null,
          truth: null,
        };
      }),
      post: vi.fn(async () => ({
        data: { root: CANONICAL_ID, nodes: [], edges: [] },
        error: null,
        truth: null,
      })),
    } as unknown as EshuApiClient;

    const svc = {
      id: CANONICAL_ID,
      name: "runner",
      kind: "service",
      lang: "Go",
      repo: "repo-1",
      status: "healthy",
      environments: [],
      truth: "exact",
      freshness: "fresh",
    } as ServiceRow;

    await loadTopologyCanvasData(client, svc);
    expect(paths).toContain(`/api/v0/services/${ENCODED_ID}/context`);

    paths.length = 0;
    await loadTopologyDependenciesData(client, "runner", { serviceId: CANONICAL_ID });
    expect(paths).toContain(`/api/v0/services/${ENCODED_ID}/context`);

    paths.length = 0;
    await loadServiceContextWorkbench(client, "runner", {}, CANONICAL_ID);
    expect(paths).toEqual([`/api/v0/services/${ENCODED_ID}/context`]);

    paths.length = 0;
    await loadServiceReportContext(client, "runner", undefined, CANONICAL_ID);
    expect(paths[0]).toBe(
      `/api/v0/services/${ENCODED_ID}/context?downstream_read_limit=25&evidence_detail=handles`,
    );

    paths.length = 0;
    await loadEntityStoryGraph(client, "runner", undefined, "summary", undefined, CANONICAL_ID);
    expect(paths).toEqual([`/api/v0/services/${ENCODED_ID}/context`]);
  });
});
