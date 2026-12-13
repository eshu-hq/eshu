// pages/drift/TerraformConfigStateDriftPanel.tsx
// Terraform config-vs-state drift view of the /cloud-drift workbench
// (#12733), lazy-loaded. The tf_* URL keys own the applied query; the form
// edits a draft. Results are keyed by (applied query, retry counter), so a
// new query aborts the old read, resets paging to offset 0, and drops any
// selection. The scope must be a state_snapshot: scope, the same rule the Go
// handler enforces, so the panel says so instead of sending a request that
// can only answer 400.
import { startTransition, useMemo, useState } from "react";
import type { SetURLSearchParams } from "react-router";

import {
  EMPTY_TERRAFORM_FILTERS,
  searchWithTerraformFilters,
  terraformFiltersFromSearch,
  terraformFiltersKey,
} from "./cloudDriftUrlState";
import type { TerraformDriftFilters } from "./cloudDriftUrlState";
import { TerraformDriftResults } from "./TerraformDriftResults";
import type { EshuApiClient } from "../../api/client";
import {
  TERRAFORM_DRIFT_KINDS,
  TERRAFORM_DRIFT_OUTCOMES,
} from "../../api/terraformConfigStateDrift";

export interface TerraformConfigStateDriftPanelProps {
  readonly client: EshuApiClient | undefined;
  /** Demo-mode scope used while the URL carries no tf_scope_id. */
  readonly defaultScopeId: string;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: SetURLSearchParams;
}

export default function TerraformConfigStateDriftPanel({
  client,
  defaultScopeId,
  searchParams,
  setSearchParams,
}: TerraformConfigStateDriftPanelProps): React.JSX.Element {
  const [explicit, setExplicit] = useState(false);
  const [retry, setRetry] = useState(0);
  const applied = useMemo(
    () => terraformFiltersFromSearch(searchParams, explicit ? "" : defaultScopeId),
    [searchParams, explicit, defaultScopeId],
  );
  const appliedKey = terraformFiltersKey(applied);
  const [draft, setDraft] = useState<TerraformDriftFilters>(applied);
  const [draftKey, setDraftKey] = useState(appliedKey);
  if (draftKey !== appliedKey) {
    setDraftKey(appliedKey);
    setDraft(applied);
  }

  const apply = (filters: TerraformDriftFilters, resetDraft = false): void => {
    const next = searchWithTerraformFilters(searchParams, filters);
    // React Router commits the URL in a transition; issuing the flag and
    // retry updates in the same transition makes all three land in one
    // render, so the results never remount once with the old scope.
    startTransition(() => {
      if (resetDraft) {
        setDraft(filters);
        setDraftKey(terraformFiltersKey(filters));
      }
      setExplicit(true);
      setRetry((current) => current + 1);
      if (next.toString() !== searchParams.toString()) setSearchParams(next);
    });
  };

  return (
    <div className="drift-tf">
      <form
        aria-label="Terraform config-state drift query"
        className="drift-tf-form"
        onSubmit={(event) => {
          event.preventDefault();
          apply(draft);
        }}
      >
        <input
          aria-label="State snapshot scope ID"
          className="popover-input mono drift-tf-scope"
          placeholder="state_snapshot:s3:…"
          value={draft.scopeId}
          onChange={(event) => setDraft({ ...draft, scopeId: event.target.value })}
        />
        <input
          aria-label="Resource address"
          className="popover-input mono"
          placeholder="aws_instance.api (optional)"
          value={draft.address}
          onChange={(event) => setDraft({ ...draft, address: event.target.value })}
        />
        <select
          aria-label="Outcome"
          className="popover-input"
          value={draft.outcome}
          onChange={(event) =>
            setDraft({ ...draft, outcome: event.target.value as TerraformDriftFilters["outcome"] })
          }
        >
          <option value="">Any outcome</option>
          {TERRAFORM_DRIFT_OUTCOMES.map((outcome) => (
            <option key={outcome} value={outcome}>
              {outcome}
            </option>
          ))}
        </select>
        <select
          aria-label="Drift kind"
          className="popover-input"
          value={draft.driftKind}
          onChange={(event) =>
            setDraft({
              ...draft,
              driftKind: event.target.value as TerraformDriftFilters["driftKind"],
            })
          }
        >
          <option value="">Any drift kind</option>
          {TERRAFORM_DRIFT_KINDS.map((kind) => (
            <option key={kind} value={kind}>
              {kind}
            </option>
          ))}
        </select>
        <button className="btn-ghost active" type="submit">
          Load config-state drift
        </button>
        <button
          className="btn-ghost"
          type="button"
          onClick={() => apply(EMPTY_TERRAFORM_FILTERS, true)}
        >
          Reset
        </button>
      </form>
      <TerraformDriftResults applied={applied} client={client} key={`${appliedKey}#${retry}`} />
    </div>
  );
}
