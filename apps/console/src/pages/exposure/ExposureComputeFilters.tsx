// pages/exposure/ExposureComputeFilters.tsx
// Filter bar for Tab 2 (Compute Exposure Posture) over
// GET /api/v0/security/compute-posture and /summary (#12795).

import type { FormEvent } from "react";

import { COMPUTE_POSTURE_ENVS, COMPUTE_POSTURE_SCAN_STATUSES } from "../../api/exposureWorkbench";

export interface ComputeFilterDraft {
  readonly accountId: string;
  readonly env: string;
  readonly eolOnly: boolean;
  readonly exposureTier: string;
  readonly fixAvailable: "" | "true" | "false";
  readonly hasPublicExploit: "" | "true" | "false";
  readonly imageDigest: string;
  readonly limit: number;
  readonly platform: string;
  readonly region: string;
  readonly resourceType: string;
  readonly scanStatus: string;
}

interface ExposureComputeFiltersProps {
  readonly draft: ComputeFilterDraft;
  readonly hasActiveFilters: boolean;
  readonly onApply: (event: FormEvent<HTMLFormElement>) => void;
  readonly onChange: (patch: Partial<ComputeFilterDraft>) => void;
  readonly onReset: () => void;
}

export function ExposureComputeFilters({
  draft,
  hasActiveFilters,
  onApply,
  onChange,
  onReset,
}: ExposureComputeFiltersProps): React.JSX.Element {
  return (
    <form className="exposure-filter-bar" onSubmit={onApply}>
      <label className="exposure-filter-field">
        <span>Env</span>
        <select
          aria-label="Compute environment"
          onChange={(e) => onChange({ env: e.target.value })}
          value={draft.env}
        >
          <option value="">All envs</option>
          {COMPUTE_POSTURE_ENVS.map((env) => (
            <option key={env} value={env}>
              {env}
            </option>
          ))}
        </select>
      </label>

      <label className="exposure-filter-field">
        <span>Exposure tier</span>
        <input
          aria-label="Exposure tier filter"
          onChange={(e) => onChange({ exposureTier: e.target.value })}
          placeholder="PUBLIC_DIRECT, PUBLIC_VIA_EDGE…"
          type="text"
          value={draft.exposureTier}
        />
      </label>

      <label className="exposure-filter-field">
        <span>Platform</span>
        <input
          aria-label="Platform filter"
          onChange={(e) => onChange({ platform: e.target.value })}
          placeholder="AMAZON_LINUX_2, ALPINE…"
          type="text"
          value={draft.platform}
        />
      </label>

      <label className="exposure-filter-field">
        <span>Resource type</span>
        <input
          aria-label="Resource type filter"
          onChange={(e) => onChange({ resourceType: e.target.value })}
          placeholder="AWS_EC2_INSTANCE…"
          type="text"
          value={draft.resourceType}
        />
      </label>

      <label className="exposure-filter-field">
        <span>Account ID</span>
        <input
          aria-label="Compute account ID"
          onChange={(e) => onChange({ accountId: e.target.value })}
          placeholder="111122223333"
          type="text"
          value={draft.accountId}
        />
      </label>

      <label className="exposure-filter-field">
        <span>Region</span>
        <input
          aria-label="Compute region"
          onChange={(e) => onChange({ region: e.target.value })}
          placeholder="us-east-1"
          type="text"
          value={draft.region}
        />
      </label>

      <label className="exposure-filter-field">
        <span>Scan status</span>
        <select
          aria-label="Scan status"
          onChange={(e) => onChange({ scanStatus: e.target.value })}
          value={draft.scanStatus}
        >
          <option value="">All statuses</option>
          {COMPUTE_POSTURE_SCAN_STATUSES.map((st) => (
            <option key={st} value={st}>
              {st}
            </option>
          ))}
        </select>
      </label>

      <label className="exposure-filter-field">
        <span>Public exploit</span>
        <select
          aria-label="Public exploit filter"
          onChange={(e) => onChange({ hasPublicExploit: e.target.value as "" | "true" | "false" })}
          value={draft.hasPublicExploit}
        >
          <option value="">Any</option>
          <option value="true">Has exploit</option>
          <option value="false">No exploit</option>
        </select>
      </label>

      <label className="exposure-filter-field">
        <span>Fix available</span>
        <select
          aria-label="Fix available filter"
          onChange={(e) => onChange({ fixAvailable: e.target.value as "" | "true" | "false" })}
          value={draft.fixAvailable}
        >
          <option value="">Any</option>
          <option value="true">Fix available</option>
          <option value="false">No fix yet</option>
        </select>
      </label>

      <label className="exposure-filter-field">
        <span>Image digest</span>
        <input
          aria-label="Image digest filter"
          onChange={(e) => onChange({ imageDigest: e.target.value })}
          placeholder="sha256:…"
          type="text"
          value={draft.imageDigest}
        />
      </label>

      <label className="exposure-filter-field exposure-checkbox-field">
        <span>EOL only</span>
        <input
          aria-label="EOL only"
          checked={draft.eolOnly}
          onChange={(e) => onChange({ eolOnly: e.target.checked })}
          type="checkbox"
        />
      </label>

      <label className="exposure-filter-field">
        <span>Page size</span>
        <select
          aria-label="Compute page size"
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
