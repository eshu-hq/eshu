// pages/iac/TerraformProvidersPanel.tsx
// Provider catalog tab (#12728), lazy-loaded by IacWorkbenchTabs. It reads
// GET /api/v0/terraform/providers through the live client, or through the
// demo client (demoRouter -> demoTerraformCatalog) in demo mode. Filters stay
// in panel state: the draft is applied on submit, and applying an unchanged
// draft bumps a retry nonce so the same query can be re-read.
import { useState } from "react";

import {
  CatalogMessage,
  CatalogPagerBar,
  CatalogSummary,
  CatalogTruth,
  CatalogUnavailable,
} from "./TerraformCatalogChrome";
import type { ProviderCatalogFilters, ProviderComparisonMode } from "./terraformCatalogFilters";
import {
  catalogScopeKey,
  EMPTY_PROVIDER_FILTERS,
  PROVIDER_GROUP_LABELS,
  providerCatalogQuery,
  providerFilterError,
} from "./terraformCatalogFilters";
import { ProviderDeclarationTable, ProviderGroupTable } from "./TerraformProviderTables";
import { useTerraformCatalogPager } from "./useTerraformCatalogPager";
import type { EshuApiClient } from "../../api/client";
import { loadTerraformProviders } from "../../api/terraformCatalog";
import type { TerraformProviderPage } from "../../api/terraformCatalogTypes";
import {
  TERRAFORM_PROVIDER_GROUP_BY,
  TERRAFORM_PROVIDER_SOURCE_KINDS,
} from "../../api/terraformCatalogTypes";
import { Panel } from "../../components/atoms";

export interface TerraformCatalogPanelProps {
  readonly client: EshuApiClient | undefined;
}

export default function TerraformProvidersPanel({
  client,
}: TerraformCatalogPanelProps): React.JSX.Element {
  const [draft, setDraft] = useState<ProviderCatalogFilters>(EMPTY_PROVIDER_FILTERS);
  const [applied, setApplied] = useState<ProviderCatalogFilters>(EMPTY_PROVIDER_FILTERS);
  const [retry, setRetry] = useState(0);
  const [invalid, setInvalid] = useState<string | null>(null);
  const pager = useTerraformCatalogPager<TerraformProviderPage>({
    enabled: client !== undefined,
    fallbackError: "failed to load the Terraform provider catalog",
    load: (cursor, signal) => {
      if (client === undefined) return Promise.reject(new Error("no API client"));
      return loadTerraformProviders(client, providerCatalogQuery(applied, cursor), { signal });
    },
    scopeKey: catalogScopeKey(applied, retry),
  });
  const outcome = pager.page;
  const page = outcome?.kind === "ready" ? outcome.page : null;

  const apply = (next: ProviderCatalogFilters): void => {
    const error = providerFilterError(next);
    setInvalid(error);
    if (error !== null) return;
    if (catalogScopeKey(next, 0) === catalogScopeKey(applied, 0)) setRetry((value) => value + 1);
    else setApplied(next);
  };

  return (
    <Panel
      className="flush iac-panel"
      title="Terraform provider catalog"
      sub="GET /api/v0/terraform/providers"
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
          placeholder="provider source, e.g. hashicorp/aws"
          value={draft.providerSource}
          onChange={(event) => setDraft({ ...draft, providerSource: event.target.value })}
          aria-label="Filter by provider source"
        />
        <select
          className="popover-input"
          value={draft.sourceKind}
          onChange={(event) => {
            const kind = TERRAFORM_PROVIDER_SOURCE_KINDS.find((v) => v === event.target.value);
            setDraft({ ...draft, sourceKind: kind ?? "" });
          }}
          aria-label="Filter by declaration source kind"
        >
          <option value="">All source kinds</option>
          {TERRAFORM_PROVIDER_SOURCE_KINDS.map((kind) => (
            <option key={kind} value={kind}>
              {kind}
            </option>
          ))}
        </select>
        <input
          className="popover-input mono"
          placeholder="repository id"
          value={draft.repoId}
          onChange={(event) => setDraft({ ...draft, repoId: event.target.value })}
          aria-label="Filter providers by repository"
        />
        <select
          className="popover-input"
          value={draft.comparison}
          onChange={(event) => {
            const value = event.target.value;
            const comparison: ProviderComparisonMode =
              value === "version_below" || value === "major_below" ? value : "none";
            setDraft({ ...draft, bound: comparison === "none" ? "" : draft.bound, comparison });
          }}
          aria-label="Version skew comparison"
        >
          <option value="none">No version comparison</option>
          <option value="version_below">Version below</option>
          <option value="major_below">Major version below</option>
        </select>
        <input
          className="popover-input mono"
          disabled={draft.comparison === "none"}
          inputMode={draft.comparison === "major_below" ? "numeric" : "decimal"}
          placeholder={draft.comparison === "major_below" ? "major, e.g. 5" : "bound, e.g. 5.10"}
          value={draft.bound}
          onChange={(event) => setDraft({ ...draft, bound: event.target.value })}
          aria-label="Provider version bound"
        />
        <select
          className="popover-input"
          value={draft.groupBy}
          onChange={(event) => {
            const groupBy = TERRAFORM_PROVIDER_GROUP_BY.find((v) => v === event.target.value);
            setDraft({ ...draft, groupBy: groupBy ?? "none" });
          }}
          aria-label="Group providers by"
        >
          {TERRAFORM_PROVIDER_GROUP_BY.map((groupBy) => (
            <option key={groupBy} value={groupBy}>
              {`Group: ${PROVIDER_GROUP_LABELS[groupBy]}`}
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
            setDraft(EMPTY_PROVIDER_FILTERS);
            apply(EMPTY_PROVIDER_FILTERS);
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
        <CatalogMessage>
          Connect an Eshu API to browse the Terraform provider catalog.
        </CatalogMessage>
      ) : outcome?.kind === "unavailable" ? (
        <CatalogUnavailable error={outcome.error} label="The Terraform provider catalog" />
      ) : pager.error !== null ? (
        <CatalogMessage>{`Failed to load the provider catalog: ${pager.error}`}</CatalogMessage>
      ) : page === null ? (
        <CatalogMessage>Loading Terraform provider declarations…</CatalogMessage>
      ) : (
        <>
          <CatalogSummary
            count={page.count}
            excluded={page.excluded}
            groupLabel={PROVIDER_GROUP_LABELS[page.groupBy]}
            partialReasons={page.partialReasons}
            truncated={page.truncated}
          />
          {page.count === 0 ? (
            <CatalogMessage>No provider declarations match these filters.</CatalogMessage>
          ) : page.groupBy === "none" ? (
            <ProviderDeclarationTable rows={page.rows} />
          ) : (
            <ProviderGroupTable groupBy={page.groupBy} groups={page.groups} />
          )}
        </>
      )}
      {client !== undefined ? <CatalogPagerBar label="Provider catalog" pager={pager} /> : null}
    </Panel>
  );
}
