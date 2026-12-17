// pages/catalog/CatalogCorrelationsTab.tsx
// Tab 2 (Correlations): zero-useEffect workbench wired to
// GET /api/v0/service-catalog/correlations (#12801).

import { useState, type FormEvent } from "react";

import {
  CatalogCorrelationsFilterBar,
  type CorrelationsDraft,
} from "./CatalogCorrelationsFilterBar";
import { CatalogCorrelationsInspector } from "./CatalogCorrelationsInspector";
import {
  buildOwnerOptions,
  buildProviderOptions,
  buildRepositoryOptions,
  buildServiceOptions,
} from "./catalogPickerOptions";
import { driftTone, outcomeTone, parsePositiveLimit } from "./catalogTabState";
import { loadCatalogCorrelationsPage } from "../../api/catalogWorkbench";
import type { EshuApiClient } from "../../api/client";
import type { RepoListItem } from "../../api/repoCatalog";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import { StudioBentoStrip, StudioTableRegion } from "../../components/studio";
import { uiTruth, type ServiceRow } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface CatalogCorrelationsTabProps {
  readonly client?: EshuApiClient;
  readonly repositories?: readonly RepoListItem[];
  readonly searchParams: URLSearchParams;
  readonly services?: readonly ServiceRow[];
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

function hasAnyScope(draft: CorrelationsDraft): boolean {
  return Boolean(
    draft.repositoryId.trim() ||
    draft.ownerRef.trim() ||
    draft.serviceId.trim() ||
    draft.workloadId.trim() ||
    draft.entityRef.trim() ||
    draft.scopeId.trim(),
  );
}

function defaultRepositoryScope(
  services: readonly ServiceRow[],
  repositories: readonly RepoListItem[],
): string {
  const fromService = services.find((s) => Boolean(s.repoId?.trim()))?.repoId?.trim();
  if (fromService) return fromService;
  return repositories[0]?.id?.trim() ?? "";
}

function draftFromParams(params: URLSearchParams, defaultRepoId: string): CorrelationsDraft {
  const raw: CorrelationsDraft = {
    driftStatus: params.get("drift_status") ?? "",
    entityRef: params.get("entity_ref") ?? "",
    limit: parsePositiveLimit(params.get("limit"), 25, 200),
    outcome: params.get("outcome") ?? "",
    ownerRef: params.get("owner_ref") ?? "",
    provider: params.get("provider") ?? "",
    repositoryId: params.get("repository_id") ?? "",
    scopeId: params.get("scope_id") ?? "",
    serviceId: params.get("service_id") ?? "",
    workloadId: params.get("workload_id") ?? "",
  };
  if (!hasAnyScope(raw) && defaultRepoId) {
    return { ...raw, repositoryId: defaultRepoId };
  }
  return raw;
}

export function CatalogCorrelationsTab({
  client,
  repositories = [],
  searchParams,
  services = [],
  setSearchParams,
}: CatalogCorrelationsTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const defaultRepoId = defaultRepositoryScope(services, repositories);
  const applied = draftFromParams(searchParams, defaultRepoId);
  const hasScope = hasAnyScope(applied);
  const filterSig = [
    applied.repositoryId,
    applied.ownerRef,
    applied.serviceId,
    applied.workloadId,
    applied.entityRef,
    applied.scopeId,
    applied.provider,
    applied.outcome,
    applied.driftStatus,
    String(applied.limit),
  ].join("|");

  const [prevSig, setPrevSig] = useState(filterSig);
  const [draft, setDraft] = useState<CorrelationsDraft>(() => applied);
  const [cursorStack, setCursorStack] = useState<readonly (string | null)[]>([null]);
  const [retryNonce, setRetryNonce] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [scopeHint, setScopeHint] = useState<string | null>(null);

  if (prevSig !== filterSig) {
    setPrevSig(filterSig);
    setDraft(applied);
    setCursorStack([null]);
    setSelectedId(null);
    setScopeHint(null);
  }

  const activeCursor = cursorStack[cursorStack.length - 1] ?? undefined;
  const pageNumber = cursorStack.length;

  const res = useAsyncResource(
    (signal) => {
      if (!client) {
        return Promise.reject(new Error("Live Eshu API connection unavailable."));
      }
      return loadCatalogCorrelationsPage(
        client,
        {
          afterCorrelationId: activeCursor,
          driftStatus: applied.driftStatus || undefined,
          entityRef: applied.entityRef || undefined,
          limit: applied.limit,
          outcome: applied.outcome || undefined,
          ownerRef: applied.ownerRef || undefined,
          provider: applied.provider || undefined,
          repositoryId: applied.repositoryId || undefined,
          scopeId: applied.scopeId || undefined,
          serviceId: applied.serviceId || undefined,
          workloadId: applied.workloadId || undefined,
        },
        { signal },
      );
    },
    [client, filterSig, activeCursor, retryNonce],
    {
      enabled: canLoad && hasScope,
      fallbackError: "Failed to load service catalog correlations.",
      initialLoading: canLoad && hasScope,
      resetDataOnReload: true,
    },
  );

  function commitDraft(nextDraft: CorrelationsDraft): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "correlations");
    const setOrDel = (key: string, val: string): void => {
      const trimmed = val.trim();
      if (trimmed) next.set(key, trimmed);
      else next.delete(key);
    };
    setOrDel("repository_id", nextDraft.repositoryId);
    setOrDel("owner_ref", nextDraft.ownerRef);
    setOrDel("service_id", nextDraft.serviceId);
    setOrDel("workload_id", nextDraft.workloadId);
    setOrDel("entity_ref", nextDraft.entityRef);
    setOrDel("scope_id", nextDraft.scopeId);
    setOrDel("provider", nextDraft.provider);
    setOrDel("outcome", nextDraft.outcome);
    setOrDel("drift_status", nextDraft.driftStatus);
    if (nextDraft.limit !== 25) next.set("limit", String(nextDraft.limit));
    else next.delete("limit");
    setCursorStack([null]);
    setSelectedId(null);
    setSearchParams(next, { replace: true });
  }

  function handleApply(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (!hasAnyScope(draft)) {
      setScopeHint(
        "Pick a repository or service (or enter an owner or advanced identifier) to query correlations.",
      );
      return;
    }
    setScopeHint(null);
    commitDraft(draft);
  }

  function handleReset(): void {
    const cleared: CorrelationsDraft = {
      driftStatus: "",
      entityRef: "",
      limit: 25,
      outcome: "",
      ownerRef: "",
      provider: "",
      repositoryId: defaultRepoId,
      scopeId: "",
      serviceId: "",
      workloadId: "",
    };
    setDraft(cleared);
    setScopeHint(null);
    commitDraft(cleared);
  }

  const data = res.data?.data ?? null;
  const rows = data?.correlations ?? [];
  const selected = rows.find((r) => r.correlationId === selectedId) ?? rows[0] ?? null;
  const driftFlaggedCount = rows.filter((r) => {
    const status = r.driftStatus.trim().toLowerCase();
    return status !== "" && status !== "matches";
  }).length;
  const localEv = data?.evidenceSummary?.localDescriptors ?? null;
  const extEv = data?.evidenceSummary?.externalCatalogConfirmation ?? null;
  const truthLevel = uiTruth(res.data?.truth?.level);
  const pageCountLabel = data ? (data.truncated ? `${rows.length}+` : rows.length) : "—";

  const repoOptions = buildRepositoryOptions(repositories, services);
  const serviceOptions = buildServiceOptions(services);
  const ownerOptions = buildOwnerOptions([
    ...rows.map((r) => r.ownerRef).filter(Boolean),
    applied.ownerRef,
  ]);
  const providerOptions = buildProviderOptions([
    ...rows.map((r) => r.provider).filter(Boolean),
    applied.provider,
  ]);

  const hasAppliedAdvanced = Boolean(
    applied.ownerRef.trim() ||
    applied.provider.trim() ||
    applied.workloadId.trim() ||
    applied.entityRef.trim() ||
    applied.scopeId.trim() ||
    applied.limit !== 25,
  );

  return (
    <div className="catalog-wb-body" data-testid="catalog-correlations-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <StudioBentoStrip
        ariaLabel="Service-catalog correlation posture"
        tiles={[
          {
            id: "corr-page",
            kicker: "Correlations on page",
            sub: data?.truncated
              ? "lower bound · more pages available"
              : `page ${pageNumber} · limit ${applied.limit}`,
            tone: "ember",
            value: pageCountLabel,
          },
          {
            id: "corr-drift",
            kicker: "Drift flagged",
            sub: "rows with drift_status != matches",
            tone: driftFlaggedCount > 0 ? "crit" : "teal",
            value: data ? driftFlaggedCount : "—",
          },
          {
            id: "corr-local",
            kicker: "Local descriptors",
            sub: localEv
              ? localEv.count > 0
                ? `${localEv.count} descriptor facts`
                : localEv.reason || "none found"
              : "pending scope",
            tone: "teal",
            value: localEv ? localEv.state : "—",
          },
          {
            id: "corr-ext",
            kicker: "External catalog",
            sub: extEv
              ? extEv.count > 0
                ? `${extEv.count} confirmed rows`
                : extEv.reason || "unconfirmed"
              : "pending scope",
            tone: "violet",
            value: extEv ? extEv.state : "—",
          },
        ]}
      />

      <CatalogCorrelationsFilterBar
        draft={draft}
        hasAppliedAdvanced={hasAppliedAdvanced}
        onApply={handleApply}
        onChange={setDraft}
        onReset={handleReset}
        ownerOptions={ownerOptions}
        providerOptions={providerOptions}
        repoOptions={repoOptions}
        serviceOptions={serviceOptions}
      />

      {scopeHint ? (
        <div className="catalog-wb-notice" role="status">
          <strong>Scope selector required</strong>
          <span>{scopeHint}</span>
        </div>
      ) : null}

      {!hasScope ? (
        <div className="catalog-wb-notice" role="status">
          <strong>Select a correlation scope</strong>
          <span>
            Pick a repository or service above (or expand Advanced filters) to load catalog
            correlations and drift diagnostics.
          </span>
        </div>
      ) : null}

      {data && data.missingEvidence.length > 0 ? (
        <div className="catalog-wb-notice" role="status">
          <strong>Missing correlation evidence</strong>
          {data.missingEvidence.map((item) => (
            <span key={`${item.class}:${item.reason}`}>
              <span className="mono">{item.class}</span>
              {item.reason ? ` — ${item.reason}` : ""}
            </span>
          ))}
        </div>
      ) : null}

      <div className="catalog-wb-split">
        <Panel
          action={res.data?.truth ? <TruthChip level={truthLevel} /> : undefined}
          className="flush"
          sub={`Page ${pageNumber} · Service-catalog correlations`}
          title="Service-Catalog Correlations"
        >
          {res.error ? (
            <div className="catalog-wb-error-pad">
              <div className="catalog-wb-error-bar" role="alert">
                <span>{res.error}</span>
                <button
                  className="btn ghost"
                  onClick={() => setRetryNonce((n) => n + 1)}
                  type="button"
                >
                  Retry
                </button>
              </div>
            </div>
          ) : null}

          {res.loading ? (
            <p className="inline-state" role="status">
              Loading service catalog correlations…
            </p>
          ) : null}

          {!res.loading && !res.error && hasScope ? (
            <StudioTableRegion ariaLabel="Service-catalog correlations">
              <table className="tbl catalog-wb-table">
                <thead>
                  <tr>
                    <th>Entity</th>
                    <th>Provider</th>
                    <th>Outcome</th>
                    <th>Drift</th>
                    <th>Owner</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => {
                    const isSelected = selected?.correlationId === row.correlationId;
                    return (
                      <tr className={isSelected ? "selected" : undefined} key={row.correlationId}>
                        <td>
                          <button
                            className="catalog-wb-row-btn"
                            onClick={() => setSelectedId(row.correlationId)}
                            type="button"
                          >
                            <span>{row.displayName || row.entityRef}</span>
                            <span className="t-mut mono catalog-wb-subcell">
                              {row.entityRef || row.correlationId}
                            </span>
                          </button>
                        </td>
                        <td>{row.provider ? <Badge>{row.provider}</Badge> : "—"}</td>
                        <td>
                          <Badge tone={outcomeTone(row.outcome)}>{row.outcome}</Badge>
                        </td>
                        <td>
                          {row.driftStatus ? (
                            <Badge tone={driftTone(row.driftStatus)}>{row.driftStatus}</Badge>
                          ) : (
                            "—"
                          )}
                        </td>
                        <td className="mono catalog-wb-subcell">{row.ownerRef || "—"}</td>
                      </tr>
                    );
                  })}
                  {rows.length === 0 ? (
                    <tr>
                      <td className="empty" colSpan={5}>
                        No service-catalog correlations matched this scope.
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </StudioTableRegion>
          ) : null}

          {hasScope && (cursorStack.length > 1 || Boolean(data?.nextAfterCorrelationId)) ? (
            <div className="catalog-wb-pager">
              <span className="t-mut">
                {`Page ${pageNumber} · ${rows.length} row${rows.length === 1 ? "" : "s"} on page${data?.truncated ? " (more available)" : ""}`}
              </span>
              <div className="catalog-wb-pager-actions">
                <button
                  className="btn ghost"
                  disabled={cursorStack.length <= 1 || res.loading}
                  onClick={() => {
                    setCursorStack((prev) => (prev.length > 1 ? prev.slice(0, -1) : prev));
                    setSelectedId(null);
                  }}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn ghost"
                  disabled={!data?.nextAfterCorrelationId || res.loading}
                  onClick={() => {
                    const nextCursor = data?.nextAfterCorrelationId;
                    if (!nextCursor) return;
                    setCursorStack((prev) => [...prev, nextCursor]);
                    setSelectedId(null);
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            </div>
          ) : null}
        </Panel>

        <CatalogCorrelationsInspector
          correlation={res.error ? null : selected}
          evidenceSummary={res.error ? null : (data?.evidenceSummary ?? null)}
        />
      </div>
    </div>
  );
}
