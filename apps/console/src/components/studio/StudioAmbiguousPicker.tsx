// components/studio/StudioAmbiguousPicker.tsx
// Clickable disambiguation card grid rendered when a service or workload
// lookup returns HTTP 409 / error.code === "ambiguous" with candidate matches.
// Eliminates dead-end "pass the service_id of one candidate" error banners by
// letting end users pick the exact service in one click.

import { shortId } from "./studioFormat";
import type { EshuError } from "../../api/envelope";
import { Badge } from "../atoms";

export interface AmbiguousServiceCandidate {
  readonly environment: string;
  readonly kind: string;
  readonly legacyId: boolean;
  readonly repoId: string;
  readonly repoName: string;
  readonly serviceId: string;
  readonly serviceName: string;
}

export interface AmbiguousServicePayload {
  readonly candidates: readonly AmbiguousServiceCandidate[];
  readonly selector: string;
  readonly truncated: boolean;
}

function asString(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function parseCandidate(raw: unknown): AmbiguousServiceCandidate | null {
  if (typeof raw !== "object" || raw === null) return null;
  const record = raw as Readonly<Record<string, unknown>>;
  const nextSelector =
    typeof record.next_selector === "object" && record.next_selector !== null
      ? (record.next_selector as Readonly<Record<string, unknown>>)
      : null;
  const serviceId =
    asString(record.service_id) || asString(nextSelector?.value) || asString(record.id);
  if (serviceId.length === 0) return null;
  const serviceName = asString(record.service_name) || asString(record.name) || serviceId;
  return {
    environment: asString(record.environment),
    kind: asString(record.kind),
    legacyId: record.legacy_id === true,
    repoId: asString(record.repo_id),
    repoName: asString(record.repo_name),
    serviceId,
    serviceName,
  };
}

// parseAmbiguousServiceError extracts structured disambiguation candidates from
// an Eshu 409/ambiguous error envelope. Returns null for any non-ambiguous
// error so callers fall back cleanly to their standard error banner.
export function parseAmbiguousServiceError(
  error: EshuError | null | undefined,
  fallbackSelector = "",
): AmbiguousServicePayload | null {
  if (error === null || error === undefined) return null;
  const isAmbiguous =
    error.code === "ambiguous" ||
    (error.details !== undefined && asString(error.details.status) === "ambiguous");
  if (!isAmbiguous) return null;
  const details = error.details ?? {};
  const rawCandidates = Array.isArray(details.candidates) ? details.candidates : [];
  const seen = new Set<string>();
  const candidates: AmbiguousServiceCandidate[] = [];
  for (const raw of rawCandidates) {
    const parsed = parseCandidate(raw);
    if (parsed === null || seen.has(parsed.serviceId)) continue;
    seen.add(parsed.serviceId);
    candidates.push(parsed);
  }
  return {
    candidates,
    selector: asString(details.selector) || fallbackSelector.trim(),
    truncated: details.truncated === true,
  };
}

export interface StudioAmbiguousPickerProps {
  readonly candidates: readonly AmbiguousServiceCandidate[];
  readonly noun?: string;
  readonly onRetry?: () => void;
  readonly onSelect: (candidate: AmbiguousServiceCandidate) => void;
  readonly selector: string;
  readonly truncated?: boolean;
}

export function StudioAmbiguousPicker({
  candidates,
  noun = "services",
  onRetry,
  onSelect,
  selector,
  truncated = false,
}: StudioAmbiguousPickerProps): React.JSX.Element {
  const heading = selector
    ? `Multiple ${noun} match “${selector}”`
    : `Multiple matching ${noun} found`;
  return (
    <section
      aria-label={`Choose one of the matching ${noun}`}
      className="studio-ambiguous-panel"
      data-testid="studio-ambiguous-picker"
    >
      <div className="studio-ambiguous-head">
        <div>
          <strong className="studio-ambiguous-title">{heading}</strong>
          <p className="studio-ambiguous-sub">
            {candidates.length > 0
              ? truncated
                ? `Showing the first ${candidates.length} matches. Choose the one you want to inspect.`
                : `Choose the specific match you want to inspect.`
              : "Pick a specific repository or narrow your search to disambiguate."}
          </p>
        </div>
        {onRetry !== undefined ? (
          <button className="btn ghost" onClick={onRetry} type="button">
            Retry
          </button>
        ) : null}
      </div>

      {candidates.length > 0 ? (
        <div className="studio-ambiguous-grid" role="list">
          {candidates.map((candidate) => (
            <button
              className="studio-ambiguous-card"
              data-candidate-id={candidate.serviceId}
              key={candidate.serviceId}
              onClick={() => onSelect(candidate)}
              role="listitem"
              type="button"
            >
              <span className="studio-ambiguous-card-top">
                <span className="studio-ambiguous-card-name">{candidate.serviceName}</span>
                <span aria-hidden="true" className="studio-ambiguous-card-arrow">
                  →
                </span>
              </span>
              <span className="studio-ambiguous-card-badges">
                {candidate.repoName || candidate.repoId ? (
                  <Badge tone="teal">{candidate.repoName || shortId(candidate.repoId)}</Badge>
                ) : null}
                {candidate.environment ? (
                  <Badge tone="violet">{candidate.environment}</Badge>
                ) : null}
                {candidate.kind ? <Badge tone="neutral">{candidate.kind}</Badge> : null}
                {candidate.legacyId ? <Badge tone="warn">legacy id</Badge> : null}
              </span>
              <span className="studio-ambiguous-card-id mono" title={candidate.serviceId}>
                {shortId(candidate.serviceId)}
              </span>
            </button>
          ))}
        </div>
      ) : null}
    </section>
  );
}
