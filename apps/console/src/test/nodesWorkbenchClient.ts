// nodesWorkbenchClient builds an EshuApiClient test double for the /nodes
// workbench (#12818). Reads are served by the same wire-faithful responder the
// demo router and Playwright mock use, so every route keeps its Go paging
// contract and last-page signals. Two knobs make behavior observable:
//   - pageCap: the server honours at most this many rows per page, so a small
//     fixture still walks several pages and 2-hop Previous/Next is provable.
//   - fail: a predicate over the request URL that turns a read into an error
//     envelope, to prove stale-row clearing and Retry on the same offset.
import type { EshuApiClient } from "../api/client";
import { nodesWorkbenchResponse } from "../api/demoNodesWorkbench";

export interface NodesClientOptions {
  readonly pageCap?: number;
  readonly fail?: (url: string) => boolean;
}

export interface NodesClient {
  readonly client: EshuApiClient;
  readonly calls: string[];
  readonly signals: (AbortSignal | undefined)[];
  readonly inventoryCalls: () => string[];
  readonly contextCalls: () => string[];
}

const TRUTH = {
  level: "exact",
  capability: "platform_impact.context_overview",
  freshness: { state: "fresh" },
  profile: "production",
  basis: "hybrid",
};

export function nodesWorkbenchClient(options: NodesClientOptions = {}): NodesClient {
  const calls: string[] = [];
  const signals: (AbortSignal | undefined)[] = [];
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
    const result = nodesWorkbenchResponse(parsed.pathname, params);
    if (result === null) {
      return { data: null, truth: null, error: { code: "not_found", message: "not found" } };
    }
    if (result.status !== 200) {
      return { data: null, truth: null, error: { code: result.code, message: result.message } };
    }
    return {
      data: result.data,
      truth: { ...TRUTH, capability: result.capability },
      error: null,
    };
  };
  return {
    client: { get } as unknown as EshuApiClient,
    calls,
    signals,
    inventoryCalls: () => calls.filter((u) => u.startsWith("/api/v0/graph/entities")),
    contextCalls: () => calls.filter((u) => u.startsWith("/api/v0/entities/")),
  };
}
