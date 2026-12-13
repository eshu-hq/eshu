import type { FormEvent } from "react";

import type { CicdCorrelationFormState } from "./cicdUrlState";
import { CICD_CORRELATION_OUTCOMES } from "../../api/cicdRunCorrelations";

export function CicdCorrelationFilterForm({
  busy,
  canLoad,
  form,
  onChange,
  onReset,
  onSubmit,
}: {
  readonly busy: boolean;
  readonly canLoad: boolean;
  readonly form: CicdCorrelationFormState;
  readonly onChange: (
    updater: (current: CicdCorrelationFormState) => CicdCorrelationFormState,
  ) => void;
  readonly onReset: () => void;
  readonly onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}): React.JSX.Element {
  const unexpectedOutcome =
    form.outcome.trim().length > 0 &&
    !(CICD_CORRELATION_OUTCOMES as readonly string[]).includes(form.outcome.trim())
      ? form.outcome.trim()
      : null;

  return (
    <form className="cicd-query" onSubmit={onSubmit}>
      <FilterInput
        label="Scope id"
        value={form.scopeId}
        onChange={(value) => onChange((current) => ({ ...current, scopeId: value }))}
      />
      <FilterInput
        className="cicd-query-wide"
        label="Repository id"
        value={form.repositoryId}
        onChange={(value) => onChange((current) => ({ ...current, repositoryId: value }))}
      />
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
        <button className="btn-ghost" disabled={busy} onClick={onReset} type="button">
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
