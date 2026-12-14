// pages/deadCode/DeadCodeCrossRepoFilters.tsx
// Filter bar for Tab 2 (Cross-Repo Liveness) (#12806).

import type { FormEvent } from "react";

import type { CrossRepoEvidenceDetail } from "../../api/deadCodeWorkbench";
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
  readonly onApply: (event: FormEvent<HTMLFormElement>) => void;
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
  return (
    <form className="dead-code-filter-bar" onSubmit={onApply}>
      <label className="dead-code-filter-field">
        <span>Producer repository</span>
        <input
          aria-label="Cross-repo producer repository"
          list="dead-code-cross-repo-options"
          onChange={(e) => onChange({ repoId: e.target.value })}
          placeholder="repository:checkout-service"
          type="text"
          value={draft.repoId}
        />
        <datalist id="dead-code-cross-repo-options">
          {(repositoryCatalog?.repositories ?? []).map((repo) => (
            <option key={repo.id} value={repo.id}>
              {repo.name} · {repo.id}
            </option>
          ))}
        </datalist>
      </label>

      <label className="dead-code-filter-field">
        <span>Consumer repos</span>
        <input
          aria-label="Cross-repo consumer repositories"
          onChange={(e) => onChange({ consumerRepos: e.target.value })}
          placeholder="repo1, repo2 (optional)"
          type="text"
          value={draft.consumerRepos}
        />
      </label>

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
        <button className="btn-ghost" disabled={loading} onClick={onReset} type="button">
          Reset
        </button>
      </div>
    </form>
  );
}
