// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

// componentsLanguageQuery is the LanguageQueryResponse component schema for
// POST /api/v0/code/language-query, split out of components.go to keep that
// file under the size cap. Owner: language.writeLanguageQueryResult and
// language.writeLanguageQueryEmptyGrantResult.
const componentsLanguageQuery = `      "LanguageQueryResponse": {
        "type": "object",
        "properties": {
          "count": {"type": "integer", "description": "Rows returned on this page."},
          "limit": {"type": "integer", "description": "Page size applied to this request."},
          "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
          "offset": {"type": "integer", "description": "Zero-based offset this page started at."},
          "next_offset": {"type": ["integer", "null"], "description": "Offset of the next page when more rows exist and that offset is inside the offset bound; null otherwise."},
          "pagination": {"$ref": "#/components/schemas/PaginationMetadata"},
          "language": {"type": "string", "description": "Echo of the request language, emitted by language.languageQueryResponseBody."},
          "entity_type": {"type": "string", "description": "Echo of the request entity type, emitted by language.languageQueryResponseBody."},
          "query": {"type": "string", "description": "Echo of the request query, emitted by language.languageQueryResponseBody."},
          "results": {
            "type": "array",
            "description": "Entity rows for the language/entity-type query, emitted by language.languageQueryResponseBody.",
            "items": {"$ref": "#/components/schemas/CodeSearchResult"}
          },
          "source_backend": {"type": "string", "enum": ["graph", "hybrid_graph_and_content", "postgres_content_store", "no_backend_read", "unavailable"], "description": "Which backend actually served this response: \"graph\" for an authoritative graph-only read, \"hybrid_graph_and_content\" when content-store metadata was merged into graph rows, \"postgres_content_store\" when the content store served the entire answer (no graph reader configured, or a graph-first read returned zero rows), \"no_backend_read\" when no backend was read at all (the empty page a scoped caller whose grant admits no repository receives, which carries the matching no_backend_read truth basis), \"unavailable\" as a defensive fallback for a truth basis this route does not otherwise recognize."}
        }
      },
`
