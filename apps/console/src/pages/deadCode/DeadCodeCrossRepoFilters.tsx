// pages/deadCode/DeadCodeCrossRepoFilters.tsx
// Filter bar for Tab 2 (Cross-Repo Liveness) (#12806).

import { useMemo, useState, type FormEvent } from "react";

import { formatCsvParam, parseCsvParam } from "./deadCodeTabState";
import type { CrossRepoEvidenceDetail } from "../../api/deadCodeWorkbench";
import {
  buildRepoPickerOptions,
  resolveExactEntityValue,
  StudioEntityPicker,
  StudioMultiEntityPicker,
} from "../../components/studio";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

export interface CrossRepoDraft {
  readonly consumerRepos: string;
  readonly evidenceDetail: CrossRepoEvidenceDetail;
  readonly excludeDecorators: string;
  readonly language: string;
  readonly limit: number;
  readonly repoId: string;
}

export interface DeadCodeCrossRepoFiltersProps {
  readonly draft: CrossRepoDraft;
  readonly loading: boolean;
  readonly onApply: (event: FormEvent<HTMLFormElement>, repoIdOverride?: string) => void;
  readonly onChange: (patch: Partial<CrossRepoDraft>) => void;
  readonly onReset: () => void;
  readonly repositoryCatalog?: RepositoryCatalogState;
}

export function DeadCodeCrossRepoFilters({
  draft,
  loading,
  onApply,
  onChange,
  onReset,
  repositoryCatalog,
}: DeadCodeCrossRepoFiltersProps): React.JSX.Element {
  const [producerQuery, setProducerQuery] = useState("");
  const repoOptions = useMemo(
    () => buildRepoPickerOptions(repositoryCatalog?.repositories ?? []),
    [repositoryCatalog?.repositories],
  );
  const consumerValues = useMemo(() => parseCsvParam(draft.consumerRepos), [draft.consumerRepos]);

  function handleSubmit(event: FormEvent<HTMLFormElement>): void {
    const trimmed = producerQuery.trim();
    if (trimmed) {
      const resolved = resolveExactEntityValue(trimmed, repoOptions);
      onChange({ repoId: resolved });
      setProducerQuery("");
      onApply(event, resolved);
      return;
    }
    onApply(event);
  }

  return (
    <form className="dead-code-filter-bar dead-code-studio-filter-bar" onSubmit={handleSubmit}>
      <div className="dead-code-picker-span">
        <StudioEntityPicker
          allowCustom
          ariaLabel="Cross-repo producer repository"
          emptyMessage="No matching repositories."
          id="dead-code-cross-producer-picker"
          label="Producer repository"
          onChange={(repoId) => {
            onChange({ repoId });
            setProducerQuery("");
          }}
          onQueryChange={setProducerQuery}
          options={repoOptions}
          placeholder="Search producer repository by name…"
          value={draft.repoId}
        />
      </div>

      <div className="dead-code-picker-span">
        <StudioMultiEntityPicker
          allowCustom
          emptyMessage="No matching repositories."
          id="dead-code-cross-consumers-picker"
          label="Consumer repositories"
          maxItems={50}
          onChange={(values) => onChange({ consumerRepos: formatCsvParam(values) })}
          options={repoOptions}
          placeholder="Optional consumer repositories…"
          values={consumerValues}
        />
      </div>

      <label className="dead-code-filter-field">
        <span>Language</span>
        <input
          aria-label="Cross-repo language filter"
          onChange={(e) => onChange({ language: e.target.value })}
          placeholder="typescript, go, python…"
          type="text"
          value={draft.language}
        />
      </label>

      <label className="dead-code-filter-field">
        <span>Evidence detail</span>
        <select
          aria-label="Cross-repo evidence detail"
          onChange={(e) =>
            onChange({ evidenceDetail: e.target.value === "full" ? "full" : "handles" })
          }
          value={draft.evidenceDetail}
        >
          <option value="handles">Handles (fast)</option>
          <option value="full">Full evidence</option>
        </select>
      </label>

      <label className="dead-code-filter-field">
        <span>Exclude decorators</span>
        <input
          aria-label="Cross-repo exclude decorators"
          onChange={(e) => onChange({ excludeDecorators: e.target.value })}
          placeholder="deprecated, export"
          type="text"
          value={draft.excludeDecorators}
        />
      </label>

      <label className="dead-code-filter-field">
        <span>Page size</span>
        <select
          aria-label="Cross-repo page size"
          onChange={(e) => onChange({ limit: Number(e.target.value) })}
          value={draft.limit}
        >
          <option value={10}>10</option>
          <option value={25}>25</option>
          <option value={50}>50</option>
          <option value={100}>100</option>
        </select>
      </label>

      <div className="dead-code-filter-actions">
        <button className="btn-ghost active" disabled={loading} type="submit">
          Apply filters
        </button>
        <button
          className="btn-ghost"
          disabled={loading}
          onClick={() => {
            setProducerQuery("");
            onReset();
          }}
          type="button"
        >
          Reset
        </button>
      </div>
    </form>
  );
}
