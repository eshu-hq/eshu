// repositoryWorkbenchClient builds an EshuApiClient test double for the
// /repositories workbench (#12804). Reads are served by the same wire-faithful
// responder the demo router and Playwright mocks use, so every route keeps its
// Go paging contract and last-page signals. Two knobs make paging observable:
//   - pageCap: the server honours at most this many rows per page. Clients
//     must follow next_offset / next_cursor, so a 25-row UI page walks several
//     server pages and 2-hop Previous/Next can be proven on small fixtures.
//   - fail: a predicate over the request URL that turns a read into an error
//     envelope, to prove stale-row clearing and Retry on the same token.
import type { EshuApiClient } from "../api/client";
import { demoRepositoriesWire } from "../api/demoFixtures";
import { repositoryWorkbenchResponse } from "../api/demoRepositoryWorkbench";

export interface WorkbenchClientOptions {
  readonly pageCap?: number;
  readonly fail?: (url: string) => boolean;
  readonly repositories?: readonly Record<string, unknown>[];
}

export interface WorkbenchClient {
  readonly client: EshuApiClient;
  readonly calls: string[];
  readonly signals: (AbortSignal | undefined)[];
}

export function repositoryWorkbenchClient(options: WorkbenchClientOptions = {}): WorkbenchClient {
  const calls: string[] = [];
  const signals: (AbortSignal | undefined)[] = [];
  const repositories = options.repositories ?? demoRepositoriesWire();
  const get = async (url: string, init?: { readonly signal?: AbortSignal }) => {
    calls.push(url);
    signals.push(init?.signal);
    if (options.fail?.(url) === true) {
      return { data: null, truth: null, error: { code: "backend_error", message: "boom" } };
    }
    const parsed = new URL(url, "https://eshu.example.test");
    const params = new URLSearchParams(parsed.search);
    const limit = Number(params.get("limit") ?? "");
    if (options.pageCap !== undefined && Number.isFinite(limit) && limit > options.pageCap) {
      params.set("limit", String(options.pageCap));
    }
    const result = repositoryWorkbenchResponse(parsed.pathname, params, repositories);
    if (result === null) {
      return { data: null, truth: null, error: { code: "not_found", message: "not found" } };
    }
    if (result.status !== 200) {
      return { data: null, truth: null, error: { code: result.code, message: result.message } };
    }
    return { data: result.data, truth: null, error: null };
  };
  return { client: { get } as unknown as EshuApiClient, calls, signals };
}
