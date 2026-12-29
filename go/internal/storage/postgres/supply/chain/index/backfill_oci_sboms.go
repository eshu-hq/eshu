// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/str"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// isOCIBackfillScope reports whether a scope ID names an OCI registry
// backfill scope, in any of the historical scope-ID spellings.
func isOCIBackfillScope(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	return strings.HasPrefix(s, "oci_registry") || strings.HasPrefix(s, "oci-registry") || strings.HasPrefix(s, "oci://")
}

// loadOCIAttachedSBOMEnvelopes loads the SBOM component envelopes attached
// to the OCI envelopes' digests, de-duplicated by digest. Scopes without
// digest-bearing OCI envelopes load nothing.
func loadOCIAttachedSBOMEnvelopes(ctx context.Context, q db.Queryer, ociEnvelopes []facts.Envelope) ([]facts.Envelope, error) {
	seenDigest := make(map[string]struct{})
	var digests []string
	for _, env := range ociEnvelopes {
		for _, key := range []string{"digest", "resolved_digest", "subject_digest", "referrer_digest"} {
			if d := str.PayloadStr(env.Payload, key); d != "" {
				if _, ok := seenDigest[d]; !ok {
					seenDigest[d] = struct{}{}
					digests = append(digests, d)
				}
			}
		}
	}
	if len(digests) == 0 {
		return nil, nil
	}
	docIDs, err := queryStringColumn(ctx, q, loadAttachedDocumentIDsByDigestSQL, array.Of(digests))
	if err != nil {
		return nil, err
	}
	if len(docIDs) == 0 {
		return nil, nil
	}
	return queryFactEnvelopes(ctx, q, loadActiveSBOMComponentsByDocSQL, array.Of(docIDs))
}
