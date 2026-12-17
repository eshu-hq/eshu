// pages/catalog/CatalogCorrelationsFilterBar.tsx
// Human-first filter bar for Service-Catalog Correlations. Surfaces searchable
// Repository and Service pickers (resolving human names to canonical IDs)
// alongside Outcome and Drift filters, tucking low-level graph identifiers
// into a collapsed "Advanced filters" disclosure.

import { useState, type FormEvent } from "react";

import {
  CATALOG_LIMIT_OPTIONS,
  CORRELATION_DRIFT_OPTIONS,
  CORRELATION_OUTCOME_OPTIONS,
  parsePositiveLimit,
} from "./catalogTabState";
import { StudioEntityPicker, type StudioEntityOption } from "../../components/studio";

export interface CorrelationsDraft {
  readonly driftStatus: string;
  readonly entityRef: string;
  readonly limit: number;
  readonly outcome: string;
  readonly ownerRef: string;
  readonly provider: string;
  readonly repositoryId: string;
  readonly scopeId: string;
  readonly serviceId: string;
  readonly workloadId: string;
}

export interface CatalogCorrelationsFilterBarProps {
  readonly draft: CorrelationsDraft;
  readonly hasAppliedAdvanced: boolean;
  readonly onApply: (event: FormEvent<HTMLFormElement>) => void;
  readonly onChange: (updater: (prev: CorrelationsDraft) => CorrelationsDraft) => void;
  readonly onReset: () => void;
  readonly ownerOptions: readonly StudioEntityOption[];
  readonly providerOptions: readonly StudioEntityOption[];
  readonly repoOptions: readonly StudioEntityOption[];
  readonly serviceOptions: readonly StudioEntityOption[];
}

export function CatalogCorrelationsFilterBar({
  draft,
  hasAppliedAdvanced,
  onApply,
  onChange,
  onReset,
  ownerOptions,
  providerOptions,
  repoOptions,
  serviceOptions,
}: CatalogCorrelationsFilterBarProps): React.JSX.Element {
  const [prevAppliedAdvanced, setPrevAppliedAdvanced] = useState(hasAppliedAdvanced);
  const [advancedOpen, setAdvancedOpen] = useState(hasAppliedAdvanced);

  // Open the disclosure when URL navigation supplies an advanced filter, but
  // never auto-collapse while the user is clearing draft inputs inside it.
  if (prevAppliedAdvanced !== hasAppliedAdvanced) {
    setPrevAppliedAdvanced(hasAppliedAdvanced);
    if (hasAppliedAdvanced) setAdvancedOpen(true);
  }

  const advancedActiveCount = [
    draft.ownerRef,
    draft.provider,
    draft.workloadId,
    draft.entityRef,
    draft.scopeId,
    draft.limit !== 25 ? String(draft.limit) : "",
  ].filter((v) => v.trim().length > 0).length;

  return (
    <form className="catalog-studio-filter-form" onSubmit={onApply}>
      <div className="catalog-studio-filter-primary">
        <StudioEntityPicker
          allowCustom
          emptyMessage="No matching repositories."
          id="catalog-corr-repo-picker"
          label="Repository"
          onChange={(repositoryId) => onChange((prev) => ({ ...prev, repositoryId }))}
          options={repoOptions}
          placeholder="Search repositories by name…"
          value={draft.repositoryId}
        />

        <StudioEntityPicker
          allowCustom
          emptyMessage="No matching services."
          id="catalog-corr-service-picker"
          label="Service"
          onChange={(serviceId) => onChange((prev) => ({ ...prev, serviceId }))}
          options={serviceOptions}
          placeholder="Search services by name…"
          value={draft.serviceId}
        />

        <label className="catalog-wb-field">
          <span>Outcome</span>
          <select
            aria-label="Correlation outcome"
            onChange={(e) => onChange((prev) => ({ ...prev, outcome: e.target.value }))}
            value={draft.outcome}
          >
            <option value="">All outcomes</option>
            {CORRELATION_OUTCOME_OPTIONS.map((opt) => (
              <option key={opt.id} value={opt.id}>
                {opt.label}
              </option>
            ))}
          </select>
        </label>

        <label className="catalog-wb-field">
          <span>Drift status</span>
          <select
            aria-label="Correlation drift status"
            onChange={(e) => onChange((prev) => ({ ...prev, driftStatus: e.target.value }))}
            value={draft.driftStatus}
          >
            <option value="">All drift states</option>
            {CORRELATION_DRIFT_OPTIONS.map((opt) => (
              <option key={opt.id} value={opt.id}>
                {opt.label}
              </option>
            ))}
          </select>
        </label>
      </div>

      <details
        className="catalog-advanced-filters"
        open={advancedOpen}
        onToggle={(event) => setAdvancedOpen(event.currentTarget.open)}
      >
        <summary className="catalog-advanced-summary">
          <span>Advanced filters</span>
          {advancedActiveCount > 0 ? (
            <span className="catalog-advanced-badge mono">{`${advancedActiveCount} active`}</span>
          ) : (
            <span className="catalog-advanced-hint">Owner, provider, or raw graph identifiers</span>
          )}
        </summary>

        <div className="catalog-advanced-grid">
          <StudioEntityPicker
            allowCustom
            emptyMessage="Type any team or owner ref and press Enter."
            id="catalog-corr-owner-picker"
            label="Owner"
            onChange={(ownerRef) => onChange((prev) => ({ ...prev, ownerRef }))}
            options={ownerOptions}
            placeholder="Search or enter owner (e.g. @team)…"
            value={draft.ownerRef}
          />

          <StudioEntityPicker
            allowCustom
            emptyMessage="Type a provider name and press Enter."
            id="catalog-corr-provider-picker"
            label="Provider"
            onChange={(provider) => onChange((prev) => ({ ...prev, provider }))}
            options={providerOptions}
            placeholder="backstage, opslevel…"
            value={draft.provider}
          />

          <label className="catalog-wb-field">
            <span>Workload ID</span>
            <input
              aria-label="Correlation workload ID"
              onChange={(e) => onChange((prev) => ({ ...prev, workloadId: e.target.value }))}
              placeholder="Optional workload identifier"
              type="text"
              value={draft.workloadId}
            />
          </label>

          <label className="catalog-wb-field">
            <span>Entity ref</span>
            <input
              aria-label="Correlation entity ref"
              onChange={(e) => onChange((prev) => ({ ...prev, entityRef: e.target.value }))}
              placeholder="Optional catalog entity ref"
              type="text"
              value={draft.entityRef}
            />
          </label>

          <label className="catalog-wb-field">
            <span>Scope ID</span>
            <input
              aria-label="Correlation scope ID"
              onChange={(e) => onChange((prev) => ({ ...prev, scopeId: e.target.value }))}
              placeholder="Optional scope identifier"
              type="text"
              value={draft.scopeId}
            />
          </label>

          <label className="catalog-wb-field">
            <span>Page size</span>
            <select
              aria-label="Correlation page size"
              onChange={(e) =>
                onChange((prev) => ({
                  ...prev,
                  limit: parsePositiveLimit(e.target.value, 25, 200),
                }))
              }
              value={String(draft.limit)}
            >
              {CATALOG_LIMIT_OPTIONS.map((n) => (
                <option key={n} value={String(n)}>
                  {n}
                </option>
              ))}
            </select>
          </label>
        </div>
      </details>

      <div className="catalog-wb-filter-actions">
        <button className="btn ghost" onClick={onReset} type="button">
          Reset
        </button>
        <button className="btn primary" type="submit">
          Apply filters
        </button>
      </div>
    </form>
  );
}
