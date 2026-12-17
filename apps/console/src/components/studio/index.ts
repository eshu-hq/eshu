// components/studio/index.ts
// Barrel export for the shared Console Studio design primitives.

export { parseAmbiguousServiceError, StudioAmbiguousPicker } from "./StudioAmbiguousPicker";
export type {
  AmbiguousServiceCandidate,
  AmbiguousServicePayload,
  StudioAmbiguousPickerProps,
} from "./StudioAmbiguousPicker";
export { StudioBentoStrip } from "./StudioBentoStrip";
export type { StudioBentoStripProps, StudioBentoTile, StudioTone } from "./StudioBentoStrip";
export { StudioCommandBar } from "./StudioCommandBar";
export type { StudioCommandBarProps, StudioFilterChip } from "./StudioCommandBar";
export { StudioDrawer } from "./StudioDrawer";
export type { StudioDrawerProps } from "./StudioDrawer";
export { buildRepoPickerOptions, buildServicePickerOptions } from "./studioEntityOptions";
export type { RepoPickerSource, ServicePickerSource } from "./studioEntityOptions";
export { resolveExactEntityValue, StudioEntityPicker } from "./StudioEntityPicker";
export type { StudioEntityOption, StudioEntityPickerProps } from "./StudioEntityPicker";
export { StudioMultiEntityPicker } from "./StudioMultiEntityPicker";
export type { StudioMultiEntityPickerProps } from "./StudioMultiEntityPicker";
export {
  fmtRelative,
  fmtTimestamp,
  formatCompactCount,
  isZeroTimestamp,
  shortId,
} from "./studioFormat";
export { StudioHeader } from "./StudioHeader";
export type { StudioHeaderProps } from "./StudioHeader";
export { StudioTableRegion } from "./StudioTableRegion";
export type { StudioTableRegionProps } from "./StudioTableRegion";
