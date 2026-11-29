<!-- docs-catalog
title: Admin Idempotency-Key Header
description: Defines the optional Idempotency-Key header on the admin backfill, dead-letter, skip, and reindex routes.
type: reference
audience: operator
entrypoint: false
landing: false
-->
# Admin Idempotency-Key Header

`POST /api/v0/admin/backfill`, `/dead-letter`, `/skip`, and `/reindex` accept
an optional `Idempotency-Key` request header (#11759). It makes a retried
request return the first request's outcome instead of running again. The
[Status And Admin](status-admin.md) page describes what each route does, and
[Admin route failures](admin-failures.md) lists the failure answers.

## Without the header

The request behaves exactly as it did before the header existed: the same
status, the same body, and no ledger row. Dead-letter, skip, and reindex
converge on state, so running one twice is safe. Backfill does not: each
keyless request records a new `fact_backfill_requests` row. Concurrent
keyless duplicates all run.

## With the header

The value must be one header line of 1 to 255 visible ASCII characters
(`0x21` to `0x7E`) after trimming surrounding whitespace. Anything else,
including a header that is present but blank, answers `400`
`Idempotency-Key must be a single value of 1 to 255 visible ASCII characters`
and changes nothing. A blank header is never treated as no header.

The key is claimed on the `admin_replay_requests` ledger that replay, reopen,
and the collector failure acknowledgement also use. The ledger also stores a
fingerprint of the request: the operation name plus every input that changes
what is written, operator notes included.

| Situation | Answer |
| --- | --- |
| First request with the key | The mutation runs. The usual body, plus `idempotency_key` and `duplicate: false`. |
| Same key, same request, first one finished | Nothing runs. The recorded outcome with `duplicate: true`: `200` for backfill, dead-letter, and skip, `202` for reindex. |
| Same key while the first request has not recorded its outcome | `409` `a request for this Idempotency-Key is already in progress`. Nothing runs. |
| Same key, different request | `409` `Idempotency-Key was already used with a different request`. Nothing runs. |

Two requests with the same key that arrive together get one execution. The
other answers `409` in progress until the first records its outcome; a retry
after that gets the recorded outcome. Requests are not made to wait for each
other.

What a duplicate answer carries:

- Backfill: the first answer rebuilt, with the same `backfill_request_id`
  and `created_at`.
- Workspace reindex: the recorded `requested_at`, verbatim, so it still works
  as a `fleet_requested_at` handle.
- Repository reindex: the recorded `repositories` entries.
- Dead-letter and skip: `count` and the recorded `work_item_ids`. The ledger
  does not hold the rows, so `items` is absent.

## Checks that run before the key is claimed

These refusals change nothing and leave the key unused, so a corrected retry
can use the same key:

- An invalid `Idempotency-Key`.
- Skip: `repository_id` is resolved first. A selector that matches more than
  one scope answers `409` naming the scopes. An unknown scope, or one without
  an active generation, goes on to the skip, which answers as it would
  without a key.
- Repository reindex: every selector is resolved first, and the
  all-or-nothing `400` answers before the claim.
- Reindex on an API instance with no admin store answers `503`
  `admin store not configured`, because the ledger lives in that store.

Because the checks run first, a retry of a completed skip or repository
reindex whose selector has since become ambiguous or unresolvable gets that
refusal, not the recorded outcome. Reopen and the acknowledgement route make
the same trade.

## Keys that stay in progress

A key has no expiry. If the mutation fails, or it applied but recording its
outcome failed, the key stays in progress and every retry with it answers
`409`. Inspect the state the route writes, then use a new key. For backfill,
check `fact_backfill_requests` first: a new key records a second row.

## Audit events

Every request that runs writes one `admin_recovery_action` governance audit
event after the mutation, with or without a key: `backfill_accepted`,
`dead_letter_accepted`, `skip_accepted`, `reindex_accepted`, or
`repository_reindex_accepted`. A duplicate answer writes
`<operation>_idempotent_replay`. These refusals write a denied event:

- `<operation>_refused_invalid_idempotency_key`
- `<operation>_idempotency_key_reused`
- `skip_refused_ambiguous_scope`
- `repository_reindex_refused_unresolved_selectors`

The operation prefix is `backfill`, `dead_letter`, `skip`, or `reindex`. An
in-progress `409`, a body `400`, a `503`, a `500`, and a `499` write no event.

The accepted event and the keyed ledger record run after the commit on a
context a client cancel cannot abort, bounded at 2 seconds in total. The
audit append has its own 500 millisecond bound. An append that misses it is
dropped and the action still stands, so a saturated database pool can lose
an audit row. A failed ledger record answers `500` and writes no accepted
event.
