// components/studio/StudioEntityPicker.tsx
// Human-searchable combobox and multi-chip entity pickers. Displays human
// repository/service/owner names while transparently resolving to canonical
// backend IDs (e.g. "org/payments-gateway" -> "repository:r_2136d26e").
// Zero raw useEffect: focus/blur and keyboard navigation drive open state.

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
  readonly emptyMessage?: string;
  readonly hint?: string;
  readonly id?: string;
  readonly label: string;
  readonly maxVisible?: number;
  readonly onChange: (nextValue: string) => void;
  readonly options: readonly StudioEntityOption[];
  readonly placeholder?: string;
  readonly value: string;
}

function matchesQuery(option: StudioEntityOption, query: string): boolean {
  if (!query) return true;
  const q = query.toLowerCase();
  if (option.label.toLowerCase().includes(q)) return true;
  if (option.value.toLowerCase().includes(q)) return true;
  if (option.subtitle?.toLowerCase().includes(q)) return true;
  if (option.badge?.toLowerCase().includes(q)) return true;
  if (option.keywords?.some((kw) => kw.toLowerCase().includes(q))) return true;
  return false;
}

function resolveDisplayLabel(value: string, options: readonly StudioEntityOption[]): string {
  if (!value) return "";
  const match = options.find((o) => o.value === value);
  return match ? match.label : value;
}

export function StudioEntityPicker({
  allowCustom = false,
  emptyMessage = "No matching items.",
  hint,
  id,
  label,
  maxVisible = 50,
  onChange,
  options,
  placeholder = "Search by name…",
  value,
}: StudioEntityPickerProps): React.JSX.Element {
  const autoId = useId();
  const inputId = id ?? `studio-picker-${autoId}`;
  const listboxId = `${inputId}-listbox`;

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [highlighted, setHighlighted] = useState(0);

  const selectedLabel = resolveDisplayLabel(value, options);
  const inputText = open ? query : selectedLabel;
  const filtered = options.filter((opt) => matchesQuery(opt, query.trim())).slice(0, maxVisible);
  const clampedHighlight = filtered.length === 0 ? -1 : Math.min(highlighted, filtered.length - 1);

  function selectOption(option: StudioEntityOption): void {
    onChange(option.value);
    setQuery("");
    setOpen(false);
    setHighlighted(0);
  }

  function handleBlur(event: FocusEvent<HTMLDivElement>): void {
    if (event.currentTarget.contains(event.relatedTarget)) return;
    if (open && allowCustom && query.trim().length > 0) {
      const exact = options.find(
        (o) =>
          o.label.toLowerCase() === query.trim().toLowerCase() ||
          o.value.toLowerCase() === query.trim().toLowerCase(),
      );
      onChange(exact ? exact.value : query.trim());
    }
    setOpen(false);
    setQuery("");
  }

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>): void {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      if (!open) {
        setOpen(true);
        setHighlighted(0);
        return;
      }
      if (filtered.length > 0) {
        setHighlighted((prev) => (prev + 1) % filtered.length);
      }
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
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
      event.preventDefault();
      const target = clampedHighlight >= 0 ? filtered[clampedHighlight] : undefined;
      if (target) {
        selectOption(target);
      } else if (allowCustom && query.trim().length > 0) {
        onChange(query.trim());
        setQuery("");
        setOpen(false);
      }
      return;
    }
    if (event.key === "Escape" && open) {
      event.preventDefault();
      setOpen(false);
      setQuery("");
    }
  }

  const activeDescendant =
    open && clampedHighlight >= 0 ? `${listboxId}-opt-${clampedHighlight}` : undefined;

  return (
    <div className="studio-picker" onBlur={handleBlur}>
      <label className="studio-picker-label" htmlFor={inputId}>
        {label}
      </label>
      <div className="studio-picker-control">
        <input
          id={inputId}
          type="text"
          className="studio-picker-input"
          role="combobox"
          aria-autocomplete="list"
          aria-expanded={open}
          aria-controls={open ? listboxId : undefined}
          aria-activedescendant={activeDescendant}
          autoComplete="off"
          placeholder={placeholder}
          value={inputText}
          onFocus={() => {
            setOpen(true);
            setQuery("");
            setHighlighted(0);
          }}
          onChange={(event) => {
            const next = event.target.value;
            setQuery(next);
            setOpen(true);
            setHighlighted(0);
            if (next === "" && value !== "") {
              onChange("");
            }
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
              setQuery("");
              setOpen(false);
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

export interface StudioMultiEntityPickerProps {
  readonly allowCustom?: boolean;
  readonly emptyMessage?: string;
  readonly hint?: string;
  readonly id?: string;
  readonly label: string;
  readonly maxItems?: number;
  readonly maxVisible?: number;
  readonly onChange: (nextValues: readonly string[]) => void;
  readonly options: readonly StudioEntityOption[];
  readonly placeholder?: string;
  readonly values: readonly string[];
}

export function StudioMultiEntityPicker({
  allowCustom = false,
  emptyMessage = "No matching items.",
  hint,
  id,
  label,
  maxItems = 100,
  maxVisible = 50,
  onChange,
  options,
  placeholder = "Add by name…",
  values,
}: StudioMultiEntityPickerProps): React.JSX.Element {
  const autoId = useId();
  const inputId = id ?? `studio-multi-picker-${autoId}`;
  const listboxId = `${inputId}-listbox`;

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [highlighted, setHighlighted] = useState(0);

  const selectedSet = new Set(values);
  const filtered = options
    .filter((opt) => !selectedSet.has(opt.value) && matchesQuery(opt, query.trim()))
    .slice(0, maxVisible);
  const clampedHighlight = filtered.length === 0 ? -1 : Math.min(highlighted, filtered.length - 1);

  function addValue(val: string): void {
    const trimmed = val.trim();
    if (!trimmed || selectedSet.has(trimmed) || values.length >= maxItems) return;
    onChange([...values, trimmed]);
    setQuery("");
    setHighlighted(0);
  }

  function removeValue(val: string): void {
    onChange(values.filter((v) => v !== val));
  }

  function handleBlur(event: FocusEvent<HTMLDivElement>): void {
    if (event.currentTarget.contains(event.relatedTarget)) return;
    setOpen(false);
    setQuery("");
  }

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>): void {
    if (event.key === "Backspace" && query === "" && values.length > 0) {
      const last = values[values.length - 1];
      if (last !== undefined) removeValue(last);
      return;
    }
    if (event.key === "ArrowDown") {
      event.preventDefault();
      if (!open) {
        setOpen(true);
        setHighlighted(0);
        return;
      }
      if (filtered.length > 0) {
        setHighlighted((prev) => (prev + 1) % filtered.length);
      }
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      if (open && filtered.length > 0) {
        setHighlighted((prev) => (prev - 1 + filtered.length) % filtered.length);
      }
      return;
    }
    if (event.key === "Enter" && open) {
      event.preventDefault();
      const target = clampedHighlight >= 0 ? filtered[clampedHighlight] : undefined;
      if (target) {
        addValue(target.value);
      } else if (allowCustom && query.trim().length > 0) {
        addValue(query.trim());
      }
      return;
    }
    if (event.key === "Escape" && open) {
      event.preventDefault();
      setOpen(false);
      setQuery("");
    }
  }

  const activeDescendant =
    open && clampedHighlight >= 0 ? `${listboxId}-opt-${clampedHighlight}` : undefined;

  return (
    <div className="studio-picker" onBlur={handleBlur}>
      <label className="studio-picker-label" htmlFor={inputId}>
        {label}
      </label>
      <div className="studio-picker-control">
        {values.map((val) => {
          const display = resolveDisplayLabel(val, options);
          return (
            <span key={val} className="studio-picker-chip" title={val}>
              <span className="studio-picker-chip-text">{display}</span>
              <button
                type="button"
                className="studio-picker-chip-remove"
                aria-label={`Remove ${display}`}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => removeValue(val)}
              >
                ×
              </button>
            </span>
          );
        })}
        <input
          id={inputId}
          type="text"
          className="studio-picker-input"
          role="combobox"
          aria-autocomplete="list"
          aria-expanded={open}
          aria-controls={open ? listboxId : undefined}
          aria-activedescendant={activeDescendant}
          autoComplete="off"
          placeholder={values.length === 0 ? placeholder : "Add another…"}
          value={query}
          onFocus={() => {
            setOpen(true);
            setHighlighted(0);
          }}
          onChange={(event) => {
            setQuery(event.target.value);
            setOpen(true);
            setHighlighted(0);
          }}
          onKeyDown={handleKeyDown}
        />
      </div>

      {open ? (
        <ul id={listboxId} role="listbox" aria-label={label} className="studio-picker-listbox">
          {filtered.length === 0 ? (
            <li className="studio-picker-empty" role="presentation">
              {allowCustom && query.trim().length > 0
                ? `Press Enter to add "${query.trim()}"`
                : emptyMessage}
            </li>
          ) : (
            filtered.map((option, index) => {
              const isHighlighted = index === clampedHighlight;
              return (
                <li
                  key={option.value}
                  id={`${listboxId}-opt-${index}`}
                  role="option"
                  aria-selected={false}
                  className={`studio-picker-option${isHighlighted ? " highlighted" : ""}`}
                  onMouseEnter={() => setHighlighted(index)}
                  onMouseDown={(event) => {
                    event.preventDefault();
                    addValue(option.value);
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
