// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"testing"
	"time"

	sdkstatus "github.com/eshu-hq/eshu-sdk/runtimecontract/status"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var (
	_ *ActiveWorkSource                    = (*sdkstatus.ActiveWorkSource)(nil)
	_ *ActiveWorkSourceJSON                = (*sdkstatus.ActiveWorkSourceJSON)(nil)
	_ *AnswerNarrationStatus               = (*sdkstatus.AnswerNarrationStatus)(nil)
	_ *CoordinatorRecentFailures           = (*sdkstatus.CoordinatorRecentFailures)(nil)
	_ *CoordinatorSnapshot                 = (*sdkstatus.CoordinatorSnapshot)(nil)
	_ *DomainBacklog                       = (*sdkstatus.DomainBacklog)(nil)
	_ *DomainDeadLetter                    = (*sdkstatus.DomainDeadLetter)(nil)
	_ *FlowSummary                         = (*sdkstatus.FlowSummary)(nil)
	_ *GenerationHistorySnapshot           = (*sdkstatus.GenerationHistorySnapshot)(nil)
	_ *HTTPHandlerOptions                  = (*sdkstatus.HTTPHandlerOptions)(nil)
	_ *HealthSummary                       = (*sdkstatus.HealthSummary)(nil)
	_ *IndexRetirementReader               = (*sdkstatus.IndexRetirementReader)(nil)
	_ *InfraInventorySnapshot              = (*sdkstatus.InfraInventorySnapshot)(nil)
	_ *LiveActivityRow                     = (*sdkstatus.LiveActivityRow)(nil)
	_ *OperationsReport                    = (*sdkstatus.OperationsReport)(nil)
	_ *OperatorCollectorFamily             = (*sdkstatus.OperatorCollectorFamily)(nil)
	_ *OperatorControlPlane                = (*sdkstatus.OperatorControlPlane)(nil)
	_ *OperatorDeadLetters                 = (*sdkstatus.OperatorDeadLetters)(nil)
	_ *OperatorQueueView                   = (*sdkstatus.OperatorQueueView)(nil)
	_ *Options                             = (*sdkstatus.Options)(nil)
	_ *ProducerActivitySnapshot            = (*sdkstatus.ProducerActivitySnapshot)(nil)
	_ *QueueSnapshot                       = (*sdkstatus.QueueSnapshot)(nil)
	_ *RawSnapshot                         = (*sdkstatus.RawSnapshot)(nil)
	_ *Reader                              = (*sdkstatus.Reader)(nil)
	_ *ReadinessChecker                    = (*sdkstatus.ReadinessChecker)(nil)
	_ *RegistryCollectorSnapshot           = (*sdkstatus.RegistryCollectorSnapshot)(nil)
	_ *RegistryMetadataTargetCount         = (*sdkstatus.RegistryMetadataTargetCount)(nil)
	_ *Report                              = (*sdkstatus.Report)(nil)
	_ *RepositoryFreshnessGeneration       = (*sdkstatus.RepositoryFreshnessGeneration)(nil)
	_ *RepositoryFreshnessOutstanding      = (*sdkstatus.RepositoryFreshnessOutstanding)(nil)
	_ *RepositoryFreshnessPendingDomain    = (*sdkstatus.RepositoryFreshnessPendingDomain)(nil)
	_ *RepositoryFreshnessRetirement       = (*sdkstatus.RepositoryFreshnessRetirement)(nil)
	_ *RepositoryFreshnessSelection        = (*sdkstatus.RepositoryFreshnessSelection)(nil)
	_ *RepositoryFreshnessSharedEnrichment = (*sdkstatus.RepositoryFreshnessSharedEnrichment)(nil)
	_ *RepositoryFreshnessSnapshot         = (*sdkstatus.RepositoryFreshnessSnapshot)(nil)
	_ *RepositoryFreshnessStages           = (*sdkstatus.RepositoryFreshnessStages)(nil)
	_ *RepositoryFreshnessUnobservedPush   = (*sdkstatus.RepositoryFreshnessUnobservedPush)(nil)
	_ *RepositoryFreshnessVerdict          = (*sdkstatus.RepositoryFreshnessVerdict)(nil)
	_ *RepositorySelectionCounts           = (*sdkstatus.RepositorySelectionCounts)(nil)
	_ *RetirementSummary                   = (*sdkstatus.RetirementSummary)(nil)
	_ *RetryPolicySummary                  = (*sdkstatus.RetryPolicySummary)(nil)
	_ *ScopeActivitySnapshot               = (*sdkstatus.ScopeActivitySnapshot)(nil)
	_ *SnapshotMode                        = (*sdkstatus.SnapshotMode)(nil)
	_ *SnapshotSelection                   = (*sdkstatus.SnapshotSelection)(nil)
	_ *StageStatusCount                    = (*sdkstatus.StageStatusCount)(nil)
	_ *StageSummary                        = (*sdkstatus.StageSummary)(nil)
	_ *StatusReadAdmission                 = (*sdkstatus.StatusReadAdmission)(nil)
	_ *SupplyChainStuckPartialScope        = (*sdkstatus.SupplyChainStuckPartialScope)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status",
		Pins: map[string]sdklockstep.Pin{
			"ActiveWorkReasonDecode":                   {Local: ActiveWorkReasonDecode, SDK: sdkstatus.ActiveWorkReasonDecode, Want: "decode"},
			"ActiveWorkReasonFlagOff":                  {Local: ActiveWorkReasonFlagOff, SDK: sdkstatus.ActiveWorkReasonFlagOff, Want: "flag_off"},
			"ActiveWorkReasonFresh":                    {Local: ActiveWorkReasonFresh, SDK: sdkstatus.ActiveWorkReasonFresh, Want: "fresh"},
			"ActiveWorkReasonMissing":                  {Local: ActiveWorkReasonMissing, SDK: sdkstatus.ActiveWorkReasonMissing, Want: "missing"},
			"ActiveWorkReasonNotInstalled":             {Local: ActiveWorkReasonNotInstalled, SDK: sdkstatus.ActiveWorkReasonNotInstalled, Want: "not_installed"},
			"ActiveWorkReasonRowCount":                 {Local: ActiveWorkReasonRowCount, SDK: sdkstatus.ActiveWorkReasonRowCount, Want: "row_count"},
			"ActiveWorkReasonStale":                    {Local: ActiveWorkReasonStale, SDK: sdkstatus.ActiveWorkReasonStale, Want: "stale"},
			"ActiveWorkReasonVersion":                  {Local: ActiveWorkReasonVersion, SDK: sdkstatus.ActiveWorkReasonVersion, Want: "version"},
			"ActiveWorkSourceLastRow":                  {Local: ActiveWorkSourceLastRow, SDK: sdkstatus.ActiveWorkSourceLastRow, Want: "last_row"},
			"ActiveWorkSourceLive":                     {Local: ActiveWorkSourceLive, SDK: sdkstatus.ActiveWorkSourceLive, Want: "live"},
			"ActiveWorkSourceLiveFallback":             {Local: ActiveWorkSourceLiveFallback, SDK: sdkstatus.ActiveWorkSourceLiveFallback, Want: "live_fallback"},
			"ActiveWorkSourceModel":                    {Local: ActiveWorkSourceModel, SDK: sdkstatus.ActiveWorkSourceModel, Want: "model"},
			"ActiveWorkSourceZero":                     {Local: ActiveWorkSourceZero, SDK: sdkstatus.ActiveWorkSourceZero, Want: "zero"},
			"AnswerNarrationAvailable":                 {Local: AnswerNarrationAvailable, SDK: sdkstatus.AnswerNarrationAvailable, Want: "available"},
			"AnswerNarrationDisabled":                  {Local: AnswerNarrationDisabled, SDK: sdkstatus.AnswerNarrationDisabled, Want: "disabled"},
			"AnswerNarrationProviderUnavailable":       {Local: AnswerNarrationProviderUnavailable, SDK: sdkstatus.AnswerNarrationProviderUnavailable, Want: "provider_unavailable"},
			"AnswerNarrationReasonAvailable":           {Local: AnswerNarrationReasonAvailable, SDK: sdkstatus.AnswerNarrationReasonAvailable, Want: "available"},
			"AnswerNarrationReasonBudgetExhausted":     {Local: AnswerNarrationReasonBudgetExhausted, SDK: sdkstatus.AnswerNarrationReasonBudgetExhausted, Want: "budget_exhausted"},
			"AnswerNarrationReasonDisabledByDefault":   {Local: AnswerNarrationReasonDisabledByDefault, SDK: sdkstatus.AnswerNarrationReasonDisabledByDefault, Want: "disabled_by_default"},
			"AnswerNarrationReasonInvalidState":        {Local: AnswerNarrationReasonInvalidState, SDK: sdkstatus.AnswerNarrationReasonInvalidState, Want: "invalid_answer_narration_state"},
			"AnswerNarrationReasonPolicyDenied":        {Local: AnswerNarrationReasonPolicyDenied, SDK: sdkstatus.AnswerNarrationReasonPolicyDenied, Want: "policy_denied"},
			"AnswerNarrationReasonProviderUnavailable": {Local: AnswerNarrationReasonProviderUnavailable, SDK: sdkstatus.AnswerNarrationReasonProviderUnavailable, Want: "provider_unavailable"},
			"AnswerNarrationReasonTimeout":             {Local: AnswerNarrationReasonTimeout, SDK: sdkstatus.AnswerNarrationReasonTimeout, Want: "timeout"},
			"AnswerNarrationReasonUnsafeOutput":        {Local: AnswerNarrationReasonUnsafeOutput, SDK: sdkstatus.AnswerNarrationReasonUnsafeOutput, Want: "unsafe_output"},
			"AnswerNarrationRetentionMetadataOnly":     {Local: AnswerNarrationRetentionMetadataOnly, SDK: sdkstatus.AnswerNarrationRetentionMetadataOnly, Want: "metadata_only"},
			"AnswerNarrationUnavailable":               {Local: AnswerNarrationUnavailable, SDK: sdkstatus.AnswerNarrationUnavailable, Want: "unavailable"},
			"ClientCanceledEvent":                      {Local: ClientCanceledEvent, SDK: sdkstatus.ClientCanceledEvent, Want: "eshu.request.client_canceled"},
			"LoadFailureMessage":                       {Local: LoadFailureMessage, SDK: sdkstatus.LoadFailureMessage, Want: "load status report failed"},
			"MaxOperatorDriftCollectorFamilies":        {Local: MaxOperatorDriftCollectorFamilies, SDK: sdkstatus.MaxOperatorDriftCollectorFamilies, Want: 64},
			"MaxSupplyChainStuckPartialReasons":        {Local: MaxSupplyChainStuckPartialReasons, SDK: sdkstatus.MaxSupplyChainStuckPartialReasons, Want: 10},
			"RenderFailureMessage":                     {Local: RenderFailureMessage, SDK: sdkstatus.RenderFailureMessage, Want: "render status report failed"},
			"RepositoryFreshnessBehind":                {Local: RepositoryFreshnessBehind, SDK: sdkstatus.RepositoryFreshnessBehind, Want: "behind"},
			"RepositoryFreshnessBuilding":              {Local: RepositoryFreshnessBuilding, SDK: sdkstatus.RepositoryFreshnessBuilding, Want: "building"},
			"RepositoryFreshnessCurrent":               {Local: RepositoryFreshnessCurrent, SDK: sdkstatus.RepositoryFreshnessCurrent, Want: "current"},
			"RepositoryFreshnessNotSelected":           {Local: RepositoryFreshnessNotSelected, SDK: sdkstatus.RepositoryFreshnessNotSelected, Want: "not_selected"},
			"RepositoryFreshnessRetired":               {Local: RepositoryFreshnessRetired, SDK: sdkstatus.RepositoryFreshnessRetired, Want: "retired"},
			"RepositoryFreshnessRetiring":              {Local: RepositoryFreshnessRetiring, SDK: sdkstatus.RepositoryFreshnessRetiring, Want: "retiring"},
			"RepositoryFreshnessUnknown":               {Local: RepositoryFreshnessUnknown, SDK: sdkstatus.RepositoryFreshnessUnknown, Want: "unknown"},
			"RepositoryFreshnessUnobserved":            {Local: RepositoryFreshnessUnobserved, SDK: sdkstatus.RepositoryFreshnessUnobserved, Want: "unobserved"},
			"SnapshotModeSemanticOnly":                 {Local: SnapshotModeSemanticOnly, SDK: sdkstatus.SnapshotModeSemanticOnly, Want: "semantic_only"},
			"SnapshotModeStandard":                     {Local: SnapshotModeStandard, SDK: sdkstatus.SnapshotModeStandard, Want: ""},
			"StatusClientClosedRequest":                {Local: StatusClientClosedRequest, SDK: sdkstatus.StatusClientClosedRequest, Want: 499},
			"StatusReadAdmissionContractVersion":       {Local: StatusReadAdmissionContractVersion, SDK: sdkstatus.StatusReadAdmissionContractVersion, Want: "v0"},
			"SupplyChainStuckPartialDegradedAfter":     {Local: SupplyChainStuckPartialDegradedAfter, SDK: sdkstatus.SupplyChainStuckPartialDegradedAfter, Want: 24 * time.Hour},
		},
	})
}
