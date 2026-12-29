// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"testing"

	cloudtfstate "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
)

func TestTFStateCrossStackLoaderSatisfiesLayer0Port(t *testing.T) {
	t.Parallel()

	var _ cloudtfstate.CrossStackLookup = CrossStackStore{}
}
