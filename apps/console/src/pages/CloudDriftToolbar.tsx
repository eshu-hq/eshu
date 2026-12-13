import type { DriftFilters } from "./CloudDriftQuery";

// Runtime-tab scope form. The GCP project and Azure subscription aliases are
// shown for their provider (or whenever they already carry a value, so a URL
// that set one never hides it). Re-submitting while a load is in flight is
// allowed: it starts a fresh load and aborts the previous one.
export function CloudDriftToolbar({
  draft,
  onDraft,
  onReset,
  onSubmit,
}: {
  readonly draft: DriftFilters;
  readonly onDraft: (filters: DriftFilters) => void;
  readonly onReset: () => void;
  readonly onSubmit: () => void;
}): React.JSX.Element {
  const showProject = draft.provider === "gcp" || draft.projectId !== "";
  const showSubscription = draft.provider === "azure" || draft.subscriptionId !== "";
  return (
    <form
      className="evidence-toolbar drift-toolbar"
      onSubmit={(event) => {
        event.preventDefault();
        onSubmit();
      }}
    >
      <select
        aria-label="Provider filter"
        className="popover-input"
        value={draft.provider}
        onChange={(event) =>
          onDraft({
            ...draft,
            provider: event.target.value as DriftFilters["provider"],
          })
        }
      >
        <option value="">Provider</option>
        <option value="aws">AWS</option>
        <option value="gcp">GCP</option>
        <option value="azure">Azure</option>
      </select>
      <input
        aria-label="Account ID filter"
        className="popover-input mono"
        placeholder="account_id"
        value={draft.accountId}
        onChange={(event) => onDraft({ ...draft, accountId: event.target.value })}
      />
      {showProject ? (
        <input
          aria-label="Project ID filter"
          className="popover-input mono"
          placeholder="project_id"
          value={draft.projectId}
          onChange={(event) => onDraft({ ...draft, projectId: event.target.value })}
        />
      ) : null}
      {showSubscription ? (
        <input
          aria-label="Subscription ID filter"
          className="popover-input mono"
          placeholder="subscription_id"
          value={draft.subscriptionId}
          onChange={(event) => onDraft({ ...draft, subscriptionId: event.target.value })}
        />
      ) : null}
      <input
        aria-label="Region filter"
        className="popover-input mono"
        placeholder="region"
        value={draft.region}
        onChange={(event) => onDraft({ ...draft, region: event.target.value })}
      />
      <input
        aria-label="Scope ID filter"
        className="popover-input mono"
        placeholder="scope_id"
        value={draft.scopeId}
        onChange={(event) => onDraft({ ...draft, scopeId: event.target.value })}
      />
      <button className="btn-ghost active" type="submit">
        Load drift findings
      </button>
      <button className="btn-ghost" type="button" onClick={onReset}>
        Reset
      </button>
    </form>
  );
}
