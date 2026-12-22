# reducer/retirement/runner — scoped rules

- The heartbeat goroutine must stay joined on every `RunOnce` exit path and
  must never mutate the claimed record; it only renews, counts, and cancels
  the attempt context on lease loss.
- Stage contexts keep the lease-expiry deadline. Never widen a stage
  statement past `ClaimUntil` to make a slow stage pass; shorten the stage.
- `ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED` stays default-false until the
  #10822 S5 cutover; do not flip the default in an S1–S4 change.
- Adding a stage needs its durable-progress contract (phase/cursor writes
  under the lease guard) in doc.go and README.md in the same change.
