// pages/exposure/ExposureCloudflareEdgeFilters.tsx
// Filter bar for Tab 4 (Cloudflare Edge) over GET /api/v0/security/edge/cloudflare (#12795).

import type { FormEvent } from "react";

import { CLOUDFLARE_BYPASS_STATES, type CloudflareEdgeSection } from "../../api/exposureWorkbench";

export interface EdgeDraft {
  readonly accountId: string;
  readonly limit: number;
  readonly originBypassRisk: "" | "true" | "false";
  readonly originBypassState: string;
  readonly proxied: "" | "true" | "false";
  readonly query: string;
  readonly section: CloudflareEdgeSection;
}

interface ExposureCloudflareEdgeFiltersProps {
  readonly draft: EdgeDraft;
  readonly hasActiveFilters: boolean;
  readonly onApply: (event: FormEvent<HTMLFormElement>) => void;
  readonly onChange: (patch: Partial<EdgeDraft>) => void;
  readonly onReset: () => void;
}

export function ExposureCloudflareEdgeFilters({
  draft,
  hasActiveFilters,
  onApply,
  onChange,
  onReset,
}: ExposureCloudflareEdgeFiltersProps): React.JSX.Element {
  return (
    <form className="exposure-filter-bar" onSubmit={onApply}>
      <label className="exposure-filter-field">
        <span>Bypass state</span>
        <select
          aria-label="Origin bypass state"
          onChange={(e) => onChange({ originBypassState: e.target.value })}
          value={draft.originBypassState}
        >
          <option value="">All states</option>
          {CLOUDFLARE_BYPASS_STATES.map((st) => (
            <option key={st} value={st}>
              {st}
            </option>
          ))}
        </select>
      </label>

      <label className="exposure-filter-field">
        <span>Proxied</span>
        <select
          aria-label="Cloudflare proxied filter"
          onChange={(e) => onChange({ proxied: e.target.value as "" | "true" | "false" })}
          value={draft.proxied}
        >
          <option value="">Any</option>
          <option value="true">Proxied</option>
          <option value="false">Direct</option>
        </select>
      </label>

      <label className="exposure-filter-field">
        <span>Bypass risk</span>
        <select
          aria-label="Origin bypass risk filter"
          onChange={(e) => onChange({ originBypassRisk: e.target.value as "" | "true" | "false" })}
          value={draft.originBypassRisk}
        >
          <option value="">Any</option>
          <option value="true">Risk only</option>
          <option value="false">No risk</option>
        </select>
      </label>

      <label className="exposure-filter-field">
        <span>Account ID</span>
        <input
          aria-label="Cloudflare account ID"
          onChange={(e) => onChange({ accountId: e.target.value })}
          placeholder="cf-acct-…"
          type="text"
          value={draft.accountId}
        />
      </label>

      <label className="exposure-filter-field">
        <span>Search DNS</span>
        <input
          aria-label="Cloudflare DNS search"
          onChange={(e) => onChange({ query: e.target.value })}
          placeholder="Hostname, resource ID, UID"
          type="text"
          value={draft.query}
        />
      </label>

      <label className="exposure-filter-field">
        <span>Page size</span>
        <select
          aria-label="Cloudflare page size"
          onChange={(e) => onChange({ limit: Number(e.target.value) })}
          value={draft.limit}
        >
          <option value={10}>10</option>
          <option value={25}>25</option>
          <option value={50}>50</option>
          <option value={100}>100</option>
        </select>
      </label>

      <div className="exposure-filter-actions">
        <button className="btn-ghost active" type="submit">
          Apply filters
        </button>
        {hasActiveFilters ? (
          <button className="btn-ghost" onClick={onReset} type="button">
            Reset
          </button>
        ) : null}
      </div>
    </form>
  );
}
