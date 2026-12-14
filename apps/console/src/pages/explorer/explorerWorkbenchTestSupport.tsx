// pages/explorer/explorerWorkbenchTestSupport.tsx
// Test doubles for the /explorer workbench tests (#12816): a client that
// answers from the shared wire-faithful fixtures and records every request.
import { act, render, type RenderResult } from "@testing-library/react";
import { MemoryRouter, useNavigate, type NavigateFunction } from "react-router";
import { vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import {
  demoEntityContext,
  demoEntityResolve,
  ENTITY_CONTEXT_PATH,
} from "../../api/demoEntityWorkbenchFixtures";
import { demoModel } from "../../console/demoModel";
import type { ConsoleModel } from "../../console/types";
import { ExplorerPage } from "../ExplorerPage";

export const liveModel: ConsoleModel = { ...demoModel, source: "live" };

export interface RecordedCall {
  readonly body?: unknown;
  readonly method: "GET" | "POST";
  readonly path: string;
}

export interface FixtureClientOptions {
  // failNext makes the next matching call reject once with this error.
  readonly failOnce?: (call: RecordedCall) => Error | null;
}

export function fixtureClient(options: FixtureClientOptions = {}): {
  readonly calls: RecordedCall[];
  readonly client: EshuApiClient;
} {
  const calls: RecordedCall[] = [];
  const failed = new Set<string>();
  function maybeFail(call: RecordedCall): void {
    const error = options.failOnce?.(call) ?? null;
    const key = `${call.method} ${call.path} ${JSON.stringify(call.body ?? null)}`;
    if (error !== null && !failed.has(key)) {
      failed.add(key);
      throw error;
    }
  }
  const client = {
    postJson: vi.fn(async (path: string, body: unknown) => {
      const call: RecordedCall = { body, method: "POST", path };
      calls.push(call);
      maybeFail(call);
      if (path !== "/api/v0/entities/resolve") throw new Error(`unexpected POST ${path}`);
      const result = demoEntityResolve(body);
      if (result.status !== 200) throw new Error(`${result.code}: ${result.message}`);
      return result.data;
    }),
    post: vi.fn(async (path: string, body: unknown) => {
      const call: RecordedCall = { body, method: "POST", path };
      calls.push(call);
      maybeFail(call);
      return { data: { incoming: [], outgoing: [] }, error: null, truth: null };
    }),
    get: vi.fn(async (path: string) => {
      const call: RecordedCall = { method: "GET", path };
      calls.push(call);
      maybeFail(call);
      const match = ENTITY_CONTEXT_PATH.exec(path);
      if (match === null) return { data: {}, error: null, truth: null };
      const result = demoEntityContext(decodeURIComponent(match[1] ?? ""));
      return result.status === 200
        ? { data: result.data, error: null, truth: null }
        : { data: null, error: { code: result.code, message: result.message }, truth: null };
    }),
  } as unknown as EshuApiClient;
  return { calls, client };
}

export function renderExplorerAt(
  path: string,
  client: EshuApiClient,
  model: ConsoleModel = liveModel,
): RenderResult {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <ExplorerPage client={client} model={model} />
    </MemoryRouter>,
  );
}

// renderExplorerWithNavigation also returns navigate, which moves the router
// the way a link, Back/Forward, or a deep link would while /explorer stays
// mounted.
export function renderExplorerWithNavigation(
  path: string,
  client: EshuApiClient,
  model: ConsoleModel = liveModel,
): RenderResult & { readonly navigate: (to: string) => void } {
  const holder: { navigate: NavigateFunction | null } = { navigate: null };
  function NavigateProbe(): null {
    holder.navigate = useNavigate();
    return null;
  }
  const result = render(
    <MemoryRouter initialEntries={[path]}>
      <NavigateProbe />
      <ExplorerPage client={client} model={model} />
    </MemoryRouter>,
  );
  return {
    ...result,
    navigate: (to) => {
      act(() => {
        void holder.navigate?.(to);
      });
    },
  };
}

export function resolveBodies(calls: readonly RecordedCall[]): unknown[] {
  return calls
    .filter((call) => call.method === "POST" && call.path === "/api/v0/entities/resolve")
    .map((call) => call.body);
}
