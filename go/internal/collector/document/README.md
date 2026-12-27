# Collector document contracts

## Purpose

`collector/document` groups the collector-side packages that turn offline
documentation exports into source-neutral documentation facts. It is a
documentation-only namespace; implementation belongs in its leaf packages
and collection behavior stays in the owning collector packages.

## Ownership boundary

The namespace owns no runtime declarations, extraction, provider access,
fact emission, storage calls, graph writes, or telemetry. Its `media` and
`ocr` children own reviewed local media-transcript and OCR extraction under
an offline-only posture.

## Exported surface

None. This parent is documentation-only. See the `media` and `ocr` children
for their exported surfaces.
