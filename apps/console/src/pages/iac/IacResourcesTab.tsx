// pages/iac/IacResourcesTab.tsx
// Resources tab of the /iac workbench (#12728): stat tiles, kind chips, the
// draft filter form, the resource table with its pager, and the inspector
// rail. The applied view belongs to the URL. Draft inputs follow it during
// render when the applied view key changes (browser back/forward), which is
// React's derived-state pattern and needs no effect. Applying an unchanged
// view bumps a retry nonce so the same query can be re-read.
import { useMemo, useState } from "react";
import type { SetURLSearchParams } from "react-router";

import type { IacFilters, IacViewState } from "./iacFilters";
import {
  distinctIacValues,
  iacKindLabel,
  iacSearchFromView,
  iacViewKey,
  matchesIacRow,
} from "./iacFilters";
import { IacInventoryFilterForm } from "./IacInventoryFilterForm";
import { IacKindChips } from "./IacKindChips";
import { IacResourceInspector } from "./IacResourceInspector";
import { IacResourceTable } from "./IacResourceTable";
import type { IacTableStatus } from "./IacResourceTable";
import { IAC_LIVE_PAGE_LIMIT, useIacResourceInventory } from "./useIacResourceInventory";
import type { EshuApiClient } from "../../api/client";
import type { IacResourceKind } from "../../api/iacResources";
import type { RepoListItem } from "../../api/repoCatalog";
import { FreshDot, Panel, TruthChip } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import type { ConsoleModel } from "../../console/types";
import { fmt, uiFresh, uiTruth } from "../../console/types";

const PAGE_SIZE = 25;

export function IacResourcesTab({
  applied,
  catalogRepositories = [],
  client,
  model,
  searchParams,
  setSearchParams,
  sourceLabel,
}: {
  readonly applied: IacViewState;
  readonly catalogRepositories?: readonly RepoListItem[];
  readonly client: EshuApiClient | undefined;
  readonly model: ConsoleModel;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: SetURLSearchParams;
  readonly sourceLabel: string;
}): React.JSX.Element {
  const appliedKey = iacViewKey(applied);
  const [syncedKey, setSyncedKey] = useState(appliedKey);
  const [draft, setDraft] = useState<IacFilters>(applied.filters);
  const [draftQuery, setDraftQuery] = useState(applied.query);
  const [page, setPage] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [retry, setRetry] = useState(0);
  if (syncedKey !== appliedKey) {
    setSyncedKey(appliedKey);
    setDraft(applied.filters);
    setDraftQuery(applied.query);
    setPage(0);
    setSelectedId(null);
  }

  const inventory = useIacResourceInventory({
    client,
    filters: applied.filters,
    model,
    query: applied.query,
    scopeKey: `${appliedKey}\u0002${retry}`,
    sourceLabel,
  });
  const { live, pager, rows: all } = inventory;
  const livePage = inventory.page;
  const summary = livePage?.summary ?? null;
  const busy = live && pager.loading;
  const err = live ? (pager.error ?? "") : "";

  const types = useMemo(
    () =>
      summary
        ? summary.types.filter((facet) => facet.kind === draft.kind).map((facet) => facet.value)
        : distinctIacValues(all.map((row) => row.type)),
    [all, draft.kind, summary],
  );
  const providers = useMemo(
    () =>
      summary
        ? summary.providers.filter((facet) => facet.kind === draft.kind).map((facet) => facet.value)
        : distinctIacValues(all.map((row) => row.provider)),
    [all, draft.kind, summary],
  );
  const modules = useMemo(
    () =>
      summary?.modules.map((facet) => facet.value) ?? distinctIacValues(all.map((r) => r.module)),
    [all, summary],
  );
  const repositories = useMemo(
    () =>
      summary?.repositories.map((facet) => facet.value) ??
      distinctIacValues(all.map((row) => row.repoId)),
    [all, summary],
  );
  const filtered = useMemo(
    () => (live ? all : all.filter((row) => matchesIacRow(row, draftQuery, applied.filters))),
    [all, applied.filters, draftQuery, live],
  );

  // The server cursor bounds live rows; only demo/model rows use the local pager.
  const pageCount = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
  const safePage = Math.min(page, pageCount - 1);
  const visible = live
    ? filtered
    : filtered.slice(safePage * PAGE_SIZE, (safePage + 1) * PAGE_SIZE);
  const selected = visible.find((row) => row.id === selectedId) ?? null;
  // Drop stale selection once the row leaves the visible set so returning to
  // the row later never remounts the inspector and steals focus.
  if (selected === null && selectedId !== null) setSelectedId(null);

  const unavailable = !live && inventory.provenance === "unavailable";
  const empty = !unavailable && (summary ? summary.total === 0 : all.length === 0);
  const status: IacTableStatus = unavailable
    ? "unavailable"
    : busy && livePage === null
      ? "loading"
      : err
        ? "error"
        : empty
          ? "empty"
          : filtered.length === 0
            ? "no-matches"
            : "rows";
  const kind = applied.filters.kind;
  const currentKindTotal = summary?.byKind[kind] ?? livePage?.count ?? all.length;
  const typeCount = summary?.truncated.types ? `${fmt(types.length)}+` : fmt(types.length);
  const moduleCount = summary?.truncated.modules ? `${fmt(modules.length)}+` : fmt(modules.length);
  const sourceSub = live
    ? summary
      ? `${summary.total.toLocaleString("en-US")} current IaC objects`
      : `live page ${pager.pageNumber} · page-only count${livePage?.truncated ? " · more available" : ""}`
    : "bounded page from the graph";

  function applyView(filters: IacFilters, query: string): void {
    const next = iacSearchFromView(filters, query);
    if (next.toString() === appliedKey) setRetry((value) => value + 1);
    if (next.toString() !== searchParams.toString()) setSearchParams(next);
  }

  function resetFilters(): void {
    if (searchParams.toString() === "") setRetry((value) => value + 1);
    else setSearchParams(new URLSearchParams());
  }

  const tileUnavailable = unavailable || err !== "";
  const tileLoading = !tileUnavailable && status === "loading";
  const tileNotReady = tileUnavailable || tileLoading;
  const tileNotReadySub = tileUnavailable ? "API not available" : "loading";

  return (
    <>
      <StudioBentoStrip
        ariaLabel="IaC inventory posture"
        tiles={[
          {
            id: "kind-total",
            kicker: `${iacKindLabel(kind)} (current)`,
            sub: tileNotReady ? tileNotReadySub : sourceSub,
            tone: "violet",
            value: tileNotReady ? "—" : currentKindTotal.toLocaleString("en-US"),
          },
          {
            id: "page-rows",
            kicker: "Rows on this page",
            sub: tileNotReady ? tileNotReadySub : "bounded server result",
            tone: "teal",
            value: tileNotReady ? "—" : filtered.length,
          },
          {
            id: "types",
            kicker: "Resource types",
            sub: tileNotReady
              ? tileNotReadySub
              : summary
                ? "bounded authoritative selectors"
                : "distinct in this page",
            tone: "teal",
            value: tileNotReady ? "—" : typeCount,
          },
          {
            id: "modules",
            kicker: "Modules",
            sub: tileNotReady
              ? tileNotReadySub
              : summary
                ? "bounded authoritative selectors"
                : "distinct in this page",
            tone: "ember",
            value: tileNotReady ? "—" : moduleCount,
          },
        ]}
      />

      <section
        className={selected ? "iac-workbench has-inspector mt" : "iac-workbench mt"}
        aria-label="IaC evidence workbench"
      >
        <Panel
          className="flush iac-panel"
          title="Terraform / IaC resources"
          action={
            <span className="panel-action-stack">
              {inventory.truthLevel ? <TruthChip level={uiTruth(inventory.truthLevel)} /> : null}
              {inventory.freshnessState ? (
                <FreshDot state={uiFresh(inventory.freshnessState)} />
              ) : null}
            </span>
          }
        >
          <IacKindChips
            active={kind}
            busy={busy}
            summary={summary}
            onSelect={(next: IacResourceKind) =>
              applyView({ ...applied.filters, kind: next, provider: "", type: "" }, applied.query)
            }
          />
          <IacInventoryFilterForm
            key={appliedKey}
            busy={busy}
            catalogRepositories={catalogRepositories}
            draft={draft}
            draftQuery={draftQuery}
            modules={modules}
            providers={providers}
            repositories={repositories}
            types={types}
            onDraftChange={setDraft}
            onQueryChange={(query) => {
              setDraftQuery(query);
              setPage(0);
            }}
            onReset={resetFilters}
            onSubmit={(nextFilters) => applyView(nextFilters ?? draft, draftQuery)}
          />
          <IacResourceTable
            error={err}
            kind={kind}
            rows={visible}
            selectedId={selected?.id ?? null}
            status={status}
            onSelect={(row) => setSelectedId(row.id)}
          />
          {live ? (
            <div className="pager-row">
              <button className="btn-ghost" disabled={!pager.canPrev} onClick={pager.prev}>
                Previous
              </button>
              <span className="t-mut iac-pager-note">
                Page {pager.pageNumber} · {livePage?.limit ?? IAC_LIVE_PAGE_LIMIT} max rows
              </span>
              <button className="btn-ghost" disabled={!pager.canNext} onClick={pager.next}>
                Next
              </button>
            </div>
          ) : filtered.length > PAGE_SIZE ? (
            <div className="pager-row">
              <button
                className="btn-ghost"
                disabled={safePage <= 0}
                onClick={() => setPage(safePage - 1)}
              >
                Previous
              </button>
              <span className="t-mut iac-pager-note">
                Page {safePage + 1} of {pageCount} · {filtered.length} resources
              </span>
              <button
                className="btn-ghost"
                disabled={safePage >= pageCount - 1}
                onClick={() => setPage(safePage + 1)}
              >
                Next
              </button>
            </div>
          ) : null}
        </Panel>
        {selected ? (
          <IacResourceInspector
            key={selected.id}
            row={selected}
            onClose={() => setSelectedId(null)}
          />
        ) : null}
      </section>
    </>
  );
}
