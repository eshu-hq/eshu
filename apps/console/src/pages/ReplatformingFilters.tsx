// pages/ReplatformingFilters.tsx
// Bounded AWS drift scope form for the Drift Rollups, Import Plans, and
// Ownership Packets tabs. Uses clean native selects and clickable pill toggles
// (no floating HTML datalists and no cramped multi-select scrollboxes).

import type { FormEvent } from "react";

import { hasAnchor } from "./replatformingPageModel";
import type { ReplatformingScopeKind } from "../api/replatforming";
import type { ReplatformingSelectorInventory } from "../api/replatformingSelectors";

export interface ReplatformingFormState {
  readonly accountId: string;
  readonly findingKinds: string;
  readonly limit: string;
  readonly offset: string;
  readonly region: string;
  readonly scopeId: string;
  readonly scopeKind: ReplatformingScopeKind;
}

interface ReplatformingFiltersProps {
  readonly canLoad: boolean;
  readonly form: ReplatformingFormState;
  readonly inventory: ReplatformingSelectorInventory | null;
  readonly onChange: (form: ReplatformingFormState) => void;
  readonly onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}

const defaultScopeKinds = ["account", "region", "service"] as const;
const defaultPageSizes = [25, 50, 100, 200] as const;

export function ReplatformingFilters({
  canLoad,
  form,
  inventory,
  onChange,
  onSubmit,
}: ReplatformingFiltersProps): React.JSX.Element {
  const scopeKinds = inventory?.supportedScopeKinds.length
    ? inventory.supportedScopeKinds
    : defaultScopeKinds;
  const pageSizes = inventory?.pageSizes.length ? inventory.pageSizes : defaultPageSizes;
  const scopes = inventory?.scopes ?? [];
  const accounts = unique(scopes.map((scope) => scope.accountId));
  const regions = unique(
    scopes
      .filter((scope) => form.accountId === "" || scope.accountId === form.accountId)
      .map((scope) => scope.region),
  );
  const selectedKinds = splitKinds(form.findingKinds);
  const availableKinds = inventory?.findingKinds ?? [];
  const canSubmit = hasAnchor(form);

  function change(patch: Partial<ReplatformingFormState>): void {
    onChange({ ...form, ...patch });
  }

  function toggleKind(kind: string): void {
    const next = selectedKinds.includes(kind)
      ? selectedKinds.filter((item) => item !== kind)
      : [...selectedKinds, kind];
    change({ findingKinds: next.join(","), offset: "0" });
  }

  return (
    <form className="replatforming-query-panel" onSubmit={onSubmit}>
      <div className="replatforming-query">
        <label>
          <span>Scope kind</span>
          <select
            aria-label="Scope kind"
            className="popover-input"
            value={form.scopeKind}
            onChange={(event) =>
              change({
                accountId: "",
                offset: "0",
                region: "",
                scopeId: "",
                scopeKind: event.target.value as ReplatformingScopeKind,
              })
            }
          >
            {scopeKinds.map((kind) => (
              <option key={kind} value={kind}>
                {formatLabel(kind)}
              </option>
            ))}
          </select>
        </label>

        {form.scopeKind !== "service" ? (
          <label>
            <span>Account</span>
            <select
              aria-label="Account"
              className="popover-input mono"
              onChange={(event) =>
                change({ accountId: event.target.value, offset: "0", region: "", scopeId: "" })
              }
              value={form.accountId}
            >
              <option value="">All AWS accounts</option>
              {accounts.map((account) => {
                const count = scopes.filter((scope) => scope.accountId === account).length;
                return (
                  <option key={account} value={account}>
                    {account} ({count} active scope{count === 1 ? "" : "s"})
                  </option>
                );
              })}
            </select>
          </label>
        ) : null}

        {form.scopeKind !== "service" ? (
          <label>
            <span>Region</span>
            <select
              aria-label="Region"
              className="popover-input mono"
              onChange={(event) => change({ offset: "0", region: event.target.value, scopeId: "" })}
              value={form.region}
            >
              <option value="">
                {form.scopeKind === "region" ? "Choose a region…" : "All regions"}
              </option>
              {regions.map((region) => (
                <option key={region} value={region}>
                  {region}
                </option>
              ))}
            </select>
          </label>
        ) : null}

        {form.scopeKind === "service" ? (
          <label>
            <span>Source scope</span>
            <select
              aria-label="Source scope"
              className="popover-input mono"
              onChange={(event) => change({ offset: "0", scopeId: event.target.value })}
              value={form.scopeId}
            >
              <option value="">Choose a collector scope…</option>
              {scopes.map((scope) => (
                <option key={scope.scopeId} value={scope.scopeId}>
                  {scope.label} ({scope.findingCount} findings)
                </option>
              ))}
            </select>
          </label>
        ) : null}

        <label>
          <span>Page size</span>
          <select
            aria-label="Page size"
            className="popover-input"
            onChange={(event) => change({ limit: event.target.value, offset: "0" })}
            value={form.limit}
          >
            {pageSizes.map((size) => (
              <option key={size} value={String(size)}>
                {size}
              </option>
            ))}
          </select>
        </label>

        <button
          className="btn-ghost active"
          disabled={!canLoad || inventory === null || !canSubmit}
          type="submit"
        >
          Run drift review
        </button>
      </div>

      {availableKinds.length > 0 ? (
        <div className="replatforming-kinds-row" role="group" aria-label="Finding kinds">
          <span className="replatforming-kinds-lbl">Finding kinds:</span>
          {availableKinds.map((kind) => {
            const isSelected = selectedKinds.includes(kind);
            return (
              <button
                key={kind}
                aria-pressed={isSelected}
                className={`replatforming-pill ${isSelected ? "active" : ""}`}
                onClick={() => toggleKind(kind)}
                type="button"
              >
                {formatLabel(kind)}
              </button>
            );
          })}
          {selectedKinds.length > 0 ? (
            <button
              className="replatforming-pill"
              onClick={() => change({ findingKinds: "", offset: "0" })}
              type="button"
            >
              Clear kinds
            </button>
          ) : null}
        </div>
      ) : null}
    </form>
  );
}

function splitKinds(value: string): readonly string[] {
  return value
    .split(",")
    .map((kind) => kind.trim())
    .filter(Boolean);
}

function unique(values: readonly string[]): readonly string[] {
  return [...new Set(values.filter((value) => value !== ""))];
}

function formatLabel(value: string): string {
  return value.replace(/_/g, " ");
}
