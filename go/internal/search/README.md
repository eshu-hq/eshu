# search

Container directory for search document projection, embedding, provider,
engine selection, and vector-build packages.

This directory is a navigation root, not a Go package.

## Subpackages

| Package | Role |
| --- | --- |
| `docs` | Pure search document projection, tokenization, and bounded semantic context |
| `embedder` | Shared `Embedder` port and deterministic local hash embedders |
| `provider` | Governed hosted OpenAI-compatible / internal-gateway embedding transport |
| `engine` | Runtime embedder and `VectorRetrievalMode` profile selection and admission |
| `vector` | Search vector batch builder for indexed search documents |

## Related docs

- `go/internal/README.md`
- `docs/public/reference/search-retrieval-contract.md`
