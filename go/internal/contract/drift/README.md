# drift

Parent namespace for Layer 0 cloud-runtime and Terraform config-vs-state drift contracts.

## Subpackages

- `go/internal/contract/drift/cloud`: AWS/cloud runtime drift finding kinds, resource rows, value-drift classifier, and container image extractors.
- `go/internal/contract/drift/multi`: Multi-cloud runtime drift joined `Row` and classifier.
- `go/internal/contract/drift/tf`: Terraform config-vs-state drift pack name, resource rows, and resource address normalization helpers.
