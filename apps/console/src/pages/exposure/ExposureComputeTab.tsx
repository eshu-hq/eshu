// pages/exposure/ExposureComputeTab.tsx
// Tab 2 (Compute Exposure Posture): zero-useEffect workbench wired to
// GET /api/v0/security/compute-posture/summary and GET /api/v0/security/compute-posture (#12795).

import { useState, type FormEvent } from "react";

import { ExposureComputeFilters, type ComputeFilterDraft } from "./ExposureComputeFilters";
import { ExposureComputeInspector } from "./ExposureComputeInspector";
import { ExposureComputeSummaryPanel } from "./ExposureComputeSummaryPanel";
import {
  eolStatusTone,
  exposureTierTone,
  isRollupOnlyComputeGroup,
  parseComputeGroupBy,
  parseNonNegativeOffset,
  parseOptionalBoolFilter,
  parsePositiveLimit,
} from "./exposureTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadComputePosturePage,
  loadComputePostureSummary,
  type ComputePostureGroupBy,
  type ComputePostureResourceRow,
} from "../../api/exposureWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ExposureComputeTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

interface SummaryNavState {
  readonly history: readonly number[];
  readonly offset: number;
}

function draftFromParams(params: URLSearchParams): ComputeFilterDraft {
  return {
    accountId: params.get("account_id") ?? "",
    env: params.get("env") ?? "",
    eolOnly: (params.get("eol_only") ?? "").trim().toLowerCase() === "true",
    exposureTier: params.get("exposure_tier") ?? "",
    fixAvailable: parseOptionalBoolFilter(params.get("fix_available")),
    hasPublicExploit: parseOptionalBoolFilter(params.get("has_public_exploit")),
    imageDigest: params.get("image_digest") ?? "",
    limit: parsePositiveLimit(params.get("limit"), 25, 100),
    platform: params.get("platform") ?? "",
    region: params.get("region") ?? "",
    resourceType: params.get("resource_type") ?? "",
    scanStatus: params.get("scan_status") ?? "",
  };
}

function resourceRowKey(row: ComputePostureResourceRow): string {
  return `${row.accountId}:${row.region}:${row.resourceType}:${row.resourceId}:${row.resourceArn}`;
}

export function ExposureComputeTab({
  client,
  searchParams,
  setSearchParams,
}: ExposureComputeTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const groupBy = parseComputeGroupBy(searchParams.get("group_by"));
  const applied = draftFromParams(searchParams);
  const offset = parseNonNegativeOffset(searchParams.get("offset"));
  const listFilterSig = [
    applied.accountId,
    applied.env,
    applied.region,
    applied.resourceType,
    applied.platform,
    applied.exposureTier,
    applied.imageDigest,
    applied.scanStatus,
    String(applied.eolOnly),
    applied.hasPublicExploit,
    applied.fixAvailable,
    String(applied.limit),
  ].join("|");
  const summaryFilterSig = `${groupBy}|${listFilterSig}`;

  const [prevListSig, setPrevListSig] = useState(listFilterSig);
  const [prevSummarySig, setPrevSummarySig] = useState(summaryFilterSig);
  const [draft, setDraft] = useState<ComputeFilterDraft>(() => applied);
  const [summaryNav, setSummaryNav] = useState<SummaryNavState>({ history: [], offset: 0 });
  const [listOffsetHistory, setListOffsetHistory] = useState<readonly number[]>([]);
  const [summaryRetry, setSummaryRetry] = useState(0);
  const [listRetry, setListRetry] = useState(0);
  const [selectedKey, setSelectedKey] = useState<string | null>(null);

  if (prevListSig !== listFilterSig) {
    setPrevListSig(listFilterSig);
    setDraft(applied);
    setListOffsetHistory([]);
    setSelectedKey(null);
  }
  if (prevSummarySig !== summaryFilterSig) {
    setPrevSummarySig(summaryFilterSig);
    setSummaryNav({ history: [], offset: 0 });
  }

  const sharedQuery = {
    accountId: applied.accountId || undefined,
    env: applied.env || undefined,
    eolOnly: applied.eolOnly ? true : undefined,
    exposureTier: applied.exposureTier || undefined,
    fixAvailable: applied.fixAvailable === "" ? undefined : applied.fixAvailable === "true",
    hasPublicExploit:
      applied.hasPublicExploit === "" ? undefined : applied.hasPublicExploit === "true",
    imageDigest: applied.imageDigest || undefined,
    platform: applied.platform || undefined,
    region: applied.region || undefined,
    resourceType: applied.resourceType || undefined,
    scanStatus: applied.scanStatus || undefined,
  };

  const summaryRes = useAsyncResource(
    (signal) =>
      loadComputePostureSummary(
        client!,
        { ...sharedQuery, groupBy, limit: 50, offset: summaryNav.offset },
        { signal },
      ),
    [client, summaryFilterSig, summaryNav.offset, summaryRetry],
    {
      enabled: canLoad,
      fallbackError: "Failed to load compute exposure posture summary.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  const listRes = useAsyncResource(
    (signal) =>
      loadComputePosturePage(client!, { ...sharedQuery, limit: applied.limit, offset }, { signal }),
    [client, listFilterSig, offset, listRetry],
    {
      enabled: canLoad,
      fallbackError: "Failed to load compute exposure posture list.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  function commitParams(
    nextDraft: ComputeFilterDraft,
    nextOffset: number,
    nextGroup?: ComputePostureGroupBy,
  ): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "compute");
    const gb = nextGroup ?? groupBy;
    if (gb === "exposure_tier") next.delete("group_by");
    else next.set("group_by", gb);

    const setOrDel = (key: string, value: string): void => {
      const trimmed = value.trim();
      if (trimmed) next.set(key, trimmed);
      else next.delete(key);
    };
    setOrDel("account_id", nextDraft.accountId);
    setOrDel("env", nextDraft.env);
    setOrDel("region", nextDraft.region);
    setOrDel("resource_type", nextDraft.resourceType);
    setOrDel("platform", nextDraft.platform);
    setOrDel("exposure_tier", nextDraft.exposureTier);
    setOrDel("image_digest", nextDraft.imageDigest);
    setOrDel("scan_status", nextDraft.scanStatus);
    if (nextDraft.eolOnly) next.set("eol_only", "true");
    else next.delete("eol_only");
    setOrDel("has_public_exploit", nextDraft.hasPublicExploit);
    setOrDel("fix_available", nextDraft.fixAvailable);
    if (nextDraft.limit !== 25) next.set("limit", String(nextDraft.limit));
    else next.delete("limit");
    if (nextOffset > 0) next.set("offset", String(nextOffset));
    else next.delete("offset");

    setSearchParams(next, { replace: true });
  }

  function handleApply(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    commitParams(draft, 0);
  }

  function handleReset(): void {
    const cleared: ComputeFilterDraft = {
      accountId: "",
      env: "",
      eolOnly: false,
      exposureTier: "",
      fixAvailable: "",
      hasPublicExploit: "",
      imageDigest: "",
      limit: 25,
      platform: "",
      region: "",
      resourceType: "",
      scanStatus: "",
    };
    setDraft(cleared);
    commitParams(cleared, 0);
  }

  function handleBucketClick(dim: ComputePostureGroupBy, key: string): void {
    if (isRollupOnlyComputeGroup(dim)) return;
    const patch: Partial<ComputeFilterDraft> =
      dim === "exposure_tier"
        ? { exposureTier: key }
        : dim === "platform"
          ? { platform: key }
          : dim === "account_id"
            ? { accountId: key }
            : dim === "env"
              ? { env: key }
              : dim === "resource_type"
                ? { resourceType: key }
                : {};
    const updated = { ...applied, ...patch };
    setDraft(updated);
    commitParams(updated, 0);
  }

  const hasActiveFilters = Boolean(
    applied.accountId ||
    applied.env ||
    applied.eolOnly ||
    applied.exposureTier ||
    applied.fixAvailable ||
    applied.hasPublicExploit ||
    applied.imageDigest ||
    applied.platform ||
    applied.region ||
    applied.resourceType ||
    applied.scanStatus ||
    applied.limit !== 25,
  );

  const listData = listRes.data?.data ?? null;
  const items = listData?.items ?? [];
  const selectedResource = items.find((item) => resourceRowKey(item) === selectedKey) ?? null;

  return (
    <div className="exposure-tab-body" data-testid="exposure-compute-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <ExposureComputeSummaryPanel
        canPrev={summaryNav.history.length > 0}
        error={summaryRes.error}
        groupBy={groupBy}
        loading={summaryRes.loading}
        offset={summaryNav.offset}
        onChangeGroupBy={(nextGroup) => {
          setSummaryNav({ history: [], offset: 0 });
          commitParams(applied, offset, nextGroup);
        }}
        onNextOffset={(nextOffset) =>
          setSummaryNav((prev) => ({
            history: [...prev.history, prev.offset],
            offset: nextOffset,
          }))
        }
        onPrevOffset={() =>
          setSummaryNav((prev) => {
            const history = [...prev.history];
            const previousOffset = history.pop() ?? 0;
            return { history, offset: previousOffset };
          })
        }
        onRetry={() => setSummaryRetry((n) => n + 1)}
        onSelectBucket={handleBucketClick}
        page={summaryRes.data}
      />

      <ExposureComputeFilters
        draft={draft}
        hasActiveFilters={hasActiveFilters}
        onApply={handleApply}
        onChange={(patch) => setDraft((prev) => ({ ...prev, ...patch }))}
        onReset={handleReset}
      />

      <div className={selectedResource ? "exposure-split" : undefined}>
        <div data-testid="exposure-compute-list-panel">
          <Panel
            action={
              listRes.data?.truth ? (
                <TruthChip level={uiTruth(listRes.data.truth.level)} />
              ) : undefined
            }
            className="flush"
            sub={
              listData
                ? `GET /api/v0/security/compute-posture · showing ${items.length} at offset ${listData.offset}${
                    listData.totalCount !== null ? ` of ${listData.totalCount}` : ""
                  }`
                : "GET /api/v0/security/compute-posture"
            }
            title="Compute exposure posture"
          >
            {listRes.error !== null ? (
              <div className="exposure-error-pad">
                <div className="exposure-error-bar" role="alert">
                  <span>{listRes.error}</span>
                  <button
                    className="btn-ghost"
                    onClick={() => setListRetry((n) => n + 1)}
                    type="button"
                  >
                    Retry
                  </button>
                </div>
              </div>
            ) : null}

            {listRes.loading && items.length === 0 && listRes.error === null ? (
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Loading compute exposure posture…</p>
              </div>
            ) : (
              <div className="table-scroll">
                <table className="tbl exposure-table">
                  <thead>
                    <tr>
                      <th>Resource</th>
                      <th>Exposure</th>
                      <th>Platform / EOL</th>
                      <th>C / H / Exploit</th>
                      <th>Fixable</th>
                      <th>Account / Region</th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((row) => {
                      const key = resourceRowKey(row);
                      const isSelected = key === selectedKey;
                      const fixTotal = row.fixOsUpdate + row.fixKernelReboot + row.fixAppDep;
                      return (
                        <tr className={isSelected ? "selected" : undefined} key={key}>
                          <td className="t-name">
                            <button
                              aria-pressed={isSelected}
                              className="exposure-row-btn"
                              onClick={() => setSelectedKey(isSelected ? null : key)}
                              type="button"
                            >
                              <span className="mono">{row.resourceId || row.resourceArn}</span>
                              <span className="t-mut exposure-subcell">{row.resourceType}</span>
                            </button>
                          </td>
                          <td>
                            <div className="cell-stack">
                              <Badge tone={exposureTierTone(row.exposureTier)}>
                                {row.exposureTier}
                              </Badge>
                              {row.openInternetPorts.length > 0 ? (
                                <span className="mono t-mut exposure-subcell">
                                  ports: {row.openInternetPorts.join(", ")}
                                </span>
                              ) : null}
                            </div>
                          </td>
                          <td>
                            <div className="cell-stack">
                              <span className="mono">{row.platform || "UNKNOWN"}</span>
                              <Badge tone={eolStatusTone(row.eolStatus)}>{row.eolStatus}</Badge>
                            </div>
                          </td>
                          <td>
                            <div className="row exposure-badge-row">
                              <Badge tone={row.criticalCount > 0 ? "crit" : "neutral"}>
                                C: {row.criticalCount}
                              </Badge>
                              <Badge tone={row.highCount > 0 ? "warn" : "neutral"}>
                                H: {row.highCount}
                              </Badge>
                              {row.publicExploitCount > 0 ? (
                                <Badge tone="crit">Exp: {row.publicExploitCount}</Badge>
                              ) : null}
                            </div>
                          </td>
                          <td className="mono">
                            {fixTotal} fix / {row.noFixYet} none
                          </td>
                          <td>
                            <div className="cell-stack">
                              <span className="mono">
                                {row.accountAlias || row.accountId || "—"}
                              </span>
                              <span className="t-mut exposure-subcell">
                                {row.region || "—"} · {row.env}
                              </span>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                    {items.length === 0 && !listRes.loading ? (
                      <tr>
                        <td className="empty" colSpan={6}>
                          No compute posture resources matched the active filters.
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
            )}

            {listData && (listData.truncated || offset > 0) ? (
              <div className="pager-row">
                <span className="t-mut exposure-subcell">
                  Offset {offset}
                  {listData.totalCount !== null ? ` of ${listData.totalCount}` : ""}
                </span>
                <button
                  className="btn-ghost"
                  disabled={offset <= 0 || listRes.loading}
                  onClick={() => {
                    if (listOffsetHistory.length > 0) {
                      const nextHistory = [...listOffsetHistory];
                      const prevOffset = nextHistory.pop() ?? 0;
                      setListOffsetHistory(nextHistory);
                      commitParams(applied, prevOffset);
                    } else {
                      commitParams(applied, Math.max(0, offset - applied.limit));
                    }
                  }}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn-ghost"
                  disabled={!listData.truncated || listData.nextOffset === null || listRes.loading}
                  onClick={() => {
                    if (listData.nextOffset !== null) {
                      setListOffsetHistory((prev) => [...prev, offset]);
                      commitParams(applied, listData.nextOffset);
                    }
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            ) : null}
          </Panel>
        </div>

        {selectedResource ? (
          <ExposureComputeInspector
            onClose={() => setSelectedKey(null)}
            resource={selectedResource}
          />
        ) : null}
      </div>
    </div>
  );
}
