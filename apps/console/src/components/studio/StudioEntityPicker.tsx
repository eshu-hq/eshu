// components/studio/StudioEntityPicker.tsx
// Human-searchable combobox entity picker. Displays human names while
// transparently resolving to canonical backend IDs (e.g. "org/payments-gateway"
// -> "repository:r_2136d26e"). Zero raw useEffect: focus/blur and keyboard
// navigation drive open state.

import { X } from "lucide-react";
import { useId, useState, type FocusEvent, type KeyboardEvent } from "react";

import "./studioOverlays.css";

export interface StudioEntityOption {
  readonly badge?: string;
  readonly keywords?: readonly string[];
  readonly label: string;
  readonly subtitle?: string;
  readonly value: string;
}

export interface StudioEntityPickerProps {
  readonly allowCustom?: boolean;
  readonly ariaLabel?: string;
  readonly emptyMessage?: string;
  readonly hideLabel?: boolean;
  readonly hint?: string;
  readonly id?: string;
  readonly label: string;
  readonly maxVisible?: number;
  readonly onChange: (nextValue: string) => void;
  readonly onQueryChange?: (query: string) => void;
  readonly onSelectOption?: (option: StudioEntityOption) => void;
  readonly options: readonly StudioEntityOption[];
  readonly placeholder?: string;
  readonly value: string;
}

export function matchesEntityQuery(option: StudioEntityOption, query: string): boolean {
  if (!query) return true;
  const q = query.toLowerCase();
  if (option.label.toLowerCase().includes(q)) return true;
  if (option.value.toLowerCase().includes(q)) return true;
  if (option.subtitle?.toLowerCase().includes(q)) return true;
  if (option.badge?.toLowerCase().includes(q)) return true;
  if (option.keywords?.some((kw) => kw.toLowerCase().includes(q))) return true;
  return false;
}

export function resolveEntityDisplayLabel(
  value: string,
  options: readonly StudioEntityOption[],
): string {
  if (!value) return "";
  const match = options.find((o) => o.value === value);
  return match ? match.label : value;
}

// resolveExactEntityValue maps an exact canonical ID or unique label match
// (case-insensitive) to its canonical option.value so custom commits never
// duplicate an existing option or arbitrarily pick between duplicate labels.
export function resolveExactEntityValue(
  raw: string,
  options: readonly StudioEntityOption[],
): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const lower = trimmed.toLowerCase();
  const byValue = options.find((o) => o.value.toLowerCase() === lower);
  if (byValue) return byValue.value;
  const byLabel = options.filter((o) => o.label.toLowerCase() === lower);
  return byLabel.length === 1 ? (byLabel[0]?.value ?? trimmed) : trimmed;
}

export function StudioEntityPicker({
  allowCustom = false,
  ariaLabel,
  emptyMessage = "No matching items.",
  hideLabel = false,
  hint,
  id,
  label,
  maxVisible = 50,
  onChange,
  onQueryChange,
  onSelectOption,
  options,
  placeholder = "Search by name…",
  value,
}: StudioEntityPickerProps): React.JSX.Element {
  const autoId = useId();
  const inputId = id ?? `studio-picker-${autoId}`;
  const listboxId = `${inputId}-listbox`;

  const [open, setOpen] = useState(false);
  const [query, setQueryState] = useState("");
  const [highlighted, setHighlighted] = useState(0);
  const [hasNavigated, setHasNavigated] = useState(false);

  function initialHighlightIndex(): number {
    if (!value) return 0;
    const idx = options.slice(0, maxVisible).findIndex((opt) => opt.value === value);
    return idx >= 0 ? idx : 0;
  }

  function updateQuery(next: string): void {
    setQueryState(next);
    onQueryChange?.(next);
  }

  const selectedLabel = resolveEntityDisplayLabel(value, options);
  const inputText = open ? query : selectedLabel;
  const effectivePlaceholder = open && selectedLabel ? selectedLabel : placeholder;
  const filtered = options
    .filter((opt) => matchesEntityQuery(opt, query.trim()))
    .slice(0, maxVisible);
  const clampedHighlight = filtered.length === 0 ? -1 : Math.min(highlighted, filtered.length - 1);

  function selectOption(option: StudioEntityOption): void {
    onChange(option.value);
    onSelectOption?.(option);
    updateQuery("");
    setOpen(false);
    setHighlighted(0);
    setHasNavigated(false);
  }

  function commitCustomQuery(): void {
    if (!allowCustom) return;
    const resolved = resolveExactEntityValue(query, options);
    if (resolved) {
      onChange(resolved);
    }
  }

  function handleBlur(event: FocusEvent<HTMLDivElement>): void {
    if (event.currentTarget.contains(event.relatedTarget)) return;
    if (open && query.trim().length > 0) {
      commitCustomQuery();
    }
    setOpen(false);
    setHasNavigated(false);
    updateQuery("");
  }

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>): void {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setHasNavigated(true);
      if (!open) {
        setOpen(true);
        setHighlighted(initialHighlightIndex());
        return;
      }
      if (filtered.length > 0) {
        setHighlighted((prev) => (prev + 1) % filtered.length);
      }
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      setHasNavigated(true);
      if (!open) {
        setOpen(true);
        setHighlighted(Math.max(0, filtered.length - 1));
        return;
      }
      if (filtered.length > 0) {
        setHighlighted((prev) => (prev - 1 + filtered.length) % filtered.length);
      }
      return;
    }
    if (event.key === "Enter" && open) {
      const hasQuery = query.trim().length > 0;
      if (!hasQuery && !hasNavigated) {
        setOpen(false);
        return;
      }
      event.preventDefault();
      const target = clampedHighlight >= 0 ? filtered[clampedHighlight] : undefined;
      if (target) {
        selectOption(target);
      } else if (allowCustom && hasQuery) {
        commitCustomQuery();
        updateQuery("");
        setOpen(false);
        setHasNavigated(false);
      }
      return;
    }
    if (event.key === "Escape" && open) {
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      setHasNavigated(false);
      updateQuery("");
    }
  }

  const activeDescendant =
    open && clampedHighlight >= 0 ? `${listboxId}-opt-${clampedHighlight}` : undefined;

  return (
    <div className="studio-picker" onBlur={handleBlur}>
      {!hideLabel ? (
        <label className="studio-picker-label" htmlFor={inputId}>
          {label}
        </label>
      ) : null}
      <div className="studio-picker-control">
        <input
          id={inputId}
          type="text"
          className="studio-picker-input"
          data-value={value}
          role="combobox"
          aria-label={ariaLabel ?? (hideLabel ? label : undefined)}
          aria-autocomplete="list"
          aria-expanded={open}
          aria-controls={open ? listboxId : undefined}
          aria-activedescendant={activeDescendant}
          autoComplete="off"
          placeholder={effectivePlaceholder}
          value={inputText}
          onFocus={() => {
            setOpen(true);
            updateQuery("");
            setHighlighted(initialHighlightIndex());
            setHasNavigated(false);
          }}
          onChange={(event) => {
            updateQuery(event.target.value);
            setOpen(true);
            setHighlighted(0);
            setHasNavigated(false);
          }}
          onKeyDown={handleKeyDown}
        />
        {value ? (
          <button
            type="button"
            className="studio-picker-clear"
            aria-label={`Clear ${label}`}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              onChange("");
              updateQuery("");
              setOpen(false);
              setHasNavigated(false);
            }}
          >
            <X size={13} aria-hidden="true" />
          </button>
        ) : null}
      </div>

      {open ? (
        <ul id={listboxId} role="listbox" aria-label={label} className="studio-picker-listbox">
          {filtered.length === 0 ? (
            <li className="studio-picker-empty" role="presentation">
              {allowCustom && query.trim().length > 0
                ? `Press Enter to use "${query.trim()}"`
                : emptyMessage}
            </li>
          ) : (
            filtered.map((option, index) => {
              const isSelected = option.value === value;
              const isHighlighted = index === clampedHighlight;
              return (
                <li
                  key={option.value}
                  id={`${listboxId}-opt-${index}`}
                  data-option-value={option.value}
                  role="option"
                  aria-selected={isSelected}
                  className={`studio-picker-option${isHighlighted ? " highlighted" : ""}${
                    isSelected ? " selected" : ""
                  }`}
                  onMouseEnter={() => setHighlighted(index)}
                  onMouseDown={(event) => {
                    event.preventDefault();
                    selectOption(option);
                  }}
                >
                  <span className="studio-picker-option-main">
                    <span className="studio-picker-option-label">{option.label}</span>
                    {option.subtitle ? (
                      <span className="studio-picker-option-sub mono">{option.subtitle}</span>
                    ) : null}
                  </span>
                  {option.badge ? (
                    <span className="studio-picker-option-badge">{option.badge}</span>
                  ) : null}
                </li>
              );
            })
          )}
        </ul>
      ) : null}

      {hint ? <span className="studio-picker-hint">{hint}</span> : null}
    </div>
  );
}
