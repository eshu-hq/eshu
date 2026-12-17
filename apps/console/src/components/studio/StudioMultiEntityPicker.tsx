// components/studio/StudioMultiEntityPicker.tsx
// Multi-chip human-searchable entity picker. Replaces comma-separated opaque
// ID inputs with readable chips while deduplicating exact label/ID matches.

import { useId, useState, type FocusEvent, type KeyboardEvent } from "react";

import {
  matchesEntityQuery,
  resolveEntityDisplayLabel,
  resolveExactEntityValue,
  type StudioEntityOption,
} from "./StudioEntityPicker";
import "./studioOverlays.css";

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
  const atLimit = values.length >= maxItems;
  const filtered = options
    .filter((opt) => !selectedSet.has(opt.value) && matchesEntityQuery(opt, query.trim()))
    .slice(0, maxVisible);
  const clampedHighlight = filtered.length === 0 ? -1 : Math.min(highlighted, filtered.length - 1);

  function addValue(raw: string): void {
    const resolved = resolveExactEntityValue(raw, options);
    if (!resolved || selectedSet.has(resolved) || atLimit) return;
    onChange([...values, resolved]);
    setQuery("");
    setHighlighted(0);
  }

  function removeValue(val: string): void {
    onChange(values.filter((v) => v !== val));
  }

  function handleBlur(event: FocusEvent<HTMLDivElement>): void {
    if (event.currentTarget.contains(event.relatedTarget)) return;
    if (open && allowCustom && query.trim().length > 0) {
      addValue(query);
    }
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
        addValue(target.value);
      } else if (allowCustom && query.trim().length > 0) {
        addValue(query);
      }
      return;
    }
    if (event.key === "Escape" && open) {
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      setQuery("");
    }
  }

  const activeDescendant =
    open && clampedHighlight >= 0 ? `${listboxId}-opt-${clampedHighlight}` : undefined;
  const limitHint = atLimit ? `Maximum ${maxItems} selected.` : hint;

  return (
    <div className="studio-picker" onBlur={handleBlur}>
      <label className="studio-picker-label" htmlFor={inputId}>
        {label}
      </label>
      <div className="studio-picker-control">
        {values.map((val) => {
          const display = resolveEntityDisplayLabel(val, options);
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
          disabled={atLimit}
          placeholder={
            atLimit
              ? `Limit reached (${maxItems})`
              : values.length === 0
                ? placeholder
                : "Add another…"
          }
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

      {open && !atLimit ? (
        <ul id={listboxId} role="listbox" aria-label={label} className="studio-picker-listbox">
          {filtered.length === 0 ? (
            <li className="studio-picker-empty" role="presentation">
              {allowCustom && query.trim().length > 0
                ? selectedSet.has(resolveExactEntityValue(query, options))
                  ? "Already selected."
                  : `Press Enter to add "${query.trim()}"`
                : emptyMessage}
            </li>
          ) : (
            filtered.map((option, index) => {
              const isSelected = selectedSet.has(option.value);
              const isHighlighted = index === clampedHighlight;
              return (
                <li
                  key={option.value}
                  id={`${listboxId}-opt-${index}`}
                  role="option"
                  aria-selected={isSelected}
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

      {limitHint ? <span className="studio-picker-hint">{limitHint}</span> : null}
    </div>
  );
}
