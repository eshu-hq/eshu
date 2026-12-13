// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schema

// PaginationMetadataComponent is the OpenAPI components.schemas entry for the
// canonical pagination block emitted by pagination.Metadata
// (go/internal/query/pagination). It is spliced into openapi/components.go and
// referenced via {"$ref": "#/components/schemas/PaginationMetadata"} across
// list path fragments under openapi/paths/.
const PaginationMetadataComponent = `      "PaginationMetadata": {
        "type": "object",
        "additionalProperties": false,
        "description": "Canonical pagination metadata emitted by pagination.Metadata across security and inventory list APIs.",
        "required": ["mode", "returned", "limit", "total_count", "total_count_accuracy", "total_pages", "current_page", "has_more"],
        "properties": {
          "mode": {"type": "string", "enum": ["offset", "cursor"], "description": "Pagination strategy used by this endpoint: offset or cursor."},
          "returned": {"type": "integer", "minimum": 0, "description": "Number of items returned in this response page."},
          "limit": {"type": "integer", "minimum": 0, "description": "Effective page size limit applied to this request."},
          "total_count": {"type": "integer", "minimum": 0, "description": "Total matching item count across the query when total_count_accuracy is exact, or a guaranteed lower bound (>= returned) when lower_bound."},
          "total_count_accuracy": {"type": "string", "enum": ["exact", "lower_bound", "estimate"], "description": "Accuracy guarantee for total_count: exact when every matching item was counted, lower_bound when only a lower bound is known, or estimate when approximated."},
          "total_pages": {"type": "integer", "minimum": 0, "description": "Total pages derived as ceil(total_count / limit) when limit > 0 and total_count > 0, or 0 when empty."},
          "current_page": {"type": "integer", "minimum": 0, "description": "1-based current page number for offset pagination (offset/limit + 1) and the first page of cursor pagination; 0 when a cursor was supplied and page index is unknown."},
          "has_more": {"type": "boolean", "description": "True when additional items exist beyond this page."},
          "next_args": {"type": "object", "additionalProperties": true, "description": "Continuation arguments for fetching the next page (for example offset or keyset cursor fields); present only when has_more is true."},
          "suggested_rollup_tool": {"type": "string", "description": "Optional companion count/rollup MCP tool name for full corpus totals without paging every row."}
        }
      },
`
