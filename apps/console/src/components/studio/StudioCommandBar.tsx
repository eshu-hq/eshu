// components/studio/StudioCommandBar.tsx
// Unified search + filter chip + view-mode command bar for Studio workbenches.

import { Search, X } from "lucide-react";
import type { ReactNode } from "react";

import "./studioPrimitives.css";

export interface StudioFilterChip<T extends string = string> {
  readonly count?: number | string;
  readonly id: T;
  readonly label: string;
}

export interface StudioCommandBarProps<T extends string = string> {
  readonly activeFilter?: T;
  readonly children?: ReactNode;
  readonly filterAriaLabel?: string;
  readonly filters?: readonly StudioFilterChip<T>[];
  readonly onFilterChange?: (next: T) => void;
  readonly onSearchChange?: (next: string) => void;
  readonly onViewModeChange?: (mode: "table" | "cards") => void;
  readonly searchAriaLabel?: string;
  readonly searchPlaceholder?: string;
  readonly searchValue?: string;
  readonly shortcutHint?: string;
  readonly viewMode?: "table" | "cards";
}

export function StudioCommandBar<T extends string = string>({
  activeFilter,
  children,
  filterAriaLabel = "Filter options",
  filters,
  onFilterChange,
  onSearchChange,
  onViewModeChange,
  searchAriaLabel = "Filter items",
  searchPlaceholder = "Filter…",
  searchValue = "",
  shortcutHint,
  viewMode,
}: StudioCommandBarProps<T>): React.JSX.Element {
  return (
    <div className="studio-command-bar">
      {onSearchChange ? (
        <label className="studio-search-box">
          <Search size={15} aria-hidden="true" />
          <input
            aria-label={searchAriaLabel}
            onChange={(event) => onSearchChange(event.target.value)}
            placeholder={searchPlaceholder}
            type="text"
            value={searchValue}
          />
          {searchValue.length > 0 ? (
            <button
              aria-label="Clear filter"
              className="studio-search-clear"
              onClick={() => onSearchChange("")}
              type="button"
            >
              <X size={13} aria-hidden="true" />
            </button>
          ) : shortcutHint ? (
            <kbd className="studio-kbd">{shortcutHint}</kbd>
          ) : null}
        </label>
      ) : null}

      {filters && filters.length > 0 && onFilterChange ? (
        <div className="studio-chip-group" role="group" aria-label={filterAriaLabel}>
          {filters.map((chip) => {
            const selected = chip.id === activeFilter;
            return (
              <button
                key={chip.id}
                type="button"
                aria-pressed={selected}
                className={`studio-chip${selected ? " active" : ""}`}
                onClick={() => onFilterChange(chip.id)}
              >
                <span>{chip.label}</span>
                {chip.count !== undefined ? (
                  <span className="studio-chip-count">{chip.count}</span>
                ) : null}
              </button>
            );
          })}
        </div>
      ) : null}

      {children}

      {viewMode && onViewModeChange ? (
        <div className="studio-chip-group" role="group" aria-label="Layout view">
          <button
            type="button"
            aria-pressed={viewMode === "table"}
            className={`studio-chip${viewMode === "table" ? " active" : ""}`}
            onClick={() => onViewModeChange("table")}
          >
            Table
          </button>
          <button
            type="button"
            aria-pressed={viewMode === "cards"}
            className={`studio-chip${viewMode === "cards" ? " active" : ""}`}
            onClick={() => onViewModeChange("cards")}
          >
            Cards
          </button>
        </div>
      ) : null}
    </div>
  );
}
