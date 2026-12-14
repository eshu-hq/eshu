// pages/catalog/CatalogCorrelationsFilterBar.tsx
// Filter bar for GET /api/v0/service-catalog/correlations (#12801).

import type { FormEvent } from "react";

import {
  CATALOG_LIMIT_OPTIONS,
  CORRELATION_DRIFT_OPTIONS,
  CORRELATION_OUTCOME_OPTIONS,
  parsePositiveLimit,
} from "./catalogTabState";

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
  readonly knownRepoIds: readonly string[];
  readonly onApply: (event: FormEvent<HTMLFormElement>) => void;
  readonly onChange: (updater: (prev: CorrelationsDraft) => CorrelationsDraft) => void;
  readonly onReset: () => void;
}

export function CatalogCorrelationsFilterBar({
  draft,
  knownRepoIds,
  onApply,
  onChange,
  onReset,
}: CatalogCorrelationsFilterBarProps): React.JSX.Element {
  return (
    <form className="catalog-wb-filter-bar" onSubmit={onApply}>
      <label className="catalog-wb-field">
        <span>Repository ID</span>
        <input
          aria-label="Correlation repository ID"
          list="catalog-corr-repos"
          onChange={(e) => onChange((prev) => ({ ...prev, repositoryId: e.target.value }))}
          placeholder="repository:checkout-service"
          type="text"
          value={draft.repositoryId}
        />
        {knownRepoIds.length > 0 ? (
          <datalist id="catalog-corr-repos">
            {knownRepoIds.map((id) => (
              <option key={id} value={id} />
            ))}
          </datalist>
        ) : null}
      </label>

      <label className="catalog-wb-field">
        <span>Owner ref</span>
        <input
          aria-label="Correlation owner ref"
          onChange={(e) => onChange((prev) => ({ ...prev, ownerRef: e.target.value }))}
          placeholder="group:default/payments-core"
          type="text"
          value={draft.ownerRef}
        />
      </label>

      <label className="catalog-wb-field">
        <span>Service ID</span>
        <input
          aria-label="Correlation service ID"
          onChange={(e) => onChange((prev) => ({ ...prev, serviceId: e.target.value }))}
          placeholder="service:checkout-service"
          type="text"
          value={draft.serviceId}
        />
      </label>

      <label className="catalog-wb-field">
        <span>Workload ID</span>
        <input
          aria-label="Correlation workload ID"
          onChange={(e) => onChange((prev) => ({ ...prev, workloadId: e.target.value }))}
          placeholder="workload:checkout-service"
          type="text"
          value={draft.workloadId}
        />
      </label>

      <label className="catalog-wb-field">
        <span>Entity ref</span>
        <input
          aria-label="Correlation entity ref"
          onChange={(e) => onChange((prev) => ({ ...prev, entityRef: e.target.value }))}
          placeholder="component:default/checkout-service"
          type="text"
          value={draft.entityRef}
        />
      </label>

      <label className="catalog-wb-field">
        <span>Scope ID</span>
        <input
          aria-label="Correlation scope ID"
          onChange={(e) => onChange((prev) => ({ ...prev, scopeId: e.target.value }))}
          placeholder="git:repository:checkout-service"
          type="text"
          value={draft.scopeId}
        />
      </label>

      <label className="catalog-wb-field">
        <span>Provider</span>
        <input
          aria-label="Correlation provider"
          onChange={(e) => onChange((prev) => ({ ...prev, provider: e.target.value }))}
          placeholder="backstage, opslevel"
          type="text"
          value={draft.provider}
        />
      </label>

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
