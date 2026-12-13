import { useMemo, useState, type FormEvent } from "react";

import { CicdCorrelationFilterForm } from "./CicdCorrelationFilterForm";
import { CicdCorrelationInspector } from "./CicdCorrelationInspector";
import {
  CicdBucketList,
  CicdCorrelationsTable,
  CicdRollupGrid,
  CollectorReadinessBadge,
  CollectorReadinessBanner,
} from "./CicdCorrelationsParts";
import { CicdEvidenceSummaryPanel } from "./CicdEvidenceSummaryPanel";
import { CicdTruthSummary, formatLabel } from "./cicdFormat";
import { correlationScopeKey, type CicdCorrelationFormState } from "./cicdUrlState";
import {
  CICD_INVENTORY_GROUPS,
  loadCICDRunCorrelationCount,
  loadCICDRunCorrelationInventory,
  loadCICDRunCorrelationsList,
  type CICDReviewSection,
  type CICDRunCorrelationCount,
  type CICDRunCorrelationInput,
  type CICDRunCorrelationInventory,
  type CICDRunCorrelationInventoryGroup,
  type CICDRunCorrelationPage,
  type CICDSkippedSection,
} from "../../api/cicdRunCorrelations";
import type { EshuApiClient } from "../../api/client";
import { Panel, StatTile } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { useKeysetPager } from "../cloud/useKeysetPager";

interface DraftState {
  readonly appliedKey: string;
  readonly values: CicdCorrelationFormState;
}

export default function CicdCorrelationsPanel({
  applied,
  canLoad,
  client,
  demoMode,
  onApply,
  onReset,
}: {
  readonly applied: CicdCorrelationFormState;
  readonly canLoad: boolean;
  readonly client?: EshuApiClient;
  readonly demoMode: boolean;
  readonly onApply: (next: CicdCorrelationFormState) => void;
  readonly onReset: () => void;
}): React.JSX.Element {
  const appliedKey = correlationScopeKey(applied);
  const [draftState, setDraftState] = useState<DraftState>({ appliedKey, values: applied });
  if (draftState.appliedKey !== appliedKey) {
    setDraftState({ appliedKey, values: applied });
  }
  const form = draftState.appliedKey === appliedKey ? draftState.values : applied;
  const setForm = (updater: (current: CicdCorrelationFormState) => CicdCorrelationFormState) => {
    setDraftState((current) => {
      const base = current.appliedKey === appliedKey ? current.values : applied;
      return { appliedKey, values: updater(base) };
    });
  };

  const [nonce, setNonce] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(null);

  const baseInput = useMemo<CICDRunCorrelationInput>(
    () => ({
      artifactDigest: applied.artifactDigest,
      commitSha: applied.commitSha,
      environment: applied.environment,
      imageRef: applied.imageRef,
      inventoryGroup: applied.inventoryGroup,
      limit: Number(applied.limit),
      outcome: applied.outcome,
      provider: applied.provider,
      providerRunId: applied.providerRunId,
      repositoryId: applied.repositoryId,
      scopeId: applied.scopeId,
    }),
    [applied],
  );

  const filterKeyNoGroup = useMemo(
    () =>
      JSON.stringify([
        applied.scopeId.trim(),
        applied.repositoryId.trim(),
        applied.commitSha.trim(),
        applied.provider.trim(),
        applied.artifactDigest.trim(),
        applied.imageRef.trim(),
        applied.environment.trim(),
        applied.outcome.trim(),
      ]),
    [applied],
  );

  const countResource = useAsyncResource<CICDReviewSection<CICDRunCorrelationCount>>(
    (signal) => loadCICDRunCorrelationCount(client!, baseInput, { signal }),
    [client, `${filterKeyNoGroup}|${nonce}`],
    {
      enabled: canLoad && client !== undefined,
      fallbackError: "failed to load CI/CD correlation counts",
      resetDataOnReload: false,
    },
  );

  const inventoryPager = useKeysetPager<number, CICDReviewSection<CICDRunCorrelationInventory>>({
    cursorKey: (offset) => String(offset ?? 0),
    enabled: canLoad && client !== undefined,
    fallbackError: "failed to load CI/CD correlation inventory",
    load: (offset, signal) =>
      loadCICDRunCorrelationInventory(
        client!,
        { ...baseInput, inventoryGroup: applied.inventoryGroup, inventoryOffset: offset ?? 0 },
        { signal },
      ),
    nextCursor: (section) => (section.status === "ready" ? section.data.nextOffset : null),
    scopeKey: `${filterKeyNoGroup}|${applied.inventoryGroup}|${nonce}`,
  });

  const listPager = useKeysetPager<
    string,
    CICDReviewSection<CICDRunCorrelationPage> | CICDSkippedSection
  >({
    cursorKey: (cursor) => cursor ?? "",
    enabled: canLoad && client !== undefined,
    fallbackError: "failed to load CI/CD run correlations",
    load: (cursor, signal) =>
      loadCICDRunCorrelationsList(
        client!,
        { ...baseInput, afterCorrelationId: cursor ?? undefined },
        { signal },
      ),
    nextCursor: (section) =>
      section.status === "ready" ? (section.data.nextCursor?.afterCorrelationId ?? null) : null,
    scopeKey: `${filterKeyNoGroup}|${applied.providerRunId.trim()}|${applied.limit.trim() || "25"}|${nonce}`,
  });

  const countSection = countResource.data;
  const inventorySection = inventoryPager.page;
  const listSection = listPager.page;
  const count = countSection?.status === "ready" ? countSection.data : null;
  const inventory = inventorySection?.status === "ready" ? inventorySection.data : null;
  const list = listSection?.status === "ready" ? listSection.data : null;
  const busy = countResource.loading || inventoryPager.loading || listPager.loading;
  const selectedRow =
    list !== null && selectedId !== null
      ? (list.correlations.find((row) => row.correlationId === selectedId) ?? null)
      : null;

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (correlationScopeKey(form) === appliedKey) {
      setNonce((value) => value + 1);
      return;
    }
    onApply(form);
  }

  function handleBucketFilter(dimension: string, value: string): void {
    if (!value || value === "unlabeled" || value === "unknown") return;
    if (dimension === "outcome") {
      onApply({ ...applied, outcome: applied.outcome === value ? "" : value });
    } else if (dimension === "environment") {
      onApply({ ...applied, environment: applied.environment === value ? "" : value });
    } else if (dimension === "provider") {
      onApply({ ...applied, provider: applied.provider === value ? "" : value });
    } else if (dimension === "repository_id") {
      onApply({ ...applied, repositoryId: applied.repositoryId === value ? "" : value });
    }
  }

  const stats = useMemo(
    () => statRows(count, list, listPager.pageNumber),
    [count, list, listPager.pageNumber],
  );

  return (
    <div className="cicd-correlations-tab">
      <CicdCorrelationFilterForm
        busy={busy}
        canLoad={canLoad}
        form={form}
        onChange={setForm}
        onReset={() => {
          setSelectedId(null);
          onReset();
        }}
        onSubmit={submit}
      />

      {!canLoad ? (
        <p className="inline-state">
          {demoMode ? "Demo fixture client unavailable." : "Live Eshu API connection unavailable."}
        </p>
      ) : null}
      {countResource.error ? (
        <p className="src-err" role="alert">
          {countResource.error}
        </p>
      ) : null}

      <div className="grid g-4 mt">
        {stats.map((stat) => (
          <StatTile
            color={stat.color}
            key={stat.label}
            label={stat.label}
            sub={stat.sub}
            value={stat.value}
          />
        ))}
      </div>

      <div className="cicd-summary-grid mt">
        <Panel title="Aggregate truth" sub="Cheap count and inventory endpoints">
          <SectionStatus section={countSection} />
          {count ? (
            <CicdRollupGrid count={count} />
          ) : (
            <p className="empty">No aggregate count loaded.</p>
          )}
        </Panel>
        <Panel
          title="Inventory buckets"
          sub={
            inventory
              ? `grouped by ${formatLabel(inventory.groupBy)} | offset ${inventory.offset}`
              : `grouped by ${formatLabel(applied.inventoryGroup)}`
          }
        >
          <div className="cicd-inventory-bar">
            <label className="cicd-inline-select">
              <span>Group by</span>
              <select
                aria-label="Group inventory by"
                className="popover-input mono"
                onChange={(event) => {
                  const nextGroup = event.target.value as CICDRunCorrelationInventoryGroup;
                  if (nextGroup !== applied.inventoryGroup) {
                    onApply({ ...applied, inventoryGroup: nextGroup });
                  }
                }}
                value={applied.inventoryGroup}
              >
                {CICD_INVENTORY_GROUPS.map((group) => (
                  <option key={group} value={group}>
                    {formatLabel(group)}
                  </option>
                ))}
              </select>
            </label>
            <nav aria-label="Inventory pages" className="cicd-pager-inline">
              <button
                className="btn-ghost"
                disabled={!inventoryPager.canPrev}
                onClick={inventoryPager.prev}
                type="button"
              >
                Previous
              </button>
              <button
                className="btn-ghost"
                disabled={!inventoryPager.canNext}
                onClick={inventoryPager.next}
                type="button"
              >
                Next
              </button>
            </nav>
          </div>
          <SectionStatus section={inventorySection} />
          {inventory ? (
            <CicdBucketList
              applied={applied}
              inventory={inventory}
              onSelectBucket={handleBucketFilter}
            />
          ) : (
            <p className="empty">No inventory loaded.</p>
          )}
        </Panel>
      </div>

      <div className={`cicd-detail-grid mt${selectedRow ? " has-inspector" : ""}`}>
        <Panel
          title="Run correlations"
          sub={
            list
              ? `page ${listPager.pageNumber} | ${list.count} rows | limit ${list.limit}${list.truncated ? " | more available" : ""}`
              : "bounded list"
          }
        >
          <div className="cicd-list-head">
            <ListStatus section={listSection} />
            {list?.collectorReadiness ? (
              <CollectorReadinessBadge readiness={list.collectorReadiness} />
            ) : null}
          </div>
          {list?.collectorReadiness ? (
            <CollectorReadinessBanner readiness={list.collectorReadiness} />
          ) : null}
          {list ? (
            <>
              <CicdCorrelationsTable
                onSelect={(row) =>
                  setSelectedId((current) =>
                    current === row.correlationId ? null : row.correlationId,
                  )
                }
                rows={list.correlations}
                selectedId={selectedRow?.correlationId ?? null}
              />
              <nav aria-label="Run correlations pages" className="cicd-pager">
                <span className="t-mut">
                  Page {listPager.pageNumber} · {list.count} rows
                  {list.truncated ? " · more available" : ""}
                </span>
                <div className="cicd-pager-buttons">
                  <button
                    className="btn-ghost"
                    disabled={!listPager.canPrev}
                    onClick={listPager.prev}
                    type="button"
                  >
                    Previous
                  </button>
                  <button
                    className="btn-ghost active"
                    disabled={!listPager.canNext}
                    onClick={listPager.next}
                    type="button"
                  >
                    Next
                  </button>
                </div>
              </nav>
            </>
          ) : null}
        </Panel>
        <div className="cicd-side-stack">
          {selectedRow ? (
            <CicdCorrelationInspector onClose={() => setSelectedId(null)} row={selectedRow} />
          ) : null}
          <Panel title="Evidence summary" sub="Workflow, live run, and artifact bridge evidence">
            {list ? (
              <CicdEvidenceSummaryPanel page={list} />
            ) : (
              <p className="empty">Add an anchor to load row evidence.</p>
            )}
          </Panel>
        </div>
      </div>
    </div>
  );
}

function SectionStatus<TData>({
  section,
}: {
  readonly section: CICDReviewSection<TData> | null;
}): React.JSX.Element | null {
  if (section === null) return null;
  if (section.status === "unavailable") {
    return (
      <p className="src-err" role="alert">
        {section.error}
      </p>
    );
  }
  return <CicdTruthSummary truth={section.truth} />;
}

function ListStatus({
  section,
}: {
  readonly section: CICDReviewSection<CICDRunCorrelationPage> | CICDSkippedSection | null;
}): React.JSX.Element {
  if (section === null) return <p className="empty">No CI/CD run correlation review loaded.</p>;
  if (section.status === "skipped") return <p className="inline-state">{section.reason}</p>;
  if (section.status === "unavailable") {
    return (
      <p className="src-err" role="alert">
        {section.error}
      </p>
    );
  }
  return <CicdTruthSummary truth={section.truth} />;
}

function statRows(
  count: CICDRunCorrelationCount | null,
  list: CICDRunCorrelationPage | null,
  pageNumber: number,
): readonly {
  readonly color: string;
  readonly label: string;
  readonly sub: string;
  readonly value: string | number;
}[] {
  return [
    {
      color: "var(--teal)",
      label: "Correlations",
      sub: "cheap aggregate",
      value: count?.totalCorrelations ?? "-",
    },
    {
      color: "var(--blue)",
      label: "Rows",
      sub: list
        ? `page ${pageNumber} · ${list.truncated ? "truncated" : "bounded list"}`
        : "bounded list",
      value: list?.count ?? "-",
    },
    {
      color: "var(--ember)",
      label: "Exact",
      sub: "outcome rollup",
      value: count?.byOutcome.exact ?? "-",
    },
    {
      color: "var(--violet)",
      label: "Providers",
      sub: "reporting buckets",
      value: count ? Object.keys(count.byProvider).length : "-",
    },
  ];
}
