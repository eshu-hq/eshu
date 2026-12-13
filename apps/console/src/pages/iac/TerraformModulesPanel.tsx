// pages/iac/TerraformModulesPanel.tsx
// Module catalog tab (#12728), lazy-loaded by IacWorkbenchTabs. It reads
// GET /api/v0/terraform/modules through the live client, or through the demo
// client in demo mode, with the same draft/apply/retry model as the Provider
// catalog. Modules compare on version_below only (no major_below).
import { useState } from "react";

import {
  CatalogMessage,
  CatalogPagerBar,
  CatalogSummary,
  CatalogTruth,
  CatalogUnavailable,
} from "./TerraformCatalogChrome";
import type { ModuleCatalogFilters } from "./terraformCatalogFilters";
import {
  catalogScopeKey,
  EMPTY_MODULE_FILTERS,
  MODULE_GROUP_LABELS,
  moduleCatalogQuery,
  moduleFilterError,
} from "./terraformCatalogFilters";
import { ModuleDeclarationTable, ModuleGroupTable } from "./TerraformModuleTables";
import type { TerraformCatalogPanelProps } from "./TerraformProvidersPanel";
import { useTerraformCatalogPager } from "./useTerraformCatalogPager";
import { loadTerraformModules } from "../../api/terraformCatalog";
import type { TerraformModulePage } from "../../api/terraformCatalogTypes";
import {
  TERRAFORM_MODULE_GROUP_BY,
  TERRAFORM_MODULE_SOURCE_KINDS,
} from "../../api/terraformCatalogTypes";
import { Panel } from "../../components/atoms";

export default function TerraformModulesPanel({
  client,
}: TerraformCatalogPanelProps): React.JSX.Element {
  const [draft, setDraft] = useState<ModuleCatalogFilters>(EMPTY_MODULE_FILTERS);
  const [applied, setApplied] = useState<ModuleCatalogFilters>(EMPTY_MODULE_FILTERS);
  const [retry, setRetry] = useState(0);
  const [invalid, setInvalid] = useState<string | null>(null);
  const pager = useTerraformCatalogPager<TerraformModulePage>({
    enabled: client !== undefined,
    fallbackError: "failed to load the Terraform module catalog",
    load: (cursor, signal) => {
      if (client === undefined) return Promise.reject(new Error("no API client"));
      return loadTerraformModules(client, moduleCatalogQuery(applied, cursor), { signal });
    },
    scopeKey: catalogScopeKey(applied, retry),
  });
  const outcome = pager.page;
  const page = outcome?.kind === "ready" ? outcome.page : null;

  const apply = (next: ModuleCatalogFilters): void => {
    const error = moduleFilterError(next);
    setInvalid(error);
    if (error !== null) return;
    if (catalogScopeKey(next, 0) === catalogScopeKey(applied, 0)) setRetry((value) => value + 1);
    else setApplied(next);
  };

  return (
    <Panel
      className="flush iac-panel"
      title="Terraform module catalog"
      sub="GET /api/v0/terraform/modules"
      action={<CatalogTruth truth={page?.truth ?? null} />}
    >
      <form
        className="evidence-toolbar iac-toolbar"
        onSubmit={(event) => {
          event.preventDefault();
          apply(draft);
        }}
      >
        <input
          className="popover-input mono"
          placeholder="module source"
          value={draft.source}
          onChange={(event) => setDraft({ ...draft, source: event.target.value })}
          aria-label="Filter by module source"
        />
        <select
          className="popover-input"
          value={draft.sourceKind}
          onChange={(event) => {
            const kind = TERRAFORM_MODULE_SOURCE_KINDS.find((v) => v === event.target.value);
            setDraft({ ...draft, sourceKind: kind ?? "" });
          }}
          aria-label="Filter by module source kind"
        >
          <option value="">All source kinds</option>
          {TERRAFORM_MODULE_SOURCE_KINDS.map((kind) => (
            <option key={kind} value={kind}>
              {kind}
            </option>
          ))}
        </select>
        <input
          className="popover-input mono"
          placeholder="consumer repository id"
          value={draft.repoId}
          onChange={(event) => setDraft({ ...draft, repoId: event.target.value })}
          aria-label="Filter modules by consumer repository"
        />
        <input
          className="popover-input mono"
          inputMode="decimal"
          placeholder="version below, e.g. 5"
          value={draft.versionBelow}
          onChange={(event) => setDraft({ ...draft, versionBelow: event.target.value })}
          aria-label="Module version bound"
        />
        <select
          className="popover-input"
          value={draft.groupBy}
          onChange={(event) => {
            const groupBy = TERRAFORM_MODULE_GROUP_BY.find((v) => v === event.target.value);
            setDraft({ ...draft, groupBy: groupBy ?? "none" });
          }}
          aria-label="Group modules by"
        >
          {TERRAFORM_MODULE_GROUP_BY.map((groupBy) => (
            <option key={groupBy} value={groupBy}>
              {`Group: ${MODULE_GROUP_LABELS[groupBy]}`}
            </option>
          ))}
        </select>
        <button className="btn-ghost active" type="submit" disabled={pager.loading}>
          {pager.loading ? "Loading…" : "Apply"}
        </button>
        <button
          className="btn-ghost"
          type="button"
          disabled={pager.loading}
          onClick={() => {
            setDraft(EMPTY_MODULE_FILTERS);
            apply(EMPTY_MODULE_FILTERS);
          }}
        >
          Reset
        </button>
      </form>
      {invalid !== null ? (
        <p className="iac-catalog-message iac-invalid" role="alert">
          {invalid}
        </p>
      ) : null}
      {client === undefined ? (
        <CatalogMessage>Connect an Eshu API to browse the Terraform module catalog.</CatalogMessage>
      ) : outcome?.kind === "unavailable" ? (
        <CatalogUnavailable error={outcome.error} label="The Terraform module catalog" />
      ) : pager.error !== null ? (
        <CatalogMessage>{`Failed to load the module catalog: ${pager.error}`}</CatalogMessage>
      ) : page === null ? (
        <CatalogMessage>Loading Terraform module declarations…</CatalogMessage>
      ) : (
        <>
          <CatalogSummary
            count={page.count}
            excluded={page.excluded}
            groupLabel={MODULE_GROUP_LABELS[page.groupBy]}
            partialReasons={page.partialReasons}
            truncated={page.truncated}
          />
          {page.count === 0 ? (
            <CatalogMessage>No module declarations match these filters.</CatalogMessage>
          ) : page.groupBy === "none" ? (
            <ModuleDeclarationTable rows={page.rows} />
          ) : (
            <ModuleGroupTable groupBy={page.groupBy} groups={page.groups} />
          )}
        </>
      )}
      {client !== undefined ? <CatalogPagerBar label="Module catalog" pager={pager} /> : null}
    </Panel>
  );
}
