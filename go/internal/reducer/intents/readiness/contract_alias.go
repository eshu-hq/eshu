// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readiness

import (
	"time"

	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// Keyspace aliases the Layer 0 contract definition.
type Keyspace = phasecontract.Keyspace

// Phase aliases the Layer 0 contract definition.
type Phase = phasecontract.Phase

// PhaseKey aliases the Layer 0 contract definition.
type PhaseKey = phasecontract.PhaseKey

// PhaseState aliases the Layer 0 contract definition.
type PhaseState = phasecontract.PhaseState

// PhasePublisher aliases the Layer 0 contract port.
type PhasePublisher = phasecontract.PhasePublisher

// PhaseRepair aliases the Layer 0 contract definition.
type PhaseRepair = phasecontract.PhaseRepair

// PhaseRepairQueue aliases the Layer 0 contract port.
type PhaseRepairQueue = phasecontract.PhaseRepairQueue

// IntentAnchor aliases the Layer 0 contract definition.
type IntentAnchor = phasecontract.IntentAnchor

// EndpointPresenceRow aliases the Layer 0 contract definition.
type EndpointPresenceRow = phasecontract.EndpointPresenceRow

// EndpointPresenceWriter aliases the Layer 0 contract port.
type EndpointPresenceWriter = phasecontract.EndpointPresenceWriter

// EndpointPresenceLookup aliases the Layer 0 contract port.
type EndpointPresenceLookup = phasecontract.EndpointPresenceLookup

// ReadinessLookup aliases the Layer 0 contract port.
type ReadinessLookup = phasecontract.ReadinessLookup

// ReadinessPrefetch aliases the Layer 0 contract port.
type ReadinessPrefetch = phasecontract.ReadinessPrefetch

// Keyspace constants aliasing the Layer 0 definitions.
const (
	KeyspaceCodeEntitiesUID          = phasecontract.KeyspaceCodeEntitiesUID
	KeyspaceServiceUID               = phasecontract.KeyspaceServiceUID
	KeyspaceDeployableUnitUID        = phasecontract.KeyspaceDeployableUnitUID
	KeyspaceTerraformResourceUID     = phasecontract.KeyspaceTerraformResourceUID
	KeyspaceTerraformModuleUID       = phasecontract.KeyspaceTerraformModuleUID
	KeyspaceCloudResourceUID         = phasecontract.KeyspaceCloudResourceUID
	KeyspaceKubernetesWorkloadUID    = phasecontract.KeyspaceKubernetesWorkloadUID
	KeyspaceSecurityGroupEndpointUID = phasecontract.KeyspaceSecurityGroupEndpointUID
	KeyspaceSecurityGroupRuleUID     = phasecontract.KeyspaceSecurityGroupRuleUID
	KeyspaceWebhookEventUID          = phasecontract.KeyspaceWebhookEventUID
	KeyspaceCrossRepoEvidence        = phasecontract.KeyspaceCrossRepoEvidence
	KeyspaceAPIEndpointRepoPath      = phasecontract.KeyspaceAPIEndpointRepoPath
	KeyspaceRepoWorkloadPresence     = phasecontract.KeyspaceRepoWorkloadPresence
)

// Phase constants aliasing the Layer 0 definitions.
const (
	PhaseCanonicalNodesCommitted   = phasecontract.PhaseCanonicalNodesCommitted
	PhaseDeployableUnitCorrelation = phasecontract.PhaseDeployableUnitCorrelation
	PhaseSemanticNodesCommitted    = phasecontract.PhaseSemanticNodesCommitted
	PhaseBackwardEvidenceCommitted = phasecontract.PhaseBackwardEvidenceCommitted
	PhaseDeploymentMapping         = phasecontract.PhaseDeploymentMapping
	PhaseWorkloadMaterialization   = phasecontract.PhaseWorkloadMaterialization
	PhaseCrossSourceAnchorReady    = phasecontract.PhaseCrossSourceAnchorReady
)

// AcceptanceUnitID aliases the Layer 0 derivation.
var AcceptanceUnitID = phasecontract.AcceptanceUnitID

// KeyFromScope aliases the Layer 0 derivation.
var KeyFromScope = phasecontract.KeyFromScope

// PublishEndpointPresence aliases the Layer 0 publisher.
var PublishEndpointPresence = phasecontract.PublishEndpointPresence

// PhaseRepairsFromStates aliases the Layer 0 conversion.
var PhaseRepairsFromStates = phasecontract.PhaseRepairsFromStates

// StateForIntent aliases the Layer 0 derivation.
var StateForIntent = phasecontract.StateForIntent

// StateForIntentValue builds the readiness publication for one durable
// reducercontract.Intent value by adapting it to a contract IntentAnchor.
func StateForIntentValue(
	intent reducercontract.Intent,
	keyspace Keyspace,
	phase Phase,
	observedAt time.Time,
) (PhaseState, bool) {
	return phasecontract.StateForIntent(
		phasecontract.IntentAnchor{
			ScopeID:      intent.ScopeID,
			GenerationID: intent.GenerationID,
			EntityKeys:   intent.EntityKeys,
		},
		keyspace,
		phase,
		observedAt,
	)
}
