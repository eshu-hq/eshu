// pages/findings/FindingsCloudFilters.tsx
// Filter bar for Tab 2 (Cloud Security Findings) over GET /api/v0/security/findings (#12791).

import type { FormEvent } from "react";

import {
  CLOUD_SEVERITY_OPTIONS,
  CLOUD_SORT_OPTIONS,
  CLOUD_STATUS_OPTIONS,
} from "./findingsTabState";

export interface CloudFindingsDraft {
  readonly accountId: string;
  readonly category: string;
  readonly dedupedOnly: boolean;
  readonly exploitAvailable: boolean;
  readonly findingType: string;
  readonly fixAvailable: boolean;
  readonly limit: string;
  readonly query: string;
  readonly region: string;
  readonly resource: string;
  readonly severity: string;
  readonly sort: string;
  readonly sourceService: string;
  readonly status: string;
  readonly syncedKey: string;
}

interface FindingsCloudFiltersProps {
  readonly draft: CloudFindingsDraft;
  readonly onChange: (next: CloudFindingsDraft) => void;
  readonly onReset: () => void;
  readonly onSubmit: (event: FormEvent) => void;
}

export function FindingsCloudFilters({
  draft,
  onChange,
  onReset,
  onSubmit,
}: FindingsCloudFiltersProps): React.JSX.Element {
  return (
    <form className="findings-filter-bar" onSubmit={onSubmit}>
      <label>
        <span>Search</span>
        <input
          aria-label="Cloud findings search"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, query: e.target.value })}
          placeholder="Title, CVE, account…"
          type="text"
          value={draft.query}
        />
      </label>
      <label>
        <span>Severity</span>
        <select
          aria-label="Cloud finding severity"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, severity: e.target.value })}
          value={draft.severity}
        >
          {CLOUD_SEVERITY_OPTIONS.map((opt) => (
            <option key={opt.value || "all"} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span>Status</span>
        <select
          aria-label="Cloud finding status"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, status: e.target.value })}
          value={draft.status}
        >
          {CLOUD_STATUS_OPTIONS.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span>Source service</span>
        <input
          aria-label="Cloud finding source service"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, sourceService: e.target.value })}
          placeholder="guardduty, inspector2, securityhub"
          type="text"
          value={draft.sourceService}
        />
      </label>
      <label>
        <span>Account ID</span>
        <input
          aria-label="Cloud finding account ID"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, accountId: e.target.value })}
          placeholder="111111111111"
          type="text"
          value={draft.accountId}
        />
      </label>
      <label>
        <span>Region</span>
        <input
          aria-label="Cloud finding region"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, region: e.target.value })}
          placeholder="us-east-1"
          type="text"
          value={draft.region}
        />
      </label>
      <label>
        <span>Category</span>
        <input
          aria-label="Cloud finding category"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, category: e.target.value })}
          placeholder="vulnerability, network_exposure"
          type="text"
          value={draft.category}
        />
      </label>
      <label>
        <span>Finding type</span>
        <input
          aria-label="Cloud finding type"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, findingType: e.target.value })}
          placeholder="PACKAGE_VULNERABILITY"
          type="text"
          value={draft.findingType}
        />
      </label>
      <label>
        <span>Resource</span>
        <input
          aria-label="Cloud finding resource"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, resource: e.target.value })}
          placeholder="UID, resource ID, or ARN"
          type="text"
          value={draft.resource}
        />
      </label>
      <label>
        <span>Sort</span>
        <select
          aria-label="Cloud findings sort"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, sort: e.target.value })}
          value={draft.sort}
        >
          {CLOUD_SORT_OPTIONS.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span>Page size</span>
        <select
          aria-label="Cloud findings page size"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, limit: e.target.value })}
          value={draft.limit}
        >
          <option value="25">25</option>
          <option value="50">50</option>
          <option value="100">100</option>
        </select>
      </label>
      <div className="findings-filter-actions">
        <label className="findings-check">
          <input
            checked={draft.exploitAvailable}
            onChange={(e) => onChange({ ...draft, exploitAvailable: e.target.checked })}
            type="checkbox"
          />
          <span>Exploit available</span>
        </label>
        <label className="findings-check">
          <input
            checked={draft.fixAvailable}
            onChange={(e) => onChange({ ...draft, fixAvailable: e.target.checked })}
            type="checkbox"
          />
          <span>Fix available</span>
        </label>
        <label className="findings-check">
          <input
            checked={draft.dedupedOnly}
            onChange={(e) => onChange({ ...draft, dedupedOnly: e.target.checked })}
            type="checkbox"
          />
          <span>Cross-tool deduped only</span>
        </label>
        <button className="btn-ghost active" type="submit">
          Apply
        </button>
        <button className="btn-ghost" onClick={onReset} type="button">
          Reset
        </button>
      </div>
    </form>
  );
}
