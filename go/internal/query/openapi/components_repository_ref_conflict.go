// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

// componentsRepositoryRefConflict documents the structured 409 the repository
// tree and content routes answer for a ref selector they cannot serve
// (#12492). It is included into components' "schemas" object as a separate
// constant fragment to keep components.go under the file-size limit, like
// componentsRankWalk. The code enum mirrors the readmodel ref conflict codes
// and the properties mirror readmodel.RefVerdict.ConflictDetails; the root
// OpenAPI test fails when either drifts.
const componentsRepositoryRefConflict = `      "RepositoryRefConflictError": {
        "type": "object",
        "description": "The error fields of a repository ref conflict (HTTP 409) on the tree and content routes. A request that negotiated the envelope carries code under error.code and the remaining fields under error.details; any other request carries all of them at the top level beside error and detail. Owner: repository/failure.go writeRefVerdict plus repository/readmodel/refs.go RefVerdict.ConflictDetails.",
        "required": ["code", "requested_ref", "indexed_ref"],
        "properties": {
          "code": {"type": "string", "enum": ["ref_not_indexed", "ref_metadata_unavailable"], "description": "ref_not_indexed: the selector names a captured source ref whose head is not the indexed commit, for example a branch whose head is ahead of the indexed snapshot. ref_metadata_unavailable: the repository has no captured source refs, so the selector cannot be verified. Owner: repository/readmodel/refs.go ref conflict codes."},
          "requested_ref": {"type": "string", "description": "The trimmed ref selector the caller sent. Owner: repository/readmodel/refs.go RefVerdict.RequestedRef."},
          "requested_ref_head_sha": {"type": "string", "description": "Head commit SHA of the captured source ref the selector matched. Present only on ref_not_indexed. Owner: repository/readmodel/refs.go RefVerdict.RequestedRefHeadSHA."},
          "indexed_ref": {"type": "string", "description": "Commit SHA the content store holds for this read: the tree's indexed commit, or the requested file's on the content route. Repeat the request without ref to read that snapshot. Empty when the content store recorded no commit. Owner: repository/readmodel/refs.go RefVerdict.IndexedRef."}
        }
      },
`
