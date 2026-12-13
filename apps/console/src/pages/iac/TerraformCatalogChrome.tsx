// pages/iac/TerraformCatalogChrome.tsx
// Shared pieces of the Provider and Module catalog tabs (#12728): the
// summary strip, the comparison-exclusion banner, the unavailable banner, the
// spec-kind badge, and the keyset pager bar. Exclusions are always shown when
// present, because a version-skew answer that silently dropped ranges and
// unresolved constraints would overstate how complete it is.
import type { EshuError } from "../../api/envelope";
import type {
  TerraformCatalogTruth,
  TerraformExcludedSummary,
} from "../../api/terraformCatalogTypes";
import { Badge, FreshDot, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";
import type { KeysetPager } from "../cloud/useKeysetPager";

const SPEC_TONES: Readonly<Record<string, "teal" | "violet" | "warn" | "neutral">> = {
  exact: "teal",
  partial: "violet",
  range: "warn",
  unresolved: "neutral",
};

export function SpecKindBadge({ specKind }: { readonly specKind: string }): React.JSX.Element {
  return <Badge tone={SPEC_TONES[specKind] ?? "neutral"}>{specKind || "unknown"}</Badge>;
}

export function CatalogTruth({
  truth,
}: {
  readonly truth: TerraformCatalogTruth | null;
}): React.JSX.Element | null {
  if (truth === null) return null;
  return (
    <span className="panel-action-stack">
      <TruthChip level={uiTruth(truth.level)} />
      <FreshDot state={uiFresh(truth.freshness)} />
    </span>
  );
}

export function CatalogSummary({
  count,
  excluded,
  groupLabel,
  partialReasons,
  truncated,
}: {
  readonly count: number;
  readonly excluded: TerraformExcludedSummary;
  readonly groupLabel: string;
  readonly partialReasons: readonly string[];
  readonly truncated: boolean;
}): React.JSX.Element {
  const specKinds = Object.entries(excluded.bySpecKind).sort(([a], [b]) => a.localeCompare(b));
  return (
    <>
      <dl className="iac-catalog-summary">
        <div>
          <dt>Returned</dt>
          <dd>{`${count.toLocaleString("en-US")}${truncated ? " · more available" : ""}`}</dd>
        </div>
        <div>
          <dt>Grouping</dt>
          <dd>{groupLabel}</dd>
        </div>
        <div>
          <dt>Excluded from comparison</dt>
          <dd>{excluded.total.toLocaleString("en-US")}</dd>
        </div>
      </dl>
      {excluded.total > 0 || partialReasons.length > 0 ? (
        <div className="iac-catalog-banner" role="note" aria-label="Partial comparison">
          <p>
            {excluded.total > 0
              ? `${excluded.total.toLocaleString("en-US")} declarations cannot be placed relative to the version bound and are not counted as below it.`
              : "This answer is partial."}
          </p>
          {specKinds.length > 0 ? (
            <ul className="iac-catalog-chips">
              {specKinds.map(([kind, total]) => (
                <li key={kind}>{`${kind} · ${total.toLocaleString("en-US")}`}</li>
              ))}
            </ul>
          ) : null}
          {partialReasons.length > 0 ? (
            <ul className="iac-catalog-reasons mono">
              {partialReasons.map((reason) => (
                <li key={reason}>{reason}</li>
              ))}
            </ul>
          ) : null}
        </div>
      ) : null}
    </>
  );
}

export function CatalogUnavailable({
  error,
  label,
}: {
  readonly error: EshuError;
  readonly label: string;
}): React.JSX.Element {
  return (
    <div className="iac-catalog-banner warn" role="status">
      <p>{`${label} is unavailable from this API: ${error.message}`}</p>
      <p className="mono t-mut">
        {error.code}
        {error.profiles?.required ? ` · requires ${error.profiles.required}` : ""}
      </p>
    </div>
  );
}

export function CatalogMessage({ children }: { readonly children: string }): React.JSX.Element {
  return (
    <p className="iac-catalog-message t-mut" role="status">
      {children}
    </p>
  );
}

export function CatalogPagerBar<P>({
  label,
  pager,
}: {
  readonly label: string;
  readonly pager: KeysetPager<P>;
}): React.JSX.Element {
  return (
    <nav className="iac-pager" aria-label={`${label} pages`}>
      <span className="t-mut">
        {pager.loading ? `Loading page ${pager.pageNumber}…` : `Page ${pager.pageNumber}`}
      </span>
      <div className="iac-pager-buttons">
        <button type="button" className="btn-ghost" disabled={!pager.canPrev} onClick={pager.prev}>
          ← Prev
        </button>
        <button type="button" className="btn-ghost" disabled={!pager.canNext} onClick={pager.next}>
          Next →
        </button>
      </div>
    </nav>
  );
}
