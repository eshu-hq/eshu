# go/internal/contract/cicd

Dependency-neutral CI/CD completion-change gate contracts shared between
`go/internal/storage/postgres` and `go/internal/reducer/cicdrun`.

## Exports

- `CompletionChangedSignal` — result sub-signal key carrying the changed verdict.
- `PayloadKeyCompletionOwed`, `PayloadKeyCompletionOwedAttempt` — durable
  work-item payload keys for the completion-owed marker.
- `CompletionOwedRecorder` — transaction-scoped marker interface.
- `ShouldEmitCompletion` — pure completion emission gate over superseded status
  and result sub-signals.
