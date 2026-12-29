// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	apphandlers "github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"

	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	dnscloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/dns"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	cloudflarecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloudflare"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestCloudInventoryAdmissionWiringEnablesTerraformOriginAndStateLookup(t *testing.T) {
	t.Parallel()

	evidenceLoader, _, _, _, _, _ := apphandlers.CloudInventoryAdmissionWiring(nil, nil, nil)
	if !evidenceLoader.IncludeTerraformStateEvidence {
		t.Fatal("IncludeTerraformStateEvidence = false, want true")
	}
	if evidenceLoader.ConfigResolver == nil {
		t.Fatal("ConfigResolver = nil, want non-nil resolver")
	}
	if evidenceLoader.OverlaidConfig == nil {
		t.Fatal("OverlaidConfig = nil, want non-nil overlaid config loader")
	}

	handlers, stateLookup := apphandlers.BuildCloudInventoryHandlers(nil, nil, nil)
	if handlers.CloudInventoryEvidenceLoader == nil || stateLookup == nil {
		t.Fatal("expected non-nil CloudInventoryEvidenceLoader and StateARNLookup")
	}

	writers := appgraph.NewCanonicalWritersWithGates(nil, nil, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.AppliedAsEdge == nil || writers.AppliedCrossStackEdge == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().AppliedAsEdge / appliedCrossStackEdge = nil, want non-nil")
	}
	if writers.DNSRecord == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().DNSRecord = nil, want non-nil")
	}
	if writers.Cloudflare == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().Cloudflare = nil, want non-nil")
	}
	if writers.IncidentFinding == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().incidentFinding = nil, want non-nil")
	}
	if got := apphandlers.NewIncidentFindingProjector(nil, writers, nil, nil); got != nil {
		t.Fatalf("handlers.NewIncidentFindingProjector with nil graphReader = %#v, want nil", got)
	}
	wiredBridge := apphandlers.NewIncidentFindingProjector(nil, writers, stubCypherReader{}, &telemetry.Instruments{})
	if wiredBridge == nil || wiredBridge.Keys == nil || wiredBridge.Findings == nil || wiredBridge.Writer != writers.IncidentFinding {
		t.Fatalf("handlers.NewIncidentFindingProjector wired = %#v, want non-nil Keys/Findings/Writer", wiredBridge)
	}

	wiredInst := &telemetry.Instruments{}
	wiredLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	crossStackLookup, ok := apphandlers.TerraformStateCrossStackLookupFor(nil, wiredInst, wiredLogger).(pgtfstate.CrossStackStore)
	if !ok {
		t.Fatal("apphandlers.TerraformStateCrossStackLookupFor() did not return pgtfstate.CrossStackStore")
	}
	if crossStackLookup.DriftLoader.OverlaidConfig == nil {
		t.Fatal("apphandlers.TerraformStateCrossStackLookupFor().DriftLoader.OverlaidConfig = nil, want wired delta overlay")
	}
	if crossStackLookup.Instruments != wiredInst || crossStackLookup.Logger != wiredLogger {
		t.Fatal("apphandlers.TerraformStateCrossStackLookupFor() did not wire Instruments and Logger onto CrossStackStore")
	}

	reg, err := reducer.NewDefaultRegistry(reducer.DefaultHandlers{
		FactLoader:                                 postgres.NewFactStore(nil),
		AppliedAsEdgeWriter:                        writers.AppliedAsEdge,
		TerraformStateCloudARNLookup:               stateLookup,
		TerraformStateNodeExistence:                tfstatecloud.GraphStateNodeExistenceLookup{Graph: stubCypherReader{}},
		TerraformStateCrossStackLookup:             pgtfstate.NewCrossStackStore(nil),
		TerraformStateCrossStackEdgeWriter:         writers.AppliedCrossStackEdge,
		DNSRecordStore:                             clouddns.NewStore(nil),
		DNSRecordGraphWriter:                       writers.DNSRecord,
		IndirectExposureWriter:                     writers.IndirectExposure,
		ToxicCombinationWriter:                     appgraph.ToxicCombinationReducerAdapter{Writer: writers.ToxicCombination},
		IAMBroadGrantWriter:                        writers.IAMBroadGrant,
		CloudResourceNodeWriter:                    writers.CloudResourceNode,
		CloudflareOriginLookup:                     pgcloudflare.NewOriginCandidateStore(nil),
		CloudflareGraphWriter:                      writers.Cloudflare,
		CloudSecurityFindingResourceLookup:         cloudsecurityfinding.GraphResourceLookup{Graph: stubCypherReader{}},
		CloudSecurityFindingGraphWriter:            writers.CloudSecurityFinding,
		CloudSecurityFindingDelegatedAdminAccounts: map[string]struct{}{"111111111111": {}},
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry: %v", err)
	}
	if writers.IndirectExposure == nil {
		t.Fatal("writers.IndirectExposure = nil, want non-nil IndirectExposureLockedWriter")
	}
	if writers.ToxicCombination == nil {
		t.Fatal("writers.ToxicCombination = nil, want non-nil ToxicCombinationWriter")
	}
	if writers.IAMBroadGrant == nil {
		t.Fatal("writers.IAMBroadGrant = nil, want non-nil WildcardScopeWriter")
	}
	def, ok := reg.Definition(reducer.DomainTerraformStateCloudMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainTerraformStateCloudMaterialization)
	}
	h, ok := def.Handler.(tfstatecloud.Handler)
	if !ok {
		t.Fatalf("handler type = %T, want tfstatecloud.Handler", def.Handler)
	}
	if h.CrossStackLookup == nil || h.CrossStackEdgeWriter == nil || h.TargetNodeExistence == nil {
		t.Fatal("expected Phase 2 CrossStackLookup, CrossStackEdgeWriter, and TargetNodeExistence wired")
	}
	if h.StateNodeExistence == nil {
		t.Fatal("tfstatecloud.Handler.StateNodeExistence = nil, want non-nil GraphStateNodeExistenceLookup")
	}
	if _, err := h.StateNodeExistence.ExistingTerraformStateResourceUIDs(context.Background(), []string{"tsr-1"}); err != nil {
		t.Fatalf("ExistingTerraformStateResourceUIDs() error = %v", err)
	}
	dnsDef, ok := reg.Definition(reducer.DomainDNSRecordMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainDNSRecordMaterialization)
	}
	if _, ok := dnsDef.Handler.(dnscloud.Handler); !ok {
		t.Fatalf("handler type = %T, want dnscloud.Handler", dnsDef.Handler)
	}
	cfDef, ok := reg.Definition(reducer.DomainCloudflareResourceMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainCloudflareResourceMaterialization)
	}
	if _, ok := cfDef.Handler.(cloudflarecloud.Handler); !ok {
		t.Fatalf("handler type = %T, want cloudflarecloud.Handler", cfDef.Handler)
	}
	if writers.CloudSecurityFinding == nil {
		t.Fatal("writers.CloudSecurityFinding = nil, want non-nil cypher GraphWriter")
	}
	sfDef, ok := reg.Definition(reducer.DomainCloudSecurityFindingMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainCloudSecurityFindingMaterialization)
	}
	sfHandler, ok := sfDef.Handler.(cloudsecurityfinding.Handler)
	if !ok || sfHandler.GraphWriter == nil || sfHandler.ResourceLookup == nil {
		t.Fatalf("handler = %#v, want wired cloudsecurityfinding.Handler", sfDef.Handler)
	}
	if _, ok := sfHandler.DelegatedAdminAccounts["111111111111"]; !ok || len(sfHandler.DelegatedAdminAccounts) != 1 {
		t.Fatalf("sfHandler.DelegatedAdminAccounts = %v, want {111111111111}", sfHandler.DelegatedAdminAccounts)
	}

	probeDB := &retractWiringDB{refuseBegin: true}
	_, lockGate := appgraph.NewOwnerGates(probeDB, nil)
	lockedWriters := appgraph.NewCanonicalWritersWithGates(nil, nil, 0, (*graphowner.Gate)(nil), lockGate, search.On)
	if err := lockedWriters.Cloudflare.WriteCloudflareNodeProperties(
		context.Background(),
		[]map[string]any{{"uid": "cloudflare:cf1:global:cloudflare_zone:z1"}},
		"cloudflare:cf1:global",
		"gen-1",
		"reducer/cloudflare-resource",
	); err == nil || !containsAny(err.Error(), "refuse retract transaction begin", "begin lock-only transaction") {
		t.Fatalf("WriteCloudflareNodeProperties() through LockOnlyGate error = %v, want lock-only begin failure", err)
	}
	if err := lockedWriters.CloudSecurityFinding.WriteGuardDutyDetectorArchivedSummaries(
		context.Background(),
		[]secfinding.DetectorArchivedSummary{{
			DetectorUID:          "aws:123456789012:us-east-1:aws_guardduty_detector:det-1",
			GenerationID:         "gen-1",
			ArchivedFindingCount: 4,
		}},
	); err == nil || !containsAny(err.Error(), "refuse retract transaction begin", "begin lock-only transaction") {
		t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() through LockOnlyGate error = %v, want lock-only begin failure", err)
	}
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
	}
	return false
}

// TestBuildReducerServiceWiresCloudSecurityFindingGraphReader pins the
// production composition root: buildReducerService must pass a non-nil
// PostureExistenceReader to cypherfinding.NewGraphWriter so cross-scope
// coalescing and contributing-scope retraction downgrade surviving nodes rather
// than falling back to the no-reader DETACH DELETE path.
func TestBuildReducerServiceWiresCloudSecurityFindingGraphReader(t *testing.T) {
	t.Parallel()

	database := &fakeReducerDB{}
	graph := &recordingEdgeGraphReader{}
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		postgres.NewSharedIntentStore(database), stubCypherReader{}, graph,
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == repositoryRetirementRunnerEnabledEnv {
				return "false"
			}
			return ""
		}), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	now := time.Now().UTC()
	const scopeID = "aws:111111111111:us-east-1:guardduty"
	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "cloud-security-finding-reader-wiring",
		Domain:          reducer.DomainCloudSecurityFindingMaterialization,
		ScopeID:         scopeID,
		GenerationID:    "generation-456",
		SourceSystem:    "aws",
		Cause:           "facts projected",
		AttemptCount:    2,
		RelatedScopeIDs: []string{scopeID},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducer.IntentStatusPending,
	})
	if execErr != nil && !strings.Contains(execErr.Error(), "cloudposture store requires a transactional database") {
		t.Fatalf("Executor.Execute() error = %v, want nil or non-tx cloudposture stub error", execErr)
	}

	var sawScopeLookup, sawAccountLookup, sawContributingScopeLookup bool
	graph.mu.Lock()
	for _, call := range graph.calls {
		if strings.Contains(call.cypher, "f.scope_id IN $scope_ids") {
			sawScopeLookup = true
		}
		if strings.Contains(call.cypher, "f.account_id IN $account_ids") {
			sawAccountLookup = true
		}
		if strings.Contains(call.cypher, "any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids)") {
			sawContributingScopeLookup = true
		}
	}
	graph.mu.Unlock()
	if !sawScopeLookup || !sawAccountLookup || !sawContributingScopeLookup {
		t.Fatalf("cloud security finding GraphWriter reader probes missing: scope=%v account=%v contributing=%v\n%s",
			sawScopeLookup, sawAccountLookup, sawContributingScopeLookup, graph.describe())
	}
}
