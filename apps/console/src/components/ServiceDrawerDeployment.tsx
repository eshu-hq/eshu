// components/ServiceDrawerDeployment.tsx
// "Where it's deployed", "Deployment & IaC references", and the partial-read
// notice for the service drawer. Presentational: it renders what the spotlight
// loader reported and links IaC files to the repository source viewer.
import { useState } from "react";
import { Link } from "react-router";

import { Badge } from "./atoms";
import { deployedTargetKey, iacReferenceKey } from "../api/eshuService";
import type { DeployedTarget, IacFamily, IacReference, ServiceSpotlight } from "../api/eshuService";

const COLLAPSED_ROWS = 8;

const PLATFORM_LABELS: Readonly<Record<string, string>> = {
  eks: "EKS",
  ecs: "ECS",
  k8s: "Kubernetes",
  kubernetes: "Kubernetes",
  lambda: "Lambda",
  fargate: "Fargate",
  ec2: "EC2",
};

export function platformKindLabel(kind: string): string {
  const key = kind.trim().toLowerCase();
  return PLATFORM_LABELS[key] ?? (key ? key.charAt(0).toUpperCase() + key.slice(1) : "");
}

export function sourceHref(repoId: string, filePath?: string): string {
  const base = `/repositories/${encodeURIComponent(repoId)}/source`;
  return filePath ? `${base}?path=${encodeURIComponent(filePath)}` : base;
}

function describeLimitation(reason: string): string {
  return reason.includes(" ") ? reason : reason.replace(/_/g, " ");
}

function TargetRow({ target }: { readonly target: DeployedTarget }): React.JSX.Element {
  const kindLabels = [
    ...new Set(target.platformKinds.map(platformKindLabel).filter((label) => label.length > 0)),
  ];
  const hasPlatform = kindLabels.length > 0 || target.platformNames.length > 0;
  return (
    <li className="sd-target">
      <div className="sd-target-head">
        {target.environments.map((environment) => (
          <span className="dep-chip" key={environment}>
            {environment}
          </span>
        ))}
        {kindLabels.map((label) => (
          <Badge key={label} tone="teal">
            {label}
          </Badge>
        ))}
        {target.platformNames.length > 0 ? (
          <span className="sd-target-name mono">{target.platformNames.join(", ")}</span>
        ) : null}
        {!hasPlatform ? <span className="t-mut sd-note">No platform record</span> : null}
        <span className="t-mut sd-note">{target.basis === "lane" ? "story lane" : "runtime"}</span>
      </div>
      {target.provenance.length > 0 ? (
        <div className="sd-target-meta">
          {target.provenance.map((label) => (
            <Badge key={label} tone="neutral">
              {label}
            </Badge>
          ))}
        </div>
      ) : null}
    </li>
  );
}

export function DeployedSection({ spot }: { readonly spot: ServiceSpotlight }): React.JSX.Element {
  const covered = new Set(spot.deployedTargets.flatMap((target) => target.environments));
  const extraEnvironments = spot.environments.filter((environment) => !covered.has(environment));
  return (
    <section aria-label="Where it's deployed">
      <div className="section-label">Where it&apos;s deployed</div>
      {spot.deployedTargets.length > 0 ? (
        <ul className="plain-list sd-list">
          {spot.deployedTargets.map((target) => (
            <TargetRow key={deployedTargetKey(target)} target={target} />
          ))}
        </ul>
      ) : (
        <p className="empty sd-empty">No runtime deployment targets indexed.</p>
      )}
      {extraEnvironments.length > 0 ? (
        <div className="row wrap sd-env-row">
          <span className="t-mut sd-note">
            {spot.deployedTargets.length > 0 ? "Also reported in" : "Environments"}
          </span>
          {extraEnvironments.map((environment) => (
            <span className="dep-chip" key={environment}>
              {environment}
            </span>
          ))}
        </div>
      ) : null}
    </section>
  );
}

function IacRow({
  reference,
  ownRepoId,
  onClose,
}: {
  readonly reference: IacReference;
  readonly ownRepoId: string;
  readonly onClose: () => void;
}): React.JSX.Element {
  const crossRepo = reference.repoId !== "" && reference.repoId !== ownRepoId;
  return (
    <li className="sd-iac">
      <div className="sd-iac-head">
        <Badge tone="violet">{reference.family}</Badge>
        <strong className="sd-iac-name">{reference.name || "unnamed"}</strong>
        {reference.detail ? <span className="t-mut sd-note mono">{reference.detail}</span> : null}
        {crossRepo ? (
          <span className="t-mut sd-note">in {reference.repoName || reference.repoId}</span>
        ) : null}
      </div>
      {reference.filePath ? (
        reference.repoId ? (
          <Link
            className="sd-link sd-path mono"
            to={sourceHref(reference.repoId, reference.filePath)}
            onClick={onClose}
          >
            {reference.filePath}
          </Link>
        ) : (
          <span className="t-mut sd-path mono">{reference.filePath}</span>
        )
      ) : null}
    </li>
  );
}

export function IacSection({
  spot,
  onClose,
}: {
  readonly spot: ServiceSpotlight;
  readonly onClose: () => void;
}): React.JSX.Element {
  const [family, setFamily] = useState<IacFamily | null>(null);
  const [expanded, setExpanded] = useState(false);
  const counts = new Map<IacFamily, number>();
  for (const reference of spot.iacReferences) {
    counts.set(reference.family, (counts.get(reference.family) ?? 0) + 1);
  }
  const filtered = family
    ? spot.iacReferences.filter((reference) => reference.family === family)
    : spot.iacReferences;
  const visible = expanded ? filtered : filtered.slice(0, COLLAPSED_ROWS);
  return (
    <section aria-label="Deployment and IaC references">
      <div className="section-label">Deployment &amp; IaC references</div>
      {spot.iacReferences.length === 0 ? (
        <p className="empty sd-empty">No IaC or deployment config references indexed.</p>
      ) : (
        <>
          <div className="row wrap sd-families" role="group" aria-label="Filter by tool">
            {[...counts.entries()].map(([name, count]) => (
              <button
                key={name}
                type="button"
                className={`btn-ghost sd-family${family === name ? " active" : ""}`}
                aria-pressed={family === name}
                onClick={() => {
                  setFamily(family === name ? null : name);
                  setExpanded(false);
                }}
              >
                {name} ({count})
              </button>
            ))}
          </div>
          <ul className="plain-list sd-list">
            {visible.map((reference) => (
              <IacRow
                key={iacReferenceKey(reference)}
                reference={reference}
                ownRepoId={spot.repoId}
                onClose={onClose}
              />
            ))}
          </ul>
          {filtered.length > COLLAPSED_ROWS ? (
            <button
              type="button"
              className="btn-ghost sd-toggle"
              aria-expanded={expanded}
              onClick={() => setExpanded(!expanded)}
            >
              {expanded ? "Show fewer" : `Show all (${filtered.length})`}
            </button>
          ) : null}
        </>
      )}
    </section>
  );
}

export function LimitationsNotice({
  limitations,
}: {
  readonly limitations: readonly string[];
}): React.JSX.Element | null {
  if (limitations.length === 0) return null;
  return (
    <div className="sd-limits" role="status">
      <strong>Partial read</strong>
      <ul>
        {limitations.map((reason) => (
          <li key={reason}>{describeLimitation(reason)}</li>
        ))}
      </ul>
    </div>
  );
}
