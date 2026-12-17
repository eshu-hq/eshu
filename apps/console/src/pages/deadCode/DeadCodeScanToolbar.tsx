// pages/deadCode/DeadCodeScanToolbar.tsx
// Filter toolbar for Tab 1 (Repository Scan) preserving all route-catalog selectors (#12806).

import { useMemo, useState } from "react";

import {
  buildRepoPickerOptions,
  resolveExactEntityValue,
  StudioEntityPicker,
} from "../../components/studio";
import type { FindingRow } from "../../console/types";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";
import { kindFromFinding } from "../deadCodePresentation";

export interface ScanDraft {
  readonly candidateKind: string;
  readonly excludeDecorators: string;
  readonly language: string;
  readonly limit: number;
  readonly repoId: string;
}

export interface DeadCodeScanToolbarProps {
  readonly all: readonly FindingRow[];
  readonly busy: boolean;
  readonly classification: string;
  readonly classifications: readonly string[];
  readonly draft: ScanDraft;
  readonly kind: string;
  readonly kinds: readonly string[];
  readonly languages: readonly string[];
  readonly liveEnabled: boolean;
  readonly onApply: (repoIdOverride?: string) => void;
  readonly onChangeClassification: (value: string) => void;
  readonly onChangeDraft: (patch: Partial<ScanDraft>) => void;
  readonly onChangeQuery: (value: string) => void;
  readonly onReset: () => void;
  readonly onSelectKind: (value: string) => void;
  readonly query: string;
  readonly repositoryCatalog?: RepositoryCatalogState;
}

const ANY = "all";

export function DeadCodeScanToolbar({
  all,
  busy,
  classification,
  classifications,
  draft,
  kind,
  kinds,
  languages,
  liveEnabled,
  onApply,
  onChangeClassification,
  onChangeDraft,
  onChangeQuery,
  onReset,
  onSelectKind,
  query,
  repositoryCatalog,
}: DeadCodeScanToolbarProps): React.JSX.Element {
  const [repoQuery, setRepoQuery] = useState("");
  const repoOptions = useMemo(
    () => buildRepoPickerOptions(repositoryCatalog?.repositories ?? []),
    [repositoryCatalog?.repositories],
  );

  function handleApplyClick(): void {
    const trimmed = repoQuery.trim();
    if (trimmed) {
      const resolved = resolveExactEntityValue(trimmed, repoOptions);
      onChangeDraft({ repoId: resolved });
      setRepoQuery("");
      onApply(resolved);
      return;
    }
    onApply();
  }

  return (
    <div className="repo-toolbar dead-code-scan-toolbar">
      <div className="dead-code-scan-inputs">
        <div className="searchbox repo-search">
          <input
            aria-label="Find dead-code candidate"
            onChange={(event) => onChangeQuery(event.target.value)}
            placeholder="Find a symbol, file or repo..."
            value={query}
          />
        </div>
        {liveEnabled ? (
          <>
            <div className="dead-code-scan-picker">
              <StudioEntityPicker
                allowCustom
                ariaLabel="Repository selector"
                emptyMessage="Type a repository name or canonical ID."
                hideLabel
                id="dead-code-scan-repo-picker"
                label="Repository"
                onChange={(repoId) => {
                  onChangeDraft({ repoId });
                  setRepoQuery("");
                }}
                onQueryChange={setRepoQuery}
                options={repoOptions}
                placeholder="Search repository by name…"
                value={draft.repoId}
              />
            </div>
            <input
              aria-label="Language selector"
              className="popover-input mono dead-code-scan-field"
              list="dead-code-language-options"
              onChange={(event) => onChangeDraft({ language: event.target.value })}
              placeholder="Language (go, ts...)"
              value={draft.language}
            />
            <datalist id="dead-code-language-options">
              {languages.map((language) => (
                <option key={language} value={language} />
              ))}
            </datalist>
            <input
              aria-label="Exclude decorators"
              className="popover-input mono dead-code-scan-field"
              onChange={(event) => onChangeDraft({ excludeDecorators: event.target.value })}
              placeholder="Exclude decorators"
              value={draft.excludeDecorators}
            />
            <select
              aria-label="Scan page size"
              className="popover-input mono dead-code-scan-select"
              onChange={(event) => onChangeDraft({ limit: Number(event.target.value) })}
              value={draft.limit}
            >
              <option value={10}>10 / page</option>
              <option value={25}>25 / page</option>
              <option value={50}>50 / page</option>
              <option value={100}>100 / page</option>
            </select>
            <button
              className="btn-ghost active"
              disabled={busy}
              onClick={handleApplyClick}
              type="button"
            >
              Apply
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
          </>
        ) : null}
      </div>
      {liveEnabled && repositoryCatalog?.kind === "unavailable" ? (
        <div className="studio-inline-alert" role="status">
          <span>Repository choices unavailable ({repositoryCatalog.error}).</span>
          {repositoryCatalog.retry !== undefined ? (
            <button className="btn ghost" onClick={repositoryCatalog.retry} type="button">
              Retry repositories
            </button>
          ) : null}
        </div>
      ) : liveEnabled &&
        repositoryCatalog?.kind === "ready" &&
        repositoryCatalog.completeness === "truncated" ? (
        <span className="t-mut" role="status">
          Repository choices are incomplete: {repositoryCatalog.warning}
        </span>
      ) : null}
      <div className="dead-code-scan-pills">
        <div aria-label="Dead-code kind filter" className="seg">
          {[ANY, ...kinds].map((value) => (
            <button
              aria-pressed={kind === value}
              className={kind === value ? "active" : ""}
              key={value}
              onClick={() => onSelectKind(value)}
              type="button"
            >
              {value === ANY
                ? "All kinds"
                : `${value} · ${all.filter((finding) => kindFromFinding(finding) === value).length}`}
            </button>
          ))}
        </div>
        <div aria-label="Dead-code classification filter" className="seg">
          {[ANY, ...classifications].map((value) => (
            <button
              aria-pressed={classification === value}
              className={classification === value ? "active" : ""}
              key={value}
              onClick={() => onChangeClassification(value)}
              type="button"
            >
              {value === ANY ? "Any" : value}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}
