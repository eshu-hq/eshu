# Webhook Package

This package holds the provider-neutral trigger DTOs shared by
`cmd/webhook-intake`, `internal/collector/githost`, and the Postgres
trigger stores under `internal/storage/postgres`.

Provider signature verification and payload normalization live in the
extracted webhook listener satellite. The satellite verifies provider
authentication, normalizes payloads, and submits the resulting triggers
to core over the versioned intake API in `internal/workflow/webhook/intake`.
This package no longer verifies signatures or parses provider payloads.

## Exported Surface

- `Trigger` / `StoredTrigger` carry a repository-refresh decision and
  its durable lifecycle fields (status, delivery/refresh keys, claim
  fencing token).
- `IncidentFreshnessTrigger` / `StoredIncidentFreshnessTrigger` carry a
  scoped incident-source refresh wake-up; `Validate`,
  `NewStoredIncidentFreshnessTrigger`, `DeliveryKey`, and
  `FreshnessKey` own the trigger invariants and durable keys.
- `ActionsTrigger` / `StoredActionsTrigger` / `ActionsReapResult`
  carry a bounded GitHub Actions wake-up identity and its fenced
  handoff lease; `ErrActionsDeliveryConflict` marks a conflicting
  redelivery.
- `Provider`, `EventKind`, `Decision`, `DecisionReason`, and
  `TriggerStatus` are the shared vocabularies for those DTOs.

## Invariants

- A webhook is a wake-up signal only. Repository-refresh collectors
  still fetch git state and create a repository snapshot; Actions and
  incident-source collectors fetch authoritative provider data.
- Incident freshness requires a configured collector `scope_id`; the
  coordinator later rejects stale or unauthorized scope IDs before
  creating collector work.
