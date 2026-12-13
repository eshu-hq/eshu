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
  readonly onReset: () => void;
}

export function SbomSubjectsFilters({
  draft,
  onApply,
  onChange,
  onRefresh,
  onReset,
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

      <label>
        <span>Repository</span>
        <input
          aria-label="Repository scope filter"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, repositoryId: e.target.value })}
          placeholder="repository:checkout-service"
          type="text"
          value={draft.repositoryId}
        />
      </label>

      <label>
        <span>Service</span>
        <input
          aria-label="Service scope filter"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, serviceId: e.target.value })}
          placeholder="checkout-service"
          type="text"
          value={draft.serviceId}
        />
      </label>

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
