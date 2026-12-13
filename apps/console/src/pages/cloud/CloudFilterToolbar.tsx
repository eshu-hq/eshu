// pages/cloud/CloudFilterToolbar.tsx
// Unified search and filter toolbar for the Cloud workbench. It edits a local
// draft and applies it on submit; the shell remounts it (key) whenever the
// applied filters change, so the draft always starts from the URL and no
// prop-to-state sync is needed. A 1-2 character search is caught here with an
// inline hint instead of being sent to a server that rejects it with HTTP 400.
import { useState } from "react";

import { EMPTY_CLOUD_FILTERS, parseManagementOrigin } from "./cloudFilters";
import type { CloudFilters } from "./cloudFilters";
import {
  CLOUD_MANAGEMENT_ORIGINS,
  CLOUD_RESOURCE_QUERY_MIN_LENGTH,
  runeLength,
} from "../../api/cloudResources";

type TextField = "provider" | "resourceType" | "region" | "accountId" | "owningRepoId";

const TEXT_FIELDS: ReadonlyArray<{
  readonly field: TextField;
  readonly label: string;
  readonly placeholder: string;
}> = [
  { field: "provider", label: "provider filter", placeholder: "provider (aws)" },
  {
    field: "resourceType",
    label: "resource type filter",
    placeholder: "resource_type (aws_iam_role)",
  },
  { field: "region", label: "region filter", placeholder: "region (us-east-1)" },
  { field: "accountId", label: "account id filter", placeholder: "account_id" },
  { field: "owningRepoId", label: "owning repository filter", placeholder: "owning_repo_id" },
];

export const SHORT_QUERY_HINT = `Enter at least ${CLOUD_RESOURCE_QUERY_MIN_LENGTH} characters to search`;

export function CloudFilterToolbar({
  applied,
  onApply,
}: {
  readonly applied: CloudFilters;
  readonly onApply: (filters: CloudFilters) => void;
}): React.JSX.Element {
  const [draft, setDraft] = useState<CloudFilters>(applied);
  const [shortQuery, setShortQuery] = useState(false);

  const submit = (event: React.FormEvent): void => {
    event.preventDefault();
    const length = runeLength(draft.q.trim());
    if (length > 0 && length < CLOUD_RESOURCE_QUERY_MIN_LENGTH) {
      setShortQuery(true);
      return;
    }
    setShortQuery(false);
    onApply(draft);
  };

  const reset = (): void => {
    setShortQuery(false);
    setDraft(EMPTY_CLOUD_FILTERS);
    onApply(EMPTY_CLOUD_FILTERS);
  };

  return (
    <form
      className="cloud-toolbar"
      role="search"
      aria-label="Cloud resource filters"
      onSubmit={submit}
    >
      <div className="cloud-toolbar-search">
        <input
          className="popover-input"
          type="search"
          placeholder="Search name, id, ARN, type, service, region…"
          aria-label="search cloud resources"
          aria-invalid={shortQuery}
          aria-describedby={shortQuery ? "cloud-search-hint" : undefined}
          value={draft.q}
          onChange={(e) => {
            setShortQuery(false);
            setDraft((f) => ({ ...f, q: e.target.value }));
          }}
        />
        {shortQuery ? (
          <p id="cloud-search-hint" className="cloud-hint" role="alert">
            {SHORT_QUERY_HINT}
          </p>
        ) : null}
      </div>
      <div className="cloud-toolbar-fields">
        {TEXT_FIELDS.map(({ field, label, placeholder }) => (
          <input
            key={field}
            className="popover-input mono"
            placeholder={placeholder}
            aria-label={label}
            value={draft[field]}
            onChange={(e) => setDraft((f) => ({ ...f, [field]: e.target.value }))}
          />
        ))}
        <select
          className="popover-input"
          aria-label="management origin filter"
          value={draft.managementOrigin}
          onChange={(e) =>
            setDraft((f) => ({ ...f, managementOrigin: parseManagementOrigin(e.target.value) }))
          }
        >
          <option value="">All origins</option>
          {CLOUD_MANAGEMENT_ORIGINS.map((origin) => (
            <option key={origin} value={origin}>
              {origin}
            </option>
          ))}
        </select>
        <button type="submit" className="btn-ghost active">
          Apply
        </button>
        <button type="button" className="btn-ghost" onClick={reset}>
          Reset
        </button>
      </div>
    </form>
  );
}
