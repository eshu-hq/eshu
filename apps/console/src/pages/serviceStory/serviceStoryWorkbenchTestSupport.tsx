// Test harness for the /service-story workbench: a recording fake client that
// serves the shared wire-faithful fixtures and can be told to fail a route.

import { render, type RenderResult } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import {
  demoServiceContext,
  demoServiceDerive,
  demoServiceStory,
} from "../../api/demoServiceStoryFixtures";
import type { EshuEnvelope } from "../../api/envelope";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import { ServiceEvidenceGraphPage } from "../ServiceEvidenceGraphPage";

const truth = {
  capability: "test",
  freshness: { state: "fresh" },
  level: "exact",
  profile: "local_authoritative",
} as const;

export type RouteKind = "story" | "context" | "derive";

export interface FakeClient {
  readonly client: EshuApiClient;
  // failNext makes the next request of this kind return an error envelope.
  readonly failNext: (kind: RouteKind) => void;
  readonly paths: string[];
}

function ok(
  data: Record<string, unknown>,
  capability: string,
): EshuEnvelope<Record<string, unknown>> {
  return { data, error: null, truth: { ...truth, capability } };
}

export function fakeClient(): FakeClient {
  const paths: string[] = [];
  const failing = new Set<RouteKind>();
  const fail = (kind: RouteKind): EshuEnvelope<Record<string, unknown>> | null => {
    if (!failing.delete(kind)) return null;
    return {
      data: null,
      error: { code: "service_unavailable", message: `${kind} read failed` },
      truth: null,
    };
  };
  const client = {
    get: vi.fn(async (path: string) => {
      paths.push(path);
      const name = decodeURIComponent(/services\/([^/]+)\//.exec(path)?.[1] ?? "");
      if (path.endsWith("/context")) {
        return fail("context") ?? ok(demoServiceContext(name).data, "service.context.read");
      }
      return fail("story") ?? ok(demoServiceStory(name).data, "service.story.read");
    }),
    post: vi.fn(async (path: string, body: unknown) => {
      paths.push(path);
      return fail("derive") ?? ok(demoServiceDerive(body).data, "visualization.derive");
    }),
  } as unknown as EshuApiClient;
  return { client, failNext: (kind) => failing.add(kind), paths };
}

export function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="location">{`${location.pathname}${location.search}`}</output>;
}

export function renderWorkbench(path: string, client: EshuApiClient): RenderResult {
  const model = modelFromSnapshot(emptySnapshot("live"));
  const page = (
    <>
      <LocationProbe />
      <ServiceEvidenceGraphPage client={client} model={model} onOpenService={vi.fn()} />
    </>
  );
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route element={page} path="/service-story" />
        <Route element={page} path="/service-story/:serviceName" />
      </Routes>
    </MemoryRouter>,
  );
}
