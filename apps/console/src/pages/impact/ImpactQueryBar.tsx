// pages/impact/ImpactQueryBar.tsx
// /impact query toolbar (#12722). It keeps the aria-labels the feature map and
// route workflow probes drive (Entity type, Entity target, Repository scope,
// Environment, Review impact). The parent keys it on the URL query, so the
// draft resets on navigation without an effect. Target suggestions come from
// the already-loaded console model, so autocomplete costs no request.
import { useState, type FormEvent } from "react";

import {
  IMPACT_DEPTH,
  IMPACT_LIMIT,
  IMPACT_TARGET_KINDS,
  clampParam,
  type ImpactQuery,
} from "./impactQueryState";
import type { ImpactTargetKind } from "../../api/impactReviewTypes";
import type { ConsoleModel } from "../../console/types";

const SUGGESTION_LIMIT = 200;
const TARGET_LIST_ID = "impact-target-suggestions";

export function ImpactQueryBar({
  busy,
  canLoad,
  initial,
  model,
  onSubmit,
}: {
  readonly busy: boolean;
  readonly canLoad: boolean;
  readonly initial: ImpactQuery;
  readonly model: ConsoleModel;
  readonly onSubmit: (query: ImpactQuery) => void;
}): React.JSX.Element {
  const [draft, setDraft] = useState(() => ({
    ...initial,
    depth: String(initial.depth),
    limit: String(initial.limit),
  }));
  const [formError, setFormError] = useState("");
  const suggestions = targetSuggestions(model, draft.kind);

  const submit = (event: FormEvent<HTMLFormElement>): void => {
    event.preventDefault();
    const target = draft.target.trim();
    if (target.length === 0) {
      setFormError("Entity target is required.");
      return;
    }
    setFormError("");
    onSubmit({
      depth: clampParam(draft.depth, IMPACT_DEPTH),
      environment: draft.environment.trim(),
      kind: draft.kind,
      limit: clampParam(draft.limit, IMPACT_LIMIT),
      repoId: draft.repoId.trim(),
      target,
    });
  };

  return (
    <>
      {/* noValidate: depth and limit are clamped on submit, so an out-of-range
          number never blocks the review. */}
      <form className="impact-query" noValidate onSubmit={submit}>
        <label>
          <span>Entity type</span>
          <select
            aria-label="Entity type"
            className="popover-input mono"
            onChange={(event) =>
              setDraft((value) => ({ ...value, kind: event.target.value as ImpactTargetKind }))
            }
            value={draft.kind}
          >
            {IMPACT_TARGET_KINDS.map((kind) => (
              <option key={kind.value} value={kind.value}>
                {kind.label}
              </option>
            ))}
          </select>
        </label>
        <label className="impact-query-target">
          <span>Target</span>
          <input
            aria-label="Entity target"
            autoComplete="off"
            className="popover-input mono"
            list={suggestions.length > 0 ? TARGET_LIST_ID : undefined}
            onChange={(event) => setDraft((value) => ({ ...value, target: event.target.value }))}
            placeholder="catalog-api, repository:r_..., module source"
            value={draft.target}
          />
          {suggestions.length > 0 ? (
            <datalist id={TARGET_LIST_ID}>
              {suggestions.map((name) => (
                <option key={name} value={name} />
              ))}
            </datalist>
          ) : null}
        </label>
        <label>
          <span>Repo scope</span>
          <input
            aria-label="Repository scope"
            className="popover-input mono"
            onChange={(event) => setDraft((value) => ({ ...value, repoId: event.target.value }))}
            placeholder="optional repo_id"
            value={draft.repoId}
          />
        </label>
        <label>
          <span>Environment</span>
          <input
            aria-label="Environment"
            className="popover-input mono"
            onChange={(event) =>
              setDraft((value) => ({ ...value, environment: event.target.value }))
            }
            placeholder="optional"
            value={draft.environment}
          />
        </label>
        <label className="impact-query-bound">
          <span>Depth</span>
          <input
            aria-label="Depth"
            className="popover-input mono"
            inputMode="numeric"
            max={IMPACT_DEPTH.max}
            min={IMPACT_DEPTH.min}
            onChange={(event) => setDraft((value) => ({ ...value, depth: event.target.value }))}
            type="number"
            value={draft.depth}
          />
        </label>
        <label className="impact-query-bound">
          <span>Limit</span>
          <input
            aria-label="Limit"
            className="popover-input mono"
            inputMode="numeric"
            max={IMPACT_LIMIT.max}
            min={IMPACT_LIMIT.min}
            onChange={(event) => setDraft((value) => ({ ...value, limit: event.target.value }))}
            type="number"
            value={draft.limit}
          />
        </label>
        <button className="btn-ghost active" disabled={!canLoad || busy} type="submit">
          {busy ? "Loading..." : "Review impact"}
        </button>
      </form>
      {formError ? <p className="src-err">{formError}</p> : null}
    </>
  );
}

/** Bounded, de-duplicated target names for the selected entity type. */
export function targetSuggestions(model: ConsoleModel, kind: ImpactTargetKind): readonly string[] {
  const names = new Set<string>();
  const add = (value: string | undefined): void => {
    const trimmed = value?.trim() ?? "";
    if (trimmed.length > 0 && names.size < SUGGESTION_LIMIT) names.add(trimmed);
  };
  if (kind === "service" || kind === "workload") {
    for (const service of model.services) add(service.name);
  } else if (kind === "repository") {
    for (const name of Object.values(model.repositoryNames ?? {})) add(name);
    for (const service of model.services) add(service.repo);
  }
  return [...names].sort((left, right) => left.localeCompare(right));
}
