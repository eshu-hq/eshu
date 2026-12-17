// pages/findings/FindingsSecretScanningFilters.tsx
// Filter bar for Tab 4 (Secret Scanning) over
// GET /api/v0/supply-chain/secret-scanning/alerts (#12791).

import { useMemo, useState, type FormEvent } from "react";

import {
  buildRepoPickerOptions,
  resolveExactEntityValue,
  StudioEntityPicker,
} from "../../components/studio";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

export interface SecretScanDraft {
  readonly limit: string;
  readonly provider: string;
  readonly repositoryId: string;
  readonly resolution: string;
  readonly scopeId: string;
  readonly secretType: string;
  readonly state: string;
  readonly syncedKey: string;
  readonly validity: string;
}

interface FindingsSecretScanningFiltersProps {
  readonly draft: SecretScanDraft;
  readonly onChange: (next: SecretScanDraft) => void;
  readonly onReset: () => void;
  readonly onSubmit: (event: FormEvent, repoIdOverride?: string) => void;
  readonly repositoryCatalog?: RepositoryCatalogState;
}

export function FindingsSecretScanningFilters({
  draft,
  onChange,
  onReset,
  onSubmit,
  repositoryCatalog,
}: FindingsSecretScanningFiltersProps): React.JSX.Element {
  const [repoQuery, setRepoQuery] = useState("");
  const [prevScope, setPrevScope] = useState(draft.syncedKey);
  if (prevScope !== draft.syncedKey) {
    setPrevScope(draft.syncedKey);
    setRepoQuery("");
  }
  const repoOptions = useMemo(
    () => buildRepoPickerOptions(repositoryCatalog?.repositories ?? []),
    [repositoryCatalog?.repositories],
  );

  function handleSubmit(event: FormEvent): void {
    const trimmed = repoQuery.trim();
    if (trimmed) {
      const resolved = resolveExactEntityValue(trimmed, repoOptions);
      onChange({ ...draft, repositoryId: resolved });
      setRepoQuery("");
      onSubmit(event, resolved);
      return;
    }
    onSubmit(event);
  }

  return (
    <form className="findings-filter-bar" onSubmit={handleSubmit}>
      <div className="findings-picker-span">
        <StudioEntityPicker
          allowCustom
          emptyMessage="Type a repository name or canonical ID."
          id="findings-secret-repo-picker"
          key={draft.syncedKey}
          label="Repository"
          onChange={(repositoryId) => {
            onChange({ ...draft, repositoryId });
            setRepoQuery("");
          }}
          onQueryChange={setRepoQuery}
          options={repoOptions}
          placeholder="Search repository by name…"
          value={draft.repositoryId}
        />
      </div>
      <label>
        <span>State</span>
        <select
          aria-label="Secret scanning state"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, state: e.target.value })}
          value={draft.state}
        >
          <option value="">All states</option>
          <option value="open">open</option>
          <option value="resolved">resolved</option>
        </select>
      </label>
      <label>
        <span>Secret type</span>
        <input
          aria-label="Secret scanning secret type"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, secretType: e.target.value })}
          placeholder="aws_access_key_id"
          type="text"
          value={draft.secretType}
        />
      </label>
      <label>
        <span>Validity</span>
        <select
          aria-label="Secret scanning validity"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, validity: e.target.value })}
          value={draft.validity}
        >
          <option value="">All validities</option>
          <option value="active">active</option>
          <option value="inactive">inactive</option>
          <option value="unknown">unknown</option>
        </select>
      </label>
      <label>
        <span>Resolution</span>
        <input
          aria-label="Secret scanning resolution"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, resolution: e.target.value })}
          placeholder="revoked, false_positive"
          type="text"
          value={draft.resolution}
        />
      </label>
      <label>
        <span>Provider</span>
        <input
          aria-label="Secret scanning provider"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, provider: e.target.value })}
          placeholder="github"
          type="text"
          value={draft.provider}
        />
      </label>
      <label>
        <span>Scope ID</span>
        <input
          aria-label="Secret scanning scope ID"
          className="popover-input"
          onChange={(e) => onChange({ ...draft, scopeId: e.target.value })}
          placeholder="scope:..."
          type="text"
          value={draft.scopeId}
        />
      </label>
      <label>
        <span>Page size</span>
        <select
          aria-label="Secret scanning page size"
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
        <button className="btn-ghost active" type="submit">
          Apply
        </button>
        <button
          className="btn-ghost"
          onClick={() => {
            setRepoQuery("");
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
