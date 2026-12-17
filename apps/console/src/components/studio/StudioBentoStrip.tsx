// components/studio/StudioBentoStrip.tsx
// 4-tile responsive Bento posture strip. Tiles can be static KPIs or clickable
// filter toggles with accessible aria-pressed state and semantic status dots.

import "./studioPrimitives.css";

export type StudioTone = "teal" | "ember" | "warn" | "crit" | "violet" | "neutral";

export interface StudioBentoTile {
  readonly active?: boolean;
  readonly id: string;
  readonly kicker: string;
  readonly onSelect?: () => void;
  readonly sub: string;
  readonly tone?: StudioTone;
  readonly value: string | number;
}

export interface StudioBentoStripProps {
  readonly ariaLabel: string;
  readonly tiles: readonly StudioBentoTile[];
}

export function StudioBentoStrip({ ariaLabel, tiles }: StudioBentoStripProps): React.JSX.Element {
  return (
    <div className="studio-bento-grid" role="region" aria-label={ariaLabel}>
      {tiles.map((tile) => {
        const tone = tile.tone ?? "neutral";
        const content = (
          <>
            <span className="studio-bento-kicker">{tile.kicker}</span>
            <span className="studio-bento-value-row">
              <span className={`studio-bento-dot tone-${tone}`} aria-hidden="true" />
              <span className="studio-bento-value">{tile.value}</span>
            </span>
            <span className="studio-bento-sub" title={tile.sub}>
              {tile.sub}
            </span>
          </>
        );

        if (tile.onSelect) {
          return (
            <button
              key={tile.id}
              type="button"
              aria-pressed={Boolean(tile.active)}
              className={`studio-bento-tile${tile.active ? " active" : ""}`}
              onClick={tile.onSelect}
            >
              {content}
            </button>
          );
        }

        return (
          <div key={tile.id} className={`studio-bento-tile${tile.active ? " active" : ""}`}>
            {content}
          </div>
        );
      })}
    </div>
  );
}
