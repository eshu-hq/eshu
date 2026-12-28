// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore

import (
	"context"
	"testing"
)

// TestLoadActiveXRDJoinKeysToleratesExactInt64 proves an XRD payload
// carrying a >2^53 integer alongside its string entity_metadata still
// contributes its join keys through the exact fact decoder. The consumer
// reads only string metadata, so exactness is not observable in the keys;
// this pins that such rows are not skipped as undecodable.
func TestLoadActiveXRDJoinKeysToleratesExactInt64(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"entity_id":"xrd:s3","entity_type":"CrossplaneXRD","exact_metric":9007199254740993,` +
		`"entity_metadata":{"group":"platform.example.com","kind":"XS3Bucket","claim_kind":"S3Bucket"}}`)
	sweeper := CrossplaneSatisfiedByRedriveSweeper{DB: xrdPayloadDB{payloads: [][]byte{raw}}}
	keys, err := sweeper.loadActiveXRDJoinKeys(context.Background(), "xrd-scope", "xrd-gen")
	if err != nil {
		t.Fatalf("loadActiveXRDJoinKeys() error = %v", err)
	}
	if len(keys.claimKeys) != 2 {
		t.Fatalf("loadActiveXRDJoinKeys() claimKeys = %d, want 2 (claim + composite)", len(keys.claimKeys))
	}
	if len(keys.compositeKeys) != 1 || keys.compositeKeys[0].xrdUID != "xrd:s3" {
		t.Fatalf("loadActiveXRDJoinKeys() compositeKeys = %+v, want 1 with xrd:s3", keys.compositeKeys)
	}
}
