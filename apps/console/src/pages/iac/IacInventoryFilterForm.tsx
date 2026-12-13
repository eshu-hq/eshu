// pages/iac/IacInventoryFilterForm.tsx
// Draft filter form for the Resources tab. Edits stay in the draft until
// Apply writes them to the URL; the kind select lists all five kinds the
// inventory endpoint serves.
import type { IacFilters } from "./iacFilters";
import { iacKindLabel } from "./iacFilters";
import { IAC_RESOURCE_KINDS, isIacResourceKind } from "../../api/iacResources";

interface IacInventoryFilterFormProps {
  readonly busy: boolean;
  readonly draft: IacFilters;
  readonly draftQuery: string;
  readonly modules: readonly string[];
  readonly providers: readonly string[];
  readonly repositories: readonly string[];
  readonly types: readonly string[];
  readonly onDraftChange: (filters: IacFilters) => void;
  readonly onQueryChange: (query: string) => void;
  readonly onReset: () => void;
  readonly onSubmit: () => void;
}

function Suggestions({
  id,
  values,
}: {
  readonly id: string;
  readonly values: readonly string[];
}): React.JSX.Element {
  return (
    <datalist id={id}>
      {values.map((value) => (
        <option key={value} value={value} />
      ))}
    </datalist>
  );
}

export function IacInventoryFilterForm({
  busy,
  draft,
  draftQuery,
  modules,
  providers,
  repositories,
  types,
  onDraftChange,
  onQueryChange,
  onReset,
  onSubmit,
}: IacInventoryFilterFormProps): React.JSX.Element {
  return (
    <form
      className="evidence-toolbar iac-toolbar"
      onSubmit={(event) => {
        event.preventDefault();
        onSubmit();
      }}
    >
      <input
        className="popover-input mono"
        placeholder="Search name, type, module, path…"
        value={draftQuery}
        onChange={(event) => onQueryChange(event.target.value)}
        aria-label="Search IaC resources"
      />
      <select
        className="popover-input"
        value={draft.kind}
        onChange={(event) => {
          const kind = event.target.value;
          if (isIacResourceKind(kind)) onDraftChange({ ...draft, kind });
        }}
        aria-label="Filter by kind"
      >
        {IAC_RESOURCE_KINDS.map((kind) => (
          <option key={kind} value={kind}>
            {iacKindLabel(kind)}
          </option>
        ))}
      </select>
      <input
        className="popover-input mono"
        list="iac-types"
        placeholder="type"
        value={draft.type}
        onChange={(event) => onDraftChange({ ...draft, type: event.target.value })}
        aria-label="Filter by type"
      />
      <Suggestions id="iac-types" values={types} />
      <input
        className="popover-input mono"
        list="iac-providers"
        placeholder="provider"
        value={draft.provider}
        onChange={(event) => onDraftChange({ ...draft, provider: event.target.value })}
        aria-label="Filter by provider"
      />
      <Suggestions id="iac-providers" values={providers} />
      <input
        className="popover-input mono"
        list="iac-modules"
        placeholder="module"
        value={draft.module}
        onChange={(event) => onDraftChange({ ...draft, module: event.target.value })}
        aria-label="Filter by module"
      />
      <Suggestions id="iac-modules" values={modules} />
      <input
        className="popover-input mono"
        list="iac-repositories"
        placeholder="repository"
        value={draft.repository}
        onChange={(event) => onDraftChange({ ...draft, repository: event.target.value })}
        aria-label="Filter by repository"
      />
      <Suggestions id="iac-repositories" values={repositories} />
      <button className="btn-ghost active" type="submit" disabled={busy}>
        {busy ? "Loading…" : "Apply"}
      </button>
      <button className="btn-ghost" type="button" onClick={onReset} disabled={busy}>
        Reset
      </button>
    </form>
  );
}
