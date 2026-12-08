// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestBackfillCoversAWSSSMScopesAndHostApplicationFacts(t *testing.T) {
	t.Parallel()

	if !strings.Contains(listActiveAssetScopesSQL, "'aws-ssm://'") {
		t.Fatalf("listActiveAssetScopesSQL missing 'aws-ssm://' scope prefix:\n%s", listActiveAssetScopesSQL)
	}
	if !slices.Contains(backfillAssetFactKinds, cloud.SSMHostApplicationFactKind) {
		t.Fatalf("backfillAssetFactKinds = %v, missing %q", backfillAssetFactKinds, cloud.SSMHostApplicationFactKind)
	}
	if !slices.Contains(backfillStaticAssetFactKinds, cloud.SSMHostApplicationFactKind) {
		t.Fatalf("backfillStaticAssetFactKinds = %v, missing %q", backfillStaticAssetFactKinds, cloud.SSMHostApplicationFactKind)
	}
}
