// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"testing"

	sdktelemetrycontract "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var _ *Bootstrap = (*sdktelemetrycontract.Bootstrap)(nil)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every direct SDK alias exported by this package (contract.go and
	// logging.go) against its historic literal from base commit 93fdea6fba and
	// assert partitioned SDK lockstep with internal/telemetry/contract.
	// Indirect re-exports in compat_contract.go, compat_thirdparty.go, and
	// compat_observability.go are pinned in internal/telemetry/contract,
	// internal/telemetry/contract/thirdparty, and
	// internal/telemetry/contract/observability respectively and covered
	// transitively.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg:               "github.com/eshu-hq/eshu/go/internal/telemetry",
		SDKPkg:                 "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract",
		LocalDirectAliasesOnly: true,
		PeerPartitionPkgs: []string{
			"github.com/eshu-hq/eshu/go/internal/telemetry/contract",
		},
		Pins: sdklockstep.MergePins(t, sdkAliasAttrPins(), sdkAliasSpanPins()),
	})
}
