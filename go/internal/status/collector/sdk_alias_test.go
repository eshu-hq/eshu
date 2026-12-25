// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/runtimecontract/status/collector"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var (
	_ *AcknowledgedFailure          = (*sdkcollector.AcknowledgedFailure)(nil)
	_ *AcknowledgedFailureJSON      = (*sdkcollector.AcknowledgedFailureJSON)(nil)
	_ *BackpressureJSON             = (*sdkcollector.BackpressureJSON)(nil)
	_ *BackpressureSnapshot         = (*sdkcollector.BackpressureSnapshot)(nil)
	_ *CatalogEntry                 = (*sdkcollector.CatalogEntry)(nil)
	_ *Evidence                     = (*sdkcollector.Evidence)(nil)
	_ *FactEvidence                 = (*sdkcollector.FactEvidence)(nil)
	_ *FamilyProof                  = (*sdkcollector.FamilyProof)(nil)
	_ *GenerationDeadLetterJSON     = (*sdkcollector.GenerationDeadLetterJSON)(nil)
	_ *GenerationDeadLetterSnapshot = (*sdkcollector.GenerationDeadLetterSnapshot)(nil)
	_ *InstanceSummary              = (*sdkcollector.InstanceSummary)(nil)
	_ *PromotionOptions             = (*sdkcollector.PromotionOptions)(nil)
	_ *PromotionProof               = (*sdkcollector.PromotionProof)(nil)
	_ *PromotionProofJSON           = (*sdkcollector.PromotionProofJSON)(nil)
	_ *RetiredInstance              = (*sdkcollector.RetiredInstance)(nil)
	_ *RetiredInstanceJSON          = (*sdkcollector.RetiredInstanceJSON)(nil)
	_ *RuntimeStatus                = (*sdkcollector.RuntimeStatus)(nil)
	_ *RuntimeStatusJSON            = (*sdkcollector.RuntimeStatusJSON)(nil)
	_ *SourcePacingJSON             = (*sdkcollector.SourcePacingJSON)(nil)
	_ *SourcePacingSnapshot         = (*sdkcollector.SourcePacingSnapshot)(nil)
	_ *TerminalFailure              = (*sdkcollector.TerminalFailure)(nil)
	_ *VulnerabilitySourceJSON      = (*sdkcollector.VulnerabilitySourceJSON)(nil)
	_ *VulnerabilitySourceState     = (*sdkcollector.VulnerabilitySourceState)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/collector",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/collector",
		Pins: map[string]sdklockstep.Pin{
			"CollectorClaimDirect":         {Local: CollectorClaimDirect, SDK: sdkcollector.CollectorClaimDirect, Want: "direct"},
			"CollectorClaimDriven":         {Local: CollectorClaimDriven, SDK: sdkcollector.CollectorClaimDriven, Want: "claim_driven"},
			"CollectorClaimNone":           {Local: CollectorClaimNone, SDK: sdkcollector.CollectorClaimNone, Want: "none"},
			"CollectorClaimRegistration":   {Local: CollectorClaimRegistration, SDK: sdkcollector.CollectorClaimRegistration, Want: "registration_only"},
			"DefaultPromotionStaleAfter":   {Local: DefaultPromotionStaleAfter, SDK: sdkcollector.DefaultPromotionStaleAfter, Want: 24 * time.Hour},
			"EvidenceSourceCleanScan":      {Local: EvidenceSourceCleanScan, SDK: sdkcollector.EvidenceSourceCleanScan, Want: "clean_scan"},
			"ExtensionDefinedFailureToken": {Local: ExtensionDefinedFailureToken, SDK: sdkcollector.ExtensionDefinedFailureToken, Want: "extension_defined"},
			"PromotionDisabled":            {Local: PromotionDisabled, SDK: sdkcollector.PromotionDisabled, Want: "disabled"},
			"PromotionFailed":              {Local: PromotionFailed, SDK: sdkcollector.PromotionFailed, Want: "failed"},
			"PromotionGated":               {Local: PromotionGated, SDK: sdkcollector.PromotionGated, Want: "gated"},
			"PromotionImplemented":         {Local: PromotionImplemented, SDK: sdkcollector.PromotionImplemented, Want: "implemented"},
			"PromotionPartial":             {Local: PromotionPartial, SDK: sdkcollector.PromotionPartial, Want: "partial"},
			"PromotionPermissionHidden":    {Local: PromotionPermissionHidden, SDK: sdkcollector.PromotionPermissionHidden, Want: "permission_hidden"},
			"PromotionStale":               {Local: PromotionStale, SDK: sdkcollector.PromotionStale, Want: "stale"},
			"PromotionUnsupported":         {Local: PromotionUnsupported, SDK: sdkcollector.PromotionUnsupported, Want: "unsupported"},
			"ReadbackAvailable":            {Local: ReadbackAvailable, SDK: sdkcollector.ReadbackAvailable, Want: "available"},
			"ReadbackPending":              {Local: ReadbackPending, SDK: sdkcollector.ReadbackPending, Want: "pending"},
			"ReadbackUnavailable":          {Local: ReadbackUnavailable, SDK: sdkcollector.ReadbackUnavailable, Want: "unavailable"},
			"RuntimeCoordinatorManaged":    {Local: RuntimeCoordinatorManaged, SDK: sdkcollector.RuntimeCoordinatorManaged, Want: "coordinator_managed"},
			"RuntimeDirectMode":            {Local: RuntimeDirectMode, SDK: sdkcollector.RuntimeDirectMode, Want: "direct_mode"},
			"RuntimeDisabled":              {Local: RuntimeDisabled, SDK: sdkcollector.RuntimeDisabled, Want: "disabled"},
			"RuntimeProfileGated":          {Local: RuntimeProfileGated, SDK: sdkcollector.RuntimeProfileGated, Want: "profile_gated"},
			"RuntimeUnregistered":          {Local: RuntimeUnregistered, SDK: sdkcollector.RuntimeUnregistered, Want: "unregistered"},
			"UnknownFailureToken":          {Local: UnknownFailureToken, SDK: sdkcollector.UnknownFailureToken, Want: "unknown"},
		},
	})
}
