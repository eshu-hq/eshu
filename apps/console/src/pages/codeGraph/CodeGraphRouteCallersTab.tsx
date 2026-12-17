// pages/codeGraph/CodeGraphRouteCallersTab.tsx
// Route-to-caller tracing for /code-graph (#12805).

import { useState } from "react";

import { validateRouteCallers } from "./codeGraphTabState";
import {
  FilterActions,
  FilterField,
  OffsetPagination,
  WorkbenchError,
} from "./CodeGraphWorkbenchShared";
import type { EshuApiClient } from "../../api/client";
import { loadRouteCallers, type RouteCallersQuery } from "../../api/codeWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export function CodeGraphRouteCallersTab({
  client,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly repoId: string;
}): React.JSX.Element {
  const [path, setPath] = useState("");
  const [method, setMethod] = useState("");
  const [serviceId, setServiceId] = useState("");
  const [serviceName, setServiceName] = useState("");
  const [maxDepth, setMaxDepth] = useState(2);
  const [limit, setLimit] = useState(25);
  const [submitted, setSubmitted] = useState<RouteCallersQuery | null>(null);
  const [validation, setValidation] = useState("");
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<readonly number[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);
  const submittedKey = submitted ? JSON.stringify(submitted) : "";
  const resource = useAsyncResource(
    async (signal) => {
      if (!client || !submitted) throw new Error("route callers unavailable");
      return loadRouteCallers(client, { ...submitted, offset }, { signal });
    },
    [client, offset, retryNonce, submittedKey],
    {
      enabled: client !== undefined && submitted !== null,
      fallbackError: "failed to load route callers",
      resetDataOnReload: true,
    },
  );
  const data = resource.data;
  const apply = (): void => {
    const message = validateRouteCallers({ offset: 0, path, repoId, serviceId, serviceName });
    setValidation(message);
    if (message !== "") return;
    setOffset(0);
    setHistory([]);
    setSubmitted({ limit, maxDepth, method, path, repoId, serviceId, serviceName });
  };
  const clear = (): void => {
    setSubmitted(null);
    setValidation("");
    setPath("");
    setOffset(0);
    setHistory([]);
  };
  const combined = data ? [...data.callers, ...data.callees] : [];
  return (
    <div className="codegraph-tab-body" data-testid="codegraph-route-callers">
      <Panel
        sub="Trace which handlers and upstream callers invoke an HTTP route."
        title="Route callers"
      >
        <div className="codegraph-filter-bar">
          <FilterField label="Route path">
            <input
              aria-label="Route path"
              onChange={(e) => setPath(e.target.value)}
              placeholder="/api/checkout"
              type="text"
              value={path}
            />
          </FilterField>
          <FilterField label="HTTP method">
            <input
              aria-label="HTTP method"
              onChange={(e) => setMethod(e.target.value)}
              placeholder="GET"
              type="text"
              value={method}
            />
          </FilterField>
          <FilterField label="Service ID">
            <input
              aria-label="Route service ID"
              onChange={(e) => setServiceId(e.target.value)}
              type="text"
              value={serviceId}
            />
          </FilterField>
          <FilterField label="Service name">
            <input
              aria-label="Route service name"
              onChange={(e) => setServiceName(e.target.value)}
              type="text"
              value={serviceName}
            />
          </FilterField>
          <FilterField label="Max depth">
            <input
              aria-label="Route max depth"
              max={5}
              min={1}
              onChange={(e) => setMaxDepth(Number(e.target.value))}
              type="number"
              value={maxDepth}
            />
          </FilterField>
          <FilterField label="Limit">
            <input
              aria-label="Route limit"
              max={100}
              min={1}
              onChange={(e) => setLimit(Number(e.target.value))}
              type="number"
              value={limit}
            />
          </FilterField>
          <FilterActions applyLabel="Trace route" onApply={apply} onClear={clear} />
        </div>
        {validation ? <WorkbenchError error={validation} /> : null}
        {resource.error ? (
          <WorkbenchError
            error={resource.error}
            onRetry={() => setRetryNonce((n) => n + 1)}
            retryLabel="Retry route callers"
          />
        ) : null}
        {resource.loading ? <p className="t-mut">Loading route callers…</p> : null}
        {!resource.loading && !resource.error && data ? (
          <>
            <div className="codegraph-badge-row">
              <Badge
                tone={
                  data.status === "complete"
                    ? "teal"
                    : data.status === "unsupported"
                      ? "crit"
                      : "warn"
                }
              >
                {data.status || "unknown"}
              </Badge>
              <span className="mono">
                {data.routeMethod} {data.routePath}
              </span>
              {data.handler ? <span className="mono">handler {data.handler.name}</span> : null}
            </div>
            {data.unsupported.map((item) => (
              <p className="t-mut" key={item}>
                {item}
              </p>
            ))}
            {combined.length ? (
              <table className="tbl codegraph-table">
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>Direction</th>
                    <th>File</th>
                    <th>Depth</th>
                  </tr>
                </thead>
                <tbody>
                  {data.callers.map((row) => (
                    <tr key={`in:${row.entityId}:${row.name}`}>
                      <td className="mono">{row.name}</td>
                      <td>caller</td>
                      <td className="mono">{row.filePath}</td>
                      <td>{row.depth}</td>
                    </tr>
                  ))}
                  {data.callees.map((row) => (
                    <tr key={`out:${row.entityId}:${row.name}`}>
                      <td className="mono">{row.name}</td>
                      <td>callee</td>
                      <td className="mono">{row.filePath}</td>
                      <td>{row.depth}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            ) : (
              <p className="empty">No route callers or callees returned.</p>
            )}
            <OffsetPagination
              canNext={data.page.nextOffset !== null}
              canPrevious={history.length > 0}
              label="Route callers"
              loading={resource.loading}
              offset={offset}
              onNext={() => {
                const next = data.page.nextOffset;
                if (next === null) return;
                setHistory((h) => [...h, offset]);
                setOffset(next);
              }}
              onPrevious={() => {
                const prev = history[history.length - 1];
                if (prev === undefined) return;
                setHistory(history.slice(0, -1));
                setOffset(prev);
              }}
            />
          </>
        ) : null}
        {!submitted ? <p className="empty">Enter an exact route path and run the trace.</p> : null}
      </Panel>
    </div>
  );
}
