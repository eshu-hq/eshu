# carry

Layer 0 AWS carry-forward storage port (`Store`, `SourceQuery`, `Source`, `StoredFact`, `Slice`, `KindSelector`, `Marker`, `Verification`), errors (`ErrSourceChanged`, `SourceChangedError`, `SourceReadError`, `GrantReadError`), and non-carried transient loader-failure observer (`NonCarriedFailureObserver`, `NonCarriedSlice`). `go/internal/collector/extensionhost/awscarry` aliases them; storage imports them here.

## Dependencies

Layer 0 only: standard library, `github.com/eshu-hq/eshu-sdk/factschema`, and `go/internal/contract/collector`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
