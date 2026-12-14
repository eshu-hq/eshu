import type { Dispatch, SetStateAction } from "react";

import { FilterInput } from "./ChangedSincePresentation";
import { isBoundedChangedSince, type ChangedSinceFormState } from "./changedSinceQuery";
import { ChangedSinceRepositorySelector } from "./ChangedSinceRepositorySelector";
import type { ChangedSinceMode } from "../api/changedSince";
import type { RepoListItem } from "../api/repoCatalog";

export function ChangedSinceQueryForm({
  busy,
  form,
  hasLiveClient,
  onChange,
  onModeChange,
  onSelectRepository,
  onSubmit,
  repositories,
  selectedRepositoryId,
  showScopeIdInput = false,
  submitLabel = "Load changes",
}: {
  readonly busy: boolean;
  readonly form: ChangedSinceFormState;
  readonly hasLiveClient: boolean;
  readonly onChange: Dispatch<SetStateAction<ChangedSinceFormState>>;
  readonly onModeChange?: (mode: ChangedSinceMode) => void;
  readonly onSelectRepository: (repositoryId: string) => void;
  readonly onSubmit: () => void;
  readonly repositories: readonly RepoListItem[];
  readonly selectedRepositoryId: string;
  readonly showScopeIdInput?: boolean;
  readonly submitLabel?: string;
}): React.JSX.Element {
  return (
    <form
      className="changed-since-query"
      onSubmit={(event) => {
        event.preventDefault();
        onSubmit();
      }}
    >
      <label>
        <span>Mode</span>
        <select
          aria-label="Mode"
          className="popover-input"
          value={form.mode}
          onChange={(event) => {
            const nextMode = event.target.value as ChangedSinceMode;
            if (onModeChange) {
              onModeChange(nextMode);
            } else {
              onChange((current) => ({ ...current, mode: nextMode }));
            }
          }}
        >
          <option value="repository">Repository</option>
          <option value="service">Service</option>
        </select>
      </label>
      {form.mode === "service" ? (
        <>
          <FilterInput
            label="Service ID"
            placeholder="Admitted lineage service_id (e.g. service:checkout-service)"
            title="Admitted service-catalog lineage service_id"
            value={form.serviceId}
            onChange={(value) => onChange((current) => ({ ...current, serviceId: value }))}
          />
          {showScopeIdInput ? (
            <FilterInput
              label="Scope ID"
              placeholder="optional disambiguation scope"
              value={form.scopeId}
              onChange={(value) => onChange((current) => ({ ...current, scopeId: value }))}
            />
          ) : null}
        </>
      ) : (
        <ChangedSinceRepositorySelector
          onChange={onSelectRepository}
          repositories={repositories}
          selectedRepositoryId={selectedRepositoryId}
        />
      )}
      <FilterInput
        label="Since generation"
        value={form.sinceGenerationId}
        onChange={(value) => onChange((current) => ({ ...current, sinceGenerationId: value }))}
      />
      {form.mode === "repository" ? (
        <FilterInput
          label="Since observed at"
          value={form.sinceObservedAt}
          onChange={(value) => onChange((current) => ({ ...current, sinceObservedAt: value }))}
        />
      ) : null}
      <FilterInput
        label="Sample limit"
        value={form.sampleLimit}
        onChange={(value) => onChange((current) => ({ ...current, sampleLimit: value }))}
      />
      <button
        className="btn-ghost active"
        disabled={!hasLiveClient || busy || !isBoundedChangedSince(form)}
        type="submit"
      >
        {busy ? "Loading..." : submitLabel}
      </button>
    </form>
  );
}
