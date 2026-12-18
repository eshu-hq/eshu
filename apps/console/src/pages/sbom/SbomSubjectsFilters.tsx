// pages/sbom/SbomSubjectsFilters.tsx
// Filter and grouping toolbar for Tab 1 (Subjects & Provenance) of the SBOM
// & Attestations Workbench (#12782).

import type { FormEvent } from "react";

import {
  SBOM_ARTIFACT_KIND_OPTIONS,
  SBOM_GROUP_BY_OPTIONS,
  SBOM_STATUS_OPTIONS,
} from "./sbomTabState";
import type { SbomInventoryDimension } from "../../api/sbomWorkbench";
import {
  StudioEntityPicker,
  type StudioEntityOption,
} from "../../components/studio/StudioEntityPicker";

export interface SbomSubjectsFilterDraft {
  readonly artifactKind: string;
  readonly attachmentStatus: string;
  readonly groupBy: SbomInventoryDimension;
  readonly limit: string;
  readonly repositoryId: string;
  readonly serviceId: string;
  readonly syncedKey: string;
}

interface SbomSubjectsFiltersProps {
  readonly draft: SbomSubjectsFilterDraft;
  readonly onApply: (event: FormEvent) => void;
  readonly onChange: (next: SbomSubjectsFilterDraft) => void;
  readonly onRefresh: () => void;
  readonly onRepoQueryChange: (query: string) => void;
  readonly onReset: () => void;
  readonly onServiceQueryChange: (query: string) => void;
  readonly repoOptions: readonly StudioEntityOption[];
  readonly serviceOptions: readonly StudioEntityOption[];
}

export function SbomSubjectsFilters({
  draft,
  onApply,
  onChange,
  onRefresh,
  onRepoQueryChange,
  onReset,
  onServiceQueryChange,
  repoOptions,
  serviceOptions,
}: SbomSubjectsFiltersProps): React.JSX.Element {
  return (
    <form className="sbom-filter-bar" onSubmit={onApply}>
      <label>
        <span>Group by</span>
        <select
          aria-label="Group inventory by"
          className="popover-input"
          onChange={(e) =>
            onChange({ ...draft, groupBy: e.target.value as SbomInventoryDimension })
          }
          value={draft.groupBy}
        >
          {SBOM_GROUP_BY_OPTIONS.map((opt) => (
            <option key={opt.id} value={opt.id}>
              {opt.label}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span>Status</span>
        <select
          aria-label="Attachment status filter"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, attachmentStatus: e.target.value })}
          value={draft.attachmentStatus}
        >
          {SBOM_STATUS_OPTIONS.map((opt) => (
            <option key={opt.value || "all"} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span>Artifact kind</span>
        <select
          aria-label="Artifact kind filter"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, artifactKind: e.target.value })}
          value={draft.artifactKind}
        >
          {SBOM_ARTIFACT_KIND_OPTIONS.map((opt) => (
            <option key={opt.value || "all"} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
      </label>

      <StudioEntityPicker
        allowCustom
        ariaLabel="Repository scope filter"
        label="Repository"
        onChange={(nextValue) => {
          onRepoQueryChange("");
          onChange({ ...draft, repositoryId: nextValue });
        }}
        onQueryChange={onRepoQueryChange}
        options={repoOptions}
        placeholder="Search repositories…"
        value={draft.repositoryId}
      />

      <StudioEntityPicker
        allowCustom
        ariaLabel="Service scope filter"
        label="Service"
        onChange={(nextValue) => {
          onServiceQueryChange("");
          onChange({ ...draft, serviceId: nextValue });
        }}
        onQueryChange={onServiceQueryChange}
        options={serviceOptions}
        placeholder="Search services…"
        value={draft.serviceId}
      />

      <label>
        <span>Page size</span>
        <select
          aria-label="Inventory page size"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, limit: e.target.value })}
          value={draft.limit}
        >
          <option value="25">25</option>
          <option value="50">50</option>
          <option value="100">100</option>
        </select>
      </label>

      <div className="sbom-filter-actions">
        <button className="btn-ghost active" type="submit">
          Apply
        </button>
        <button className="btn-ghost" onClick={onReset} type="button">
          Reset
        </button>
        <button className="btn-ghost" onClick={onRefresh} type="button">
          Refresh
        </button>
      </div>
    </form>
  );
}
