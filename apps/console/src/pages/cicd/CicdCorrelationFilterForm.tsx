import { useMemo, useState } from "react";

import type { CicdCorrelationFormState } from "./cicdUrlState";
import { CICD_CORRELATION_OUTCOMES } from "../../api/cicdRunCorrelations";
import type { RepoListItem } from "../../api/repoCatalog";
import {
  buildRepoPickerOptions,
  resolveExactEntityValue,
  StudioEntityPicker,
} from "../../components/studio";

export function CicdCorrelationFilterForm({
  busy,
  canLoad,
  form,
  onChange,
  onReset,
  onSubmit,
  repositories = [],
}: {
  readonly busy: boolean;
  readonly canLoad: boolean;
  readonly form: CicdCorrelationFormState;
  readonly onChange: (
    updater: (current: CicdCorrelationFormState) => CicdCorrelationFormState,
  ) => void;
  readonly onReset: () => void;
  readonly onSubmit: (nextForm: CicdCorrelationFormState) => void;
  readonly repositories?: readonly RepoListItem[];
}): React.JSX.Element {
  const [repoQuery, setRepoQuery] = useState("");
  const repoOptions = useMemo(() => buildRepoPickerOptions(repositories), [repositories]);
  const unexpectedOutcome =
    form.outcome.trim().length > 0 &&
    !(CICD_CORRELATION_OUTCOMES as readonly string[]).includes(form.outcome.trim())
      ? form.outcome.trim()
      : null;

  return (
    <form
      className="cicd-query"
      onSubmit={(event) => {
        event.preventDefault();
        const repositoryId = resolveExactEntityValue(
          repoQuery.trim() || form.repositoryId.trim(),
          repoOptions,
        );
        setRepoQuery("");
        const nextForm = repositoryId === form.repositoryId ? form : { ...form, repositoryId };
        if (repositoryId !== form.repositoryId) {
          onChange((current) => ({ ...current, repositoryId }));
        }
        onSubmit(nextForm);
      }}
    >
      <FilterInput
        label="Scope id"
        value={form.scopeId}
        onChange={(value) => onChange((current) => ({ ...current, scopeId: value }))}
      />
      <div className="cicd-query-wide cicd-picker-field">
        <span>Repository</span>
        <StudioEntityPicker
          allowCustom
          ariaLabel="Repository id"
          hideLabel
          label="Repository"
          onChange={(repositoryId) => {
            setRepoQuery("");
            onChange((current) => ({ ...current, repositoryId }));
          }}
          onQueryChange={setRepoQuery}
          options={repoOptions}
          placeholder="Search repository by name or ID..."
          value={form.repositoryId}
        />
      </div>
      <FilterInput
        label="Commit sha"
        value={form.commitSha}
        onChange={(value) => onChange((current) => ({ ...current, commitSha: value }))}
      />
      <FilterInput
        label="Provider"
        value={form.provider}
        onChange={(value) => onChange((current) => ({ ...current, provider: value }))}
      />
      <FilterInput
        label="Provider run id"
        value={form.providerRunId}
        onChange={(value) => onChange((current) => ({ ...current, providerRunId: value }))}
      />
      <FilterInput
        className="cicd-query-wide"
        label="Artifact digest"
        value={form.artifactDigest}
        onChange={(value) => onChange((current) => ({ ...current, artifactDigest: value }))}
      />
      <FilterInput
        className="cicd-query-wide"
        label="Image ref"
        value={form.imageRef}
        onChange={(value) => onChange((current) => ({ ...current, imageRef: value }))}
      />
      <FilterInput
        label="Environment"
        value={form.environment}
        onChange={(value) => onChange((current) => ({ ...current, environment: value }))}
      />
      <label>
        <span>Outcome</span>
        <select
          aria-label="Outcome"
          className="popover-input mono"
          onChange={(event) => onChange((current) => ({ ...current, outcome: event.target.value }))}
          value={form.outcome}
        >
          <option value="">All outcomes</option>
          {CICD_CORRELATION_OUTCOMES.map((outcome) => (
            <option key={outcome} value={outcome}>
              {outcome}
            </option>
          ))}
          {unexpectedOutcome !== null ? (
            <option value={unexpectedOutcome}>{unexpectedOutcome}</option>
          ) : null}
        </select>
      </label>
      <FilterInput
        label="Limit"
        value={form.limit}
        onChange={(value) => onChange((current) => ({ ...current, limit: value }))}
      />
      <div className="cicd-query-actions">
        <button className="btn-ghost active" disabled={!canLoad || busy} type="submit">
          {busy ? "Loading..." : "Review runs"}
        </button>
        <button
          className="btn-ghost"
          disabled={busy}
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

function FilterInput({
  className,
  label,
  onChange,
  value,
}: {
  readonly className?: string;
  readonly label: string;
  readonly onChange: (value: string) => void;
  readonly value: string;
}): React.JSX.Element {
  return (
    <label className={className}>
      <span>{label}</span>
      <input
        aria-label={label}
        className="popover-input mono"
        onChange={(event) => onChange(event.target.value)}
        placeholder="optional"
        value={value}
      />
    </label>
  );
}
