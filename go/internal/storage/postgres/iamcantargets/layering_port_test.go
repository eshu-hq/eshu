// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iamcantargets

import (
	"testing"

	iamcan "github.com/eshu-hq/eshu/go/internal/contract/aws/iam"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestStoreSatisfiesLayer0CrossScopeTargetLoader(t *testing.T) {
	t.Parallel()

	var _ iamcan.CrossScopeTargetLoader[facts.Envelope] = Store{}
}
