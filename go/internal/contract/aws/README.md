# aws

Parent namespace for AWS Layer 0 storage/collector contracts.

## Subpackages

- `go/internal/contract/aws/carry`: AWS carry-forward storage port, DTOs, errors, and non-carried loader failure observer.
- `go/internal/contract/aws/ssmhost`: AWS SSM host inventory decoding, Layer 0 `EnvelopeView`, and application/package stream-assessment helpers.
