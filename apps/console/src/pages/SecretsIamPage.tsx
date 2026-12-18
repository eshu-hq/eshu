// pages/SecretsIamPage.tsx
// Zero-useEffect 5-tab Secrets & IAM Posture Workbench (#12766):
//   - Always-visible scope/state/limit query bar + whole-scope summary KPI tiles
//   - Lazy-loaded tabs: Overview (buckets + S3 external-principal grants),
//     Trust chains, Secret access paths, Privilege posture, Posture gaps.

import { lazy, Suspense, useMemo, useState, type FormEvent, type KeyboardEvent } from "react";
import { useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import {
  loadSecretsIamPostureSummary,
  type SecretsIamBucketCount,
  type SecretsIamPostureSummary,
  type SecretsIamSectionPage,
} from "../api/secretsIam";
import { Badge } from "../components/atoms";
import { StudioBentoStrip } from "../components/studio/StudioBentoStrip";
import {
  resolveExactEntityValue,
  StudioEntityPicker,
  type StudioEntityOption,
} from "../components/studio/StudioEntityPicker";
import { StudioHeader } from "../components/studio/StudioHeader";
import type { ConsoleModel } from "../console/types";
import { fmt } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import {
  buildSearchParams,
  formatSecretsLabel,
  queryStateFromSearch,
  SECRETS_IAM_STATES,
  SECRETS_IAM_TABS,
  type SecretsIamTab,
} from "./secretsIam/secretsIamTabState";
import "./secretsIamPage.css";

const SecretsIamOverviewTab = lazy(() => import("./secretsIam/SecretsIamOverviewTab"));
const SecretsIamTrustChainsTab = lazy(() => import("./secretsIam/SecretsIamTrustChainsTab"));
const SecretsIamAccessPathsTab = lazy(() => import("./secretsIam/SecretsIamAccessPathsTab"));
const SecretsIamPrivilegeTab = lazy(() => import("./secretsIam/SecretsIamPrivilegeTab"));
const SecretsIamGapsTab = lazy(() => import("./secretsIam/SecretsIamGapsTab"));

function sumBuckets(buckets: readonly SecretsIamBucketCount[]): number {
  return buckets.reduce((acc, item) => acc + item.count, 0);
}

export function SecretsIamPage({
  client,
  model,
}: {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const query = useMemo(() => queryStateFromSearch(searchParams), [searchParams]);

  const formKey = `${query.scopeId}|${query.state}|${query.limit}`;
  const [draft, setDraft] = useState({
    key: formKey,
    limit: query.limit,
    scopeId: query.scopeId,
    state: query.state,
  });
  if (draft.key !== formKey) {
    setDraft({ key: formKey, limit: query.limit, scopeId: query.scopeId, state: query.state });
  }
  const [scopeQuery, setScopeQuery] = useState("");
  const [reloadNonce, setReloadNonce] = useState(0);

  const scopeOptions = useMemo<readonly StudioEntityOption[]>(() => {
    const candidates = new Set<string>();
    if (query.scopeId) candidates.add(query.scopeId);
    if (model.source === "demo") {
      candidates.add("scope-prod");
      candidates.add("scope-staging");
    }
    return [...candidates].map((id) => ({
      badge: model.source === "demo" ? "demo" : undefined,
      label: id,
      value: id,
    }));
  }, [model.source, query.scopeId]);

  const canLoad = client !== undefined;
  const hasScope = query.scopeId !== "";

  const summaryResource = useAsyncResource<SecretsIamSectionPage<SecretsIamPostureSummary>>(
    (signal) => loadSecretsIamPostureSummary(client!, query.scopeId, { signal }),
    [client, query.scopeId, reloadNonce],
    {
      enabled: canLoad && hasScope,
      initialLoading: false,
      resetDataOnReload: true,
      fallbackError: "failed to load secrets/IAM posture summary",
    },
  );

  const summary = summaryResource.data?.data ?? null;
  const summaryTruth = summaryResource.data?.truth ?? null;

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const resolvedScope = resolveExactEntityValue(
      scopeQuery.trim() || draft.scopeId.trim(),
      scopeOptions,
    );
    const scopeChanged = resolvedScope !== query.scopeId;
    const next = buildSearchParams(searchParams, {
      scope_id: resolvedScope,
      state: draft.state,
      limit: draft.limit,
      ...(scopeChanged
        ? {
            chain_id: null,
            workload_object_id: null,
            service_account_join_key: null,
            iam_role_fingerprint: null,
            path_id: null,
            vault_mount_join_key: null,
            observation_id: null,
            risk_type: null,
            severity: null,
            gap_id: null,
            gap_type: null,
          }
        : {}),
    });
    setSearchParams(next);
    setReloadNonce((n) => n + 1);
  }

  function patchQuery(patch: Readonly<Record<string, string | null>>): void {
    setSearchParams(buildSearchParams(searchParams, patch));
  }

  function selectTab(nextTab: SecretsIamTab): void {
    if (nextTab !== query.tab) patchQuery({ tab: nextTab });
  }

  function pivotTab(nextTab: SecretsIamTab, patch: Readonly<Record<string, string | null>>): void {
    setSearchParams(buildSearchParams(searchParams, { ...patch, tab: nextTab }));
  }

  function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, idx: number): void {
    const count = SECRETS_IAM_TABS.length;
    let nextIdx = -1;
    if (event.key === "ArrowRight") nextIdx = (idx + 1) % count;
    else if (event.key === "ArrowLeft") nextIdx = (idx - 1 + count) % count;
    else if (event.key === "Home") nextIdx = 0;
    else if (event.key === "End") nextIdx = count - 1;
    if (nextIdx >= 0) {
      event.preventDefault();
      const target = SECRETS_IAM_TABS[nextIdx];
      if (!target) return;
      selectTab(target.id);
      document.getElementById(`secrets-iam-tab-${target.id}`)?.focus();
    }
  }

  const totalChains = summary ? sumBuckets(summary.identityTrustChainsByState) : null;
  const totalPaths = summary ? sumBuckets(summary.secretAccessPathsByState) : null;
  const totalPrivs = summary ? sumBuckets(summary.privilegeObservationsBySeverity) : null;
  const totalGaps = summary ? sumBuckets(summary.postureGapsByGapType) : null;
  const s3Grants = summary?.s3ExternalPrincipalGrantPosture ?? null;

  return (
    <div className="page secrets-iam-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        eyebrow="Security · Secrets & IAM"
        title="Secrets/IAM posture"
        badge={
          <div className="secrets-iam-badges">
            <Badge tone="teal">read model</Badge>
            {s3Grants ? (
              <Badge tone={s3Grants.publicGrants > 0 ? "crit" : "teal"}>
                {fmt(s3Grants.totalGrants)} S3 grants
                {s3Grants.publicGrants > 0 ? ` (${fmt(s3Grants.publicGrants)} public)` : ""}
              </Badge>
            ) : null}
          </div>
        }
        description="Audit identity trust chains, Vault metadata access paths, privilege risks, posture gaps, and S3 external-principal grants."
      />

      <form className="secrets-iam-query" onSubmit={submit}>
        <StudioEntityPicker
          allowCustom
          ariaLabel="Scope id"
          label="Scope id"
          onChange={(nextValue) => {
            setScopeQuery("");
            setDraft((d) => ({ ...d, scopeId: nextValue }));
          }}
          onQueryChange={setScopeQuery}
          options={scopeOptions}
          placeholder="required (e.g. scope-prod)"
          value={draft.scopeId}
        />
        <label>
          <span>State</span>
          <select
            aria-label="State"
            className="popover-input"
            onChange={(e) => setDraft((d) => ({ ...d, state: e.target.value }))}
            value={draft.state}
          >
            {SECRETS_IAM_STATES.map((state) => (
              <option key={state || "all"} value={state}>
                {state ? formatSecretsLabel(state) : "All states"}
              </option>
            ))}
          </select>
        </label>
        <label>
          <span>Limit</span>
          <input
            aria-label="Limit"
            className="popover-input mono"
            onChange={(e) => setDraft((d) => ({ ...d, limit: e.target.value }))}
            placeholder="25"
            value={draft.limit}
          />
        </label>
        <button
          className="btn-ghost active"
          disabled={!canLoad || summaryResource.loading}
          type="submit"
        >
          {summaryResource.loading ? "Loading..." : "Load posture"}
        </button>
      </form>

      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      {canLoad && !hasScope ? (
        <div className="secrets-iam-scope-prompt mt">
          <span>Add scope_id to load reducer-owned secrets/IAM posture.</span>
          {model.source === "demo" ? (
            <button
              className="btn-ghost active"
              onClick={() => patchQuery({ scope_id: "scope-prod" })}
              type="button"
            >
              Load demo scope (scope-prod)
            </button>
          ) : null}
        </div>
      ) : null}

      {summaryResource.error ? (
        <div className="secrets-iam-error-bar mt" role="alert">
          <span className="src-err">{summaryResource.error}</span>
          <button className="btn-ghost" onClick={() => setReloadNonce((n) => n + 1)} type="button">
            Retry summary
          </button>
        </div>
      ) : null}

      <div className="secrets-iam-boundary mt">
        <strong>Graph projection gated</strong>
        <span>
          Reducer read models are live independently of the default-off secrets/IAM graph
          projection.
        </span>
      </div>

      <div className="mt">
        <StudioBentoStrip
          ariaLabel="Secrets and IAM posture summary"
          tiles={[
            {
              active: canLoad && hasScope && query.tab === "chains",
              id: "chains",
              kicker: "Trust chains",
              onSelect: canLoad && hasScope ? () => selectTab("chains") : undefined,
              sub: "whole scope",
              tone: "teal",
              value: totalChains !== null ? fmt(totalChains) : "—",
            },
            {
              active: canLoad && hasScope && query.tab === "paths",
              id: "paths",
              kicker: "Access paths",
              onSelect: canLoad && hasScope ? () => selectTab("paths") : undefined,
              sub: "fingerprints only",
              tone: "teal",
              value: totalPaths !== null ? fmt(totalPaths) : "—",
            },
            {
              active: canLoad && hasScope && query.tab === "privileges",
              id: "privileges",
              kicker: "Privilege observations",
              onSelect: canLoad && hasScope ? () => selectTab("privileges") : undefined,
              sub: "risk posture",
              tone: "ember",
              value: totalPrivs !== null ? fmt(totalPrivs) : "—",
            },
            {
              active: canLoad && hasScope && query.tab === "gaps",
              id: "gaps",
              kicker: "Posture gaps",
              onSelect: canLoad && hasScope ? () => selectTab("gaps") : undefined,
              sub: "evidence blockers",
              tone: totalGaps !== null && totalGaps > 0 ? "crit" : "neutral",
              value: totalGaps !== null ? fmt(totalGaps) : "—",
            },
          ]}
        />
      </div>

      {canLoad && hasScope ? (
        <div className="mt">
          <div
            aria-label="Secrets and IAM posture views"
            className="seg secrets-iam-tabs"
            role="tablist"
          >
            {SECRETS_IAM_TABS.map((item, idx) => {
              const active = query.tab === item.id;
              return (
                <button
                  aria-controls={`secrets-iam-panel-${item.id}`}
                  aria-selected={active}
                  className={active ? "active" : undefined}
                  id={`secrets-iam-tab-${item.id}`}
                  key={item.id}
                  onClick={() => selectTab(item.id)}
                  onKeyDown={(e) => onTabKeyDown(e, idx)}
                  role="tab"
                  tabIndex={active ? 0 : -1}
                  type="button"
                >
                  {item.label}
                </button>
              );
            })}
          </div>

          <div
            aria-labelledby={`secrets-iam-tab-${query.tab}`}
            id={`secrets-iam-panel-${query.tab}`}
            role="tabpanel"
          >
            <Suspense
              fallback={
                <div className="conn-state compact" role="status">
                  <div aria-hidden className="conn-spinner" />
                  <p>Loading secrets/IAM view…</p>
                </div>
              }
            >
              {query.tab === "overview" ? (
                summary ? (
                  <SecretsIamOverviewTab
                    onPivot={({ patch, tab }) => pivotTab(tab, patch)}
                    summary={summary}
                    truth={summaryTruth}
                  />
                ) : summaryResource.loading ? (
                  <p className="empty">Loading posture summary…</p>
                ) : null
              ) : query.tab === "chains" ? (
                <SecretsIamTrustChainsTab
                  client={client}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  query={query}
                  reloadNonce={reloadNonce}
                />
              ) : query.tab === "paths" ? (
                <SecretsIamAccessPathsTab
                  client={client}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  query={query}
                  reloadNonce={reloadNonce}
                />
              ) : query.tab === "privileges" ? (
                <SecretsIamPrivilegeTab
                  client={client}
                  onPatchQuery={patchQuery}
                  query={query}
                  reloadNonce={reloadNonce}
                />
              ) : (
                <SecretsIamGapsTab
                  client={client}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  query={query}
                  reloadNonce={reloadNonce}
                />
              )}
            </Suspense>
          </div>
        </div>
      ) : null}
    </div>
  );
}
