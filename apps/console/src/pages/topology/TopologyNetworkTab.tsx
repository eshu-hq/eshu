// pages/topology/TopologyNetworkTab.tsx
// Tab 2 (lazy): Network Paths & Entrypoints.
// Zero-useEffect loader over GET /api/v0/services/{name}/context via
// useAsyncResource (AbortSignal, resetDataOnReload: true). Go caps each list
// at 50 rows and reports pre-cut totals on result_limits; this tab pages rows
// client-side and discloses server-cap vs upstream read-bound cuts honestly.

import { useState } from "react";

import {
  TopologyErrorBar,
  TopologyLimitations,
  TopologyLoadingState,
  TopologyPager,
  TopologyTruncationBanner,
  TopologyTruthBar,
  type SetSearchParams,
} from "./TopologySharedParts";
import { pageWindow, parseNonNegativeInt, parsePageSize, withParams } from "./topologyTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadTopologyNetworkData,
  type TopologyNetworkData,
  type TopologyNetworkSectionId,
} from "../../api/topologyWorkbench";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface TopologyNetworkTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly serviceName: string;
  readonly setSearchParams: SetSearchParams;
}

const NETWORK_SECTIONS: readonly {
  readonly id: TopologyNetworkSectionId;
  readonly label: string;
}[] = [
  { id: "network_paths", label: "Network paths" },
  { id: "entrypoints", label: "Entrypoints" },
  { id: "hostnames", label: "Hostnames" },
  { id: "instances", label: "Runtime platforms" },
];

function parseNetworkSection(raw: string | null): TopologyNetworkSectionId {
  return NETWORK_SECTIONS.find((entry) => entry.id === raw)?.id ?? "network_paths";
}

function wafCoverageColor(coverage: string): string {
  const normalized = coverage.trim().toLowerCase();
  if (normalized === "protected") return "var(--teal)";
  if (normalized === "unprotected") return "var(--crit)";
  return "var(--ember)";
}

function tlsTerminationColor(termination: string): string {
  const normalized = termination.trim().toLowerCase();
  if (normalized === "terminated") return "var(--teal)";
  if (normalized === "not_terminated") return "var(--crit)";
  return "var(--ember)";
}

function sectionSubtitle(
  data: TopologyNetworkData,
  section: TopologyNetworkSectionId,
  shownCount: number,
  shippedCount: number,
): string {
  const total = data.counts[section];
  const cut = total > shippedCount;
  const lowerBound = data.truncation.upstreamBoundSections.includes(section);
  const filterNote = shownCount !== shippedCount ? ` (${shownCount} matching filter)` : "";
  if (cut) {
    return `Showing ${shippedCount} of ${lowerBound ? "at least " : ""}${total} (server cap ${data.truncation.serverRowCap} rows per list)${filterNote}`;
  }
  if (lowerBound) {
    return `${total} rows (at least; upstream read bound hit)${filterNote}`;
  }
  return `${total} row${total === 1 ? "" : "s"}${filterNote}`;
}

export function TopologyNetworkTab({
  client,
  searchParams,
  serviceName,
  setSearchParams,
}: TopologyNetworkTabProps): React.JSX.Element {
  const [reloadNonce, setReloadNonce] = useState(0);
  const [filterText, setFilterText] = useState("");
  const section = parseNetworkSection(searchParams.get("section"));
  const pageSize = parsePageSize(searchParams.get("limit"));
  const offset = parseNonNegativeInt(searchParams.get("offset"), 10000);

  const canFetch = client !== undefined && serviceName.length > 0;
  const res = useAsyncResource(
    (signal) =>
      client === undefined
        ? Promise.reject(new Error("Eshu API client unavailable"))
        : loadTopologyNetworkData(client, serviceName, { signal }),
    [client, serviceName, reloadNonce],
    {
      enabled: canFetch,
      fallbackError: "Failed to load network paths and entrypoints.",
      initialLoading: canFetch,
      resetDataOnReload: true,
    },
  );

  function commit(updates: Readonly<Record<string, string | null>>): void {
    setSearchParams(withParams(searchParams, updates), { replace: true });
  }

  const data = res.data;
  const needle = filterText.trim().toLowerCase();

  return (
    <div className="topology-wb-tab-body" data-testid="topology-network-tab">
      {!canFetch ? (
        <p className="topology-wb-muted">
          Connect to an Eshu API to inspect network paths, entrypoints, hostnames, and runtime
          platforms.
        </p>
      ) : null}

      {res.error !== null ? (
        <TopologyErrorBar onRetry={() => setReloadNonce((n) => n + 1)}>
          {res.error}
        </TopologyErrorBar>
      ) : null}

      {res.loading && data === null && res.error === null ? (
        <TopologyLoadingState message={`Loading network paths for ${serviceName}…`} />
      ) : null}

      {data !== null ? (
        <>
          <TopologyTruthBar truncation={data.truncation} truth={data.truth} />
          <TopologyTruncationBanner
            partialReasons={data.partialReasons}
            testId="topology-network-trunc"
            truncation={data.truncation}
          />

          {data.ingressPosture !== null ? (
            <div className="grid g-4">
              <StatTile
                color={wafCoverageColor(data.ingressPosture.wafCoverage)}
                label="WAF coverage"
                sub={`${data.ingressPosture.wafProtected} protected`}
                value={data.ingressPosture.wafCoverage}
              />
              <StatTile
                color={tlsTerminationColor(data.ingressPosture.tlsTermination)}
                label="TLS termination"
                sub={`${data.ingressPosture.tlsTerminated} terminated`}
                value={data.ingressPosture.tlsTermination}
              />
              <StatTile
                color="var(--ember)"
                label="Edge resources"
                sub={data.ingressPosture.reason || "observed edge resources"}
                value={data.ingressPosture.edgeCount}
              />
              <StatTile
                color="var(--violet)"
                label="Runtime instances"
                sub={`server cap ${data.truncation.serverRowCap}`}
                value={data.counts.instances}
              />
            </div>
          ) : null}

          <div className="topology-wb-section-bar">
            <div aria-label="Network evidence sections" className="topology-wb-chips" role="group">
              {NETWORK_SECTIONS.map((entry) => (
                <button
                  aria-pressed={entry.id === section}
                  className={entry.id === section ? "topology-wb-chip active" : "topology-wb-chip"}
                  key={entry.id}
                  onClick={() =>
                    commit({
                      offset: null,
                      section: entry.id === "network_paths" ? null : entry.id,
                    })
                  }
                  type="button"
                >
                  {entry.label}{" "}
                  <Badge tone="neutral">
                    {data.counts[entry.id]}
                    {data.truncation.upstreamBoundSections.includes(entry.id) ? "+" : ""}
                  </Badge>
                </button>
              ))}
            </div>
            <label className="topology-wb-search">
              <span>Filter</span>
              <input
                aria-label="Filter network rows"
                onChange={(e) => {
                  setFilterText(e.target.value);
                  if (offset > 0) commit({ offset: null });
                }}
                placeholder="Filter loaded rows…"
                value={filterText}
              />
            </label>
          </div>

          <NetworkSectionPanel
            data={data}
            needle={needle}
            offset={offset}
            onOffset={(next) => commit({ offset: next > 0 ? String(next) : null })}
            onPageSize={(nextSize) =>
              commit({ limit: nextSize === 25 ? null : String(nextSize), offset: null })
            }
            pageSize={pageSize}
            section={section}
          />

          <TopologyLimitations values={data.limitations} />
        </>
      ) : null}
    </div>
  );
}

function NetworkSectionPanel({
  data,
  needle,
  offset,
  onOffset,
  onPageSize,
  pageSize,
  section,
}: {
  readonly data: TopologyNetworkData;
  readonly needle: string;
  readonly offset: number;
  readonly onOffset: (offset: number) => void;
  readonly onPageSize: (size: number) => void;
  readonly pageSize: number;
  readonly section: TopologyNetworkSectionId;
}): React.JSX.Element {
  const title = NETWORK_SECTIONS.find((entry) => entry.id === section)?.label ?? "Network evidence";

  if (section === "network_paths") {
    const filtered = data.networkPaths.filter(
      (row) =>
        needle === "" ||
        `${row.from} ${row.to} ${row.pathType} ${row.platformKind} ${row.environment} ${row.visibility} ${row.reason}`
          .toLowerCase()
          .includes(needle),
    );
    const win = pageWindow(filtered.length, offset, pageSize);
    return (
      <Panel
        className="flush"
        sub={sectionSubtitle(data, section, filtered.length, data.networkPaths.length)}
        title={title}
      >
        <div className="table-scroll" data-testid="topology-network-table">
          <table className="tbl">
            <thead>
              <tr>
                <th>From</th>
                <th>To</th>
                <th>Path &amp; Platform</th>
                <th>Environment</th>
                <th>Visibility</th>
              </tr>
            </thead>
            <tbody>
              {filtered.slice(win.start, win.end).map((row) => (
                <tr key={row.key}>
                  <td className="t-name">
                    <span className="mono">{row.from}</span>
                  </td>
                  <td>
                    <span className="mono">{row.to}</span>
                  </td>
                  <td>{[row.pathType, row.platformKind].filter(Boolean).join(" · ") || "—"}</td>
                  <td>{row.environment || "—"}</td>
                  <td>
                    {row.visibility ? (
                      <Badge tone={row.visibility === "public" ? "ember" : "teal"}>
                        {row.visibility}
                      </Badge>
                    ) : (
                      "—"
                    )}
                  </td>
                </tr>
              ))}
              {filtered.length === 0 ? (
                <tr>
                  <td className="empty" colSpan={5}>
                    No network paths recorded for this service.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
        <TopologyPager
          label="Network paths"
          onOffset={onOffset}
          onPageSize={onPageSize}
          pageSize={pageSize}
          window={win}
        />
      </Panel>
    );
  }

  if (section === "entrypoints") {
    const filtered = data.entrypoints.filter(
      (row) =>
        needle === "" ||
        `${row.target} ${row.type} ${row.environment} ${row.visibility}`
          .toLowerCase()
          .includes(needle),
    );
    const win = pageWindow(filtered.length, offset, pageSize);
    return (
      <Panel
        className="flush"
        sub={sectionSubtitle(data, section, filtered.length, data.entrypoints.length)}
        title={title}
      >
        <div className="table-scroll" data-testid="topology-network-table">
          <table className="tbl">
            <thead>
              <tr>
                <th>Target</th>
                <th>Type</th>
                <th>Environment</th>
                <th>Visibility</th>
              </tr>
            </thead>
            <tbody>
              {filtered.slice(win.start, win.end).map((row) => (
                <tr key={row.key}>
                  <td className="t-name">
                    <span className="mono">{row.target}</span>
                  </td>
                  <td>{row.type}</td>
                  <td>{row.environment || "—"}</td>
                  <td>
                    {row.visibility ? (
                      <Badge tone={row.visibility === "public" ? "ember" : "teal"}>
                        {row.visibility}
                      </Badge>
                    ) : (
                      "—"
                    )}
                  </td>
                </tr>
              ))}
              {filtered.length === 0 ? (
                <tr>
                  <td className="empty" colSpan={4}>
                    No entrypoints recorded for this service.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
        <TopologyPager
          label="Entrypoints"
          onOffset={onOffset}
          onPageSize={onPageSize}
          pageSize={pageSize}
          window={win}
        />
      </Panel>
    );
  }

  if (section === "hostnames") {
    const filtered = data.hostnames.filter(
      (row) =>
        needle === "" ||
        `${row.hostname} ${row.environment} ${row.relativePath}`.toLowerCase().includes(needle),
    );
    const win = pageWindow(filtered.length, offset, pageSize);
    return (
      <Panel
        className="flush"
        sub={sectionSubtitle(data, section, filtered.length, data.hostnames.length)}
        title={title}
      >
        <div className="table-scroll" data-testid="topology-network-table">
          <table className="tbl">
            <thead>
              <tr>
                <th>Hostname</th>
                <th>Environment</th>
                <th>Source Path</th>
              </tr>
            </thead>
            <tbody>
              {filtered.slice(win.start, win.end).map((row) => (
                <tr key={row.key}>
                  <td className="t-name">
                    <span className="mono">{row.hostname}</span>
                  </td>
                  <td>{row.environment || "—"}</td>
                  <td className="mono">{row.relativePath || "—"}</td>
                </tr>
              ))}
              {filtered.length === 0 ? (
                <tr>
                  <td className="empty" colSpan={3}>
                    No hostnames recorded for this service.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
        <TopologyPager
          label="Hostnames"
          onOffset={onOffset}
          onPageSize={onPageSize}
          pageSize={pageSize}
          window={win}
        />
      </Panel>
    );
  }

  const filtered = data.platforms.filter(
    (row) =>
      needle === "" ||
      `${row.instanceId} ${row.environment} ${row.platforms.join(" ")} ${row.provenance.join(" ")}`
        .toLowerCase()
        .includes(needle),
  );
  const win = pageWindow(filtered.length, offset, pageSize);
  return (
    <Panel
      className="flush"
      sub={sectionSubtitle(data, section, filtered.length, data.platforms.length)}
      title={title}
    >
      <div className="table-scroll" data-testid="topology-network-table">
        <table className="tbl">
          <thead>
            <tr>
              <th>Instance</th>
              <th>Environment</th>
              <th>Platforms</th>
              <th>Provenance</th>
            </tr>
          </thead>
          <tbody>
            {filtered.slice(win.start, win.end).map((row) => (
              <tr key={row.key}>
                <td className="t-name">
                  <span className="mono">{row.instanceId}</span>
                </td>
                <td>{row.environment || "—"}</td>
                <td>{row.platforms.join(", ") || "—"}</td>
                <td>
                  <div className="topology-wb-tags">
                    {row.provenance.map((tag, idx) => (
                      <Badge key={`${tag}-${idx}`} tone="violet">
                        {tag}
                      </Badge>
                    ))}
                    {row.provenance.length === 0 ? "—" : null}
                  </div>
                </td>
              </tr>
            ))}
            {filtered.length === 0 ? (
              <tr>
                <td className="empty" colSpan={4}>
                  No runtime platforms recorded for this service.
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
      <TopologyPager
        label="Runtime platforms"
        onOffset={onOffset}
        onPageSize={onPageSize}
        pageSize={pageSize}
        window={win}
      />
    </Panel>
  );
}
