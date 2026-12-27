# Collector conformance contracts

## Purpose

`collector/conformance` groups the collector-side test harnesses that prove
collector behavior against shared contracts without live-provider
credentials. It is a documentation-only namespace; implementation belongs
in its leaf packages and collection behavior stays in the owning collector
packages.

## Ownership boundary

The namespace owns no runtime declarations, extraction, provider access,
fact emission, storage calls, graph writes, or telemetry. Its `contract`
child owns fact-contract checks, and its `cursor` child owns scope-cursor
conformance contracts.

## Exported surface

None. This parent is documentation-only. See the `contract` child for its
exported surface and the `cursor` child for its conformance suites.
