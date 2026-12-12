// components/ServiceDrawerCloud.tsx
// "Cloud resources & endpoints" for the service drawer. Presentational: it
// renders the cloud resources and observed endpoints the spotlight loader
// reported, keeps uncorrelated candidates labelled as candidates, and links
// endpoint source files plus the cloud inventory.
import { useState } from "react";
import { Link } from "react-router";

import { Badge } from "./atoms";
import { sourceHref } from "./ServiceDrawerDeployment";
import { serviceCloudResourceKey, serviceEndpointKey } from "../api/eshuService";
import type { ServiceCloudResource, ServiceEndpoint, ServiceSpotlight } from "../api/eshuService";

const COLLAPSED_ROWS = 6;

const PROVIDER_LABELS: Readonly<Record<string, string>> = {
  aws: "AWS",
  amazon: "AWS",
  gcp: "GCP",
  google: "GCP",
  google_cloud: "GCP",
  azure: "Azure",
  microsoft: "Azure",
};

export function providerLabel(provider: string): string {
  const trimmed = provider.trim();
  if (!trimmed) return "";
  return PROVIDER_LABELS[trimmed.toLowerCase()] ?? trimmed.toUpperCase();
}

function EndpointRow({
  endpoint,
  repoId,
  onClose,
}: {
  readonly endpoint: ServiceEndpoint;
  readonly repoId: string;
  readonly onClose: () => void;
}): React.JSX.Element {
  const isPublic = endpoint.visibility.trim().toLowerCase() === "public";
  return (
    <li className="sd-endpoint">
      <div className="sd-endpoint-head">
        <span className="sd-endpoint-target mono">{endpoint.target}</span>
        {endpoint.environment ? <span className="dep-chip">{endpoint.environment}</span> : null}
        {endpoint.visibility ? (
          <Badge tone={isPublic ? "warn" : "neutral"}>{endpoint.visibility}</Badge>
        ) : null}
        {endpoint.kind && endpoint.kind !== "hostname" ? (
          <span className="t-mut sd-note">{endpoint.kind}</span>
        ) : null}
      </div>
      {endpoint.filePath ? (
        repoId ? (
          <Link
            className="sd-link sd-path mono"
            to={sourceHref(repoId, endpoint.filePath)}
            onClick={onClose}
          >
            {endpoint.filePath}
          </Link>
        ) : (
          <span className="t-mut sd-path mono">{endpoint.filePath}</span>
        )
      ) : null}
    </li>
  );
}

function CloudRow({ resource }: { readonly resource: ServiceCloudResource }): React.JSX.Element {
  const provider = providerLabel(resource.provider);
  const meta = [
    resource.environment,
    resource.region,
    resource.accountId ? `acct ${resource.accountId}` : "",
  ].filter((part) => part.length > 0);
  return (
    <li className="sd-cloud">
      <div className="sd-cloud-head">
        {provider ? <Badge tone="neutral">{provider}</Badge> : null}
        {resource.resourceType ? (
          <Badge tone={resource.correlated ? "teal" : "warn"}>{resource.resourceType}</Badge>
        ) : null}
        <strong className="sd-cloud-name">{resource.name}</strong>
        {!resource.correlated ? <Badge tone="warn">uncorrelated candidate</Badge> : null}
        {!resource.correlated &&
        resource.basis &&
        resource.basis.toLowerCase() !== "uncorrelated" ? (
          <span className="t-mut sd-note">{resource.basis.replace(/_/g, " ")}</span>
        ) : null}
      </div>
      {meta.length > 0 ? (
        <div className="t-mut sd-note sd-cloud-meta">{meta.join(" · ")}</div>
      ) : null}
    </li>
  );
}

export function CloudResourcesSection({
  spot,
  onClose,
}: {
  readonly spot: ServiceSpotlight;
  readonly onClose: () => void;
}): React.JSX.Element {
  const [expanded, setExpanded] = useState(false);
  const visibleCloud = expanded
    ? spot.cloudResources
    : spot.cloudResources.slice(0, COLLAPSED_ROWS);
  return (
    <section aria-label="Cloud resources and endpoints">
      <div className="section-label">Cloud resources &amp; endpoints</div>
      {spot.cloudResources.length === 0 && spot.endpoints.length === 0 ? (
        <p className="empty sd-empty">No cloud resources or endpoints indexed.</p>
      ) : (
        <>
          {spot.endpoints.length > 0 ? (
            <ul className="plain-list sd-list">
              {spot.endpoints.map((endpoint) => (
                <EndpointRow
                  key={serviceEndpointKey(endpoint)}
                  endpoint={endpoint}
                  repoId={spot.repoId}
                  onClose={onClose}
                />
              ))}
            </ul>
          ) : null}
          {spot.cloudResources.length > 0 ? (
            <>
              <ul className="plain-list sd-list sd-cloud-list">
                {visibleCloud.map((resource) => (
                  <CloudRow key={serviceCloudResourceKey(resource)} resource={resource} />
                ))}
              </ul>
              {spot.cloudResources.length > COLLAPSED_ROWS ? (
                <button
                  type="button"
                  className="btn-ghost sd-toggle"
                  aria-expanded={expanded}
                  onClick={() => setExpanded(!expanded)}
                >
                  {expanded ? "Show fewer" : `Show all (${spot.cloudResources.length})`}
                </button>
              ) : null}
              <div className="sd-cloud-browse">
                <Link className="sd-link sd-note" to="/cloud" onClick={onClose}>
                  Browse cloud inventory →
                </Link>
              </div>
            </>
          ) : null}
        </>
      )}
    </section>
  );
}
