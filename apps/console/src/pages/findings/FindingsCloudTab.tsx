// pages/findings/FindingsCloudTab.tsx
// Lazy-loaded Tab 2 (Cloud Security Findings) wired to
// GET /api/v0/security/findings/summary and GET /api/v0/security/findings (#12791).
// Zero useEffect, AbortSignal-aware, URL-backed filters, offset pagination, and
// offset-preserving Retry on both summary and list resources.

import { useState, type FormEvent } from "react";

import { FindingsCloudFilters, type CloudFindingsDraft } from "./FindingsCloudFilters";
import { FindingsCloudInspector } from "./FindingsCloudInspector";
import { FindingsCloudSummaryPanel } from "./FindingsCloudSummaryPanel";
import {
  clampFindingsLimit,
  formatIsoDate,
  severityTone,
  type FindingsQueryState,
} from "./findingsTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadCloudFindingsPage,
  loadCloudFindingsSummary,
  type CloudFindingsSummaryData,
  type CloudSecurityFindingsPageData,
  type FindingsSectionPage,
  type SecurityFindingSummaryGroupBy,
} from "../../api/findingsWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

interface FindingsCloudTabProps {
  readonly client: EshuApiClient | undefined;
  readonly inRouter: boolean;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly query: FindingsQueryState;
}

function draftFromQuery(query: FindingsQueryState, syncedKey: string): CloudFindingsDraft {
  return {
    syncedKey,
    query: query.query,
    severity: query.severity,
    status: query.status,
    sourceService: query.sourceService,
    accountId: query.accountId,
    region: query.region,
    category: query.category,
    findingType: query.findingType,
    resource: query.resource,
    sort: query.sort,
    limit: query.limit,
    exploitAvailable: query.exploitAvailable,
    fixAvailable: query.fixAvailable,
    dedupedOnly: query.dedupedOnly,
  };
}

export default function FindingsCloudTab({
  client,
  inRouter,
  onPatchQuery,
  query,
}: FindingsCloudTabProps): React.JSX.Element {
  const sharedKey = [
    query.accountId,
    query.region,
    query.sourceService,
    query.category,
    query.findingType,
    query.severity,
    query.status,
    String(query.exploitAvailable),
    String(query.fixAvailable),
    String(query.dedupedOnly),
  ].join("|");
  const summaryScopeKey = `${sharedKey}|${query.groupBy}`;
  const listScopeKey = `${sharedKey}|${query.resource}|${query.query}|${query.sort}|${query.limit}`;

  const [draft, setDraft] = useState<CloudFindingsDraft>(() => draftFromQuery(query, listScopeKey));
  if (draft.syncedKey !== listScopeKey) setDraft(draftFromQuery(query, listScopeKey));

  const [summaryPaging, setSummaryPaging] = useState<{
    readonly history: readonly number[];
    readonly nonce: number;
    readonly scope: string;
  }>({ scope: summaryScopeKey, history: [0], nonce: 0 });
  if (summaryPaging.scope !== summaryScopeKey) {
    setSummaryPaging({ scope: summaryScopeKey, history: [0], nonce: 0 });
  }
  const summaryHistory = summaryPaging.scope === summaryScopeKey ? summaryPaging.history : [0];
  const summaryOffset = summaryHistory[summaryHistory.length - 1] ?? 0;

  const [listPaging, setListPaging] = useState({ scope: listScopeKey, offset: 0, nonce: 0 });
  if (listPaging.scope !== listScopeKey) {
    setListPaging({ scope: listScopeKey, offset: 0, nonce: 0 });
  }
  const listOffset = listPaging.scope === listScopeKey ? listPaging.offset : 0;

  const [selectedUid, setSelectedUid] = useState<string | null>(null);

  const canLoad = client !== undefined;
  const limit = clampFindingsLimit(query.limit, 50, 200);
  const summaryLimit = 25;

  const sharedFilterParams = {
    accountId: query.accountId || undefined,
    region: query.region || undefined,
    sourceService: query.sourceService || undefined,
    category: query.category || undefined,
    findingType: query.findingType || undefined,
    severity: query.severity || undefined,
    status: query.status || undefined,
    exploitAvailable: query.exploitAvailable ? true : undefined,
    fixAvailable: query.fixAvailable ? true : undefined,
    dedupedOnly: query.dedupedOnly ? true : undefined,
  };

  const summaryResource = useAsyncResource<FindingsSectionPage<CloudFindingsSummaryData>>(
    (signal) =>
      loadCloudFindingsSummary(
        client!,
        {
          ...sharedFilterParams,
          groupBy: query.groupBy,
          limit: summaryLimit,
          offset: summaryOffset,
        },
        { signal },
      ),
    [client, summaryScopeKey, summaryOffset, summaryPaging.nonce],
    {
      enabled: canLoad,
      initialLoading: canLoad,
      resetDataOnReload: false,
      fallbackError: "failed to load cloud security findings summary",
    },
  );

  const listResource = useAsyncResource<FindingsSectionPage<CloudSecurityFindingsPageData>>(
    (signal) =>
      loadCloudFindingsPage(
        client!,
        {
          ...sharedFilterParams,
          resource: query.resource || undefined,
          query: query.query || undefined,
          sort: query.sort,
          limit,
          offset: listOffset,
        },
        { signal },
      ),
    [client, listScopeKey, listOffset, listPaging.nonce],
    {
      enabled: canLoad,
      initialLoading: canLoad,
      resetDataOnReload: true,
      fallbackError: "failed to load cloud security findings",
    },
  );

  const findings = listResource.data?.data.findings ?? [];
  const truncated = listResource.data?.data.truncated === true;
  const nextOffset = listResource.data?.data.nextOffset ?? null;
  const totalCount = listResource.data?.data.totalCount ?? null;
  const totalCountAccuracy = listResource.data?.data.totalCountAccuracy ?? "";
  const inspected = findings.find((f) => f.uid === selectedUid) ?? null;
  const pageNum = Math.floor(listOffset / limit) + 1;
  const totalSummaryLabel =
    totalCount !== null
      ? totalCountAccuracy === "lower_bound"
        ? `at least ${totalCount} matching`
        : `${totalCount} matching`
      : "";

  function onSubmit(event: FormEvent): void {
    event.preventDefault();
    setSelectedUid(null);
    onPatchQuery({
      q: draft.query || null,
      severity: draft.severity || null,
      status: draft.status || "ACTIVE",
      source_service: draft.sourceService || null,
      account_id: draft.accountId || null,
      region: draft.region || null,
      category: draft.category || null,
      finding_type: draft.findingType || null,
      resource: draft.resource || null,
      sort: draft.sort || "severity",
      limit: draft.limit || "50",
      exploit_available: draft.exploitAvailable ? "true" : null,
      fix_available: draft.fixAvailable ? "true" : null,
      deduped_only: draft.dedupedOnly ? "true" : null,
    });
  }

  function onReset(): void {
    setSelectedUid(null);
    onPatchQuery({
      q: null,
      severity: null,
      status: "ACTIVE",
      source_service: null,
      account_id: null,
      region: null,
      category: null,
      finding_type: null,
      resource: null,
      sort: "severity",
      limit: "50",
      exploit_available: null,
      fix_available: null,
      deduped_only: null,
    });
  }

  function onSelectBucket(groupBy: SecurityFindingSummaryGroupBy, key: string): void {
    setSelectedUid(null);
    if (groupBy === "account_id") onPatchQuery({ account_id: key });
    else if (groupBy === "source_service") onPatchQuery({ source_service: key });
    else if (groupBy === "severity") onPatchQuery({ severity: key });
    else if (groupBy === "finding_type") onPatchQuery({ finding_type: key });
    else if (groupBy === "category") onPatchQuery({ category: key });
  }

  if (!canLoad) {
    return (
      <div className="findings-tab-body" data-testid="findings-cloud-tab">
        <Panel title="Cloud Security Findings">
          <p className="t-mut">
            Connect to a live or demo Eshu API client to query cloud findings.
          </p>
        </Panel>
      </div>
    );
  }

  return (
    <div className="findings-tab-body" data-testid="findings-cloud-tab">
      <FindingsCloudSummaryPanel
        canPrev={summaryHistory.length > 1}
        error={summaryResource.error}
        groupBy={query.groupBy}
        loading={summaryResource.loading}
        offset={summaryOffset}
        onChangeGroupBy={(next) => onPatchQuery({ group_by: next })}
        onNextOffset={(next) =>
          setSummaryPaging({
            scope: summaryScopeKey,
            history: [...summaryHistory, next],
            nonce: summaryPaging.nonce,
          })
        }
        onPrevOffset={() =>
          setSummaryPaging({
            scope: summaryScopeKey,
            history: summaryHistory.length > 1 ? summaryHistory.slice(0, -1) : [0],
            nonce: summaryPaging.nonce,
          })
        }
        onRetry={() =>
          setSummaryPaging({
            scope: summaryScopeKey,
            history: summaryHistory,
            nonce: summaryPaging.nonce + 1,
          })
        }
        onSelectBucket={onSelectBucket}
        page={summaryResource.data}
      />

      <FindingsCloudFilters
        draft={draft}
        onChange={setDraft}
        onReset={onReset}
        onSubmit={onSubmit}
      />

      <Panel
        action={
          listResource.data?.truth ? (
            <TruthChip level={uiTruth(listResource.data.truth.level)} />
          ) : null
        }
        className="flush"
        sub={`GET /api/v0/security/findings · offset-paginated cloud security findings${totalSummaryLabel ? ` (${totalSummaryLabel})` : ""}`}
        title={`${findings.length} cloud findings · page ${pageNum}`}
      >
        {listResource.error !== null ? (
          <div className="findings-error-pad">
            <div className="findings-error-bar" role="alert">
              <span>{listResource.error}</span>
              <button
                className="btn-ghost"
                onClick={() =>
                  setListPaging({
                    scope: listScopeKey,
                    offset: listOffset,
                    nonce: listPaging.nonce + 1,
                  })
                }
                type="button"
              >
                Retry
              </button>
            </div>
          </div>
        ) : null}

        {listResource.loading && findings.length === 0 && listResource.error === null ? (
          <div className="conn-state compact" role="status">
            <div aria-hidden className="conn-spinner" />
            <p>Loading cloud security findings…</p>
          </div>
        ) : (
          <div className="table-scroll">
            <table className="tbl wide findings-table">
              <thead>
                <tr>
                  <th>Finding</th>
                  <th>Severity</th>
                  <th>Source &amp; Status</th>
                  <th>Account &amp; Region</th>
                  <th>Signals</th>
                  <th>Last seen</th>
                  <th>Action</th>
                </tr>
              </thead>
              <tbody>
                {findings.map((row) => (
                  <tr className={selectedUid === row.uid ? "is-sel" : undefined} key={row.uid}>
                    <td className="t-name">
                      <div className="cell-stack">
                        <span>{row.title || row.findingId}</span>
                        <span className="t-mut mono findings-subcell">{row.findingType}</span>
                      </div>
                    </td>
                    <td>
                      <Badge tone={severityTone(row.severityLabel)}>{row.severityLabel}</Badge>
                    </td>
                    <td>
                      <div className="cell-stack">
                        <span className="mono findings-subcell">
                          {row.productName || row.sourceService}
                        </span>
                        <Badge tone={row.recordState === "ACTIVE" ? "crit" : "teal"}>
                          {row.recordState}
                        </Badge>
                      </div>
                    </td>
                    <td>
                      <div className="cell-stack">
                        <span className="mono findings-subcell">
                          {row.accountName || row.accountId || "—"}
                        </span>
                        <span className="t-mut mono findings-subcell">{row.region || "—"}</span>
                      </div>
                    </td>
                    <td>
                      <div className="row findings-badge-row">
                        {row.exploitAvailable === true ? <Badge tone="crit">Exploit</Badge> : null}
                        {row.fixAvailable === true ? <Badge tone="teal">Fix</Badge> : null}
                        {row.sourceServices.length > 1 ? <Badge tone="warn">Deduped</Badge> : null}
                        {row.cveId ? <Badge tone="neutral">{row.cveId}</Badge> : null}
                      </div>
                    </td>
                    <td className="mono findings-subcell">{formatIsoDate(row.lastSeenAt)}</td>
                    <td>
                      <button
                        className="btn-ghost findings-inspect-btn"
                        onClick={() => setSelectedUid(row.uid)}
                        type="button"
                      >
                        Inspect
                      </button>
                    </td>
                  </tr>
                ))}
                {findings.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={7}>
                      No cloud security findings matched the active filters.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        )}

        {truncated || listOffset > 0 ? (
          <div className="pager-row">
            <span className="t-mut findings-subcell">
              Page {pageNum} · offset {listOffset}
              {totalSummaryLabel ? ` (${totalSummaryLabel})` : ""}
              {truncated ? " · more findings available" : ""}
            </span>
            <button
              className="btn-ghost"
              disabled={listOffset <= 0 || listResource.loading}
              onClick={() =>
                setListPaging({
                  scope: listScopeKey,
                  offset: Math.max(0, listOffset - limit),
                  nonce: listPaging.nonce,
                })
              }
              type="button"
            >
              Previous page
            </button>
            <button
              className="btn-ghost"
              disabled={!truncated || nextOffset === null || listResource.loading}
              onClick={() => {
                if (nextOffset !== null) {
                  setListPaging({
                    scope: listScopeKey,
                    offset: nextOffset,
                    nonce: listPaging.nonce,
                  });
                }
              }}
              type="button"
            >
              Next page
            </button>
          </div>
        ) : null}
      </Panel>

      {inspected ? (
        <FindingsCloudInspector
          finding={inspected}
          inRouter={inRouter}
          onClose={() => setSelectedUid(null)}
        />
      ) : null}
    </div>
  );
}
