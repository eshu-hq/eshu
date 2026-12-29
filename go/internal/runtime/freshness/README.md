# freshness

Documentation-only namespace for the cloud freshness trigger contracts that
core packages import after the `internal/coordinator` namespace retired.

## Children

- `aws` — AWS EventBridge freshness trigger types, service-kind mapping, and
  delta planning for webhook intake and the AWS freshness store.
- `gcp` — shared GCP scope vocabulary: parent scope kinds, stable scope-id
  derivation, and bounded asset-family/location normalizers.
- `gcp/freshness` — GCP Pub/Sub freshness trigger types and delta planning
  for webhook intake and the GCP freshness store.

These packages are pure planning contracts: they open no provider
connections and own no runtime loops.
