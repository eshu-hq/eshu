// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"testing"

	cloudjoin "github.com/eshu-hq/eshu/go/internal/contract/cloud/join"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestAWSCloudStoresSatisfyLayer0Ports(t *testing.T) {
	t.Parallel()

	var _ cloudjoin.SiblingTargetLoader[facts.Envelope] = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.SiblingScopeLister = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.GlobalExposureTargetLoader[facts.Envelope] = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.CloudflareWAFLoader[facts.Envelope] = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.ECSTfstateLookup = ECSTfstateStore{}
}
