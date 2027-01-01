// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/security/group"
)

// appendSecurityGroupEndpointDomain registers the additive security-group
// endpoint node materialization domain (issue #1135 PR2a) when its node writer
// and the fact loader are both wired. It is additive — registering the domain
// without a node writer would silently drop every aws_security_group_rule
// endpoint before it reached the graph — so the registration is gated on both
// dependencies, mirroring the AWS resource and Kubernetes workload node domains.
func appendSecurityGroupEndpointDomain(definitions []DomainDefinition, _ DefaultHandlers) []DomainDefinition {
	// security_group_cidr now registers through appendRulePackDomains.
	return definitions
}

// appendSecurityGroupReachabilityDomains registers the Option D reachability
// edge domain (issue #1135 PR2b) when its writer and the fact loader are wired.
// security_group_rule now registers through appendRulePackDomains and publishes
// the security_group_rule_uid readiness phase the edge domain gates on.
func appendSecurityGroupReachabilityDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader != nil && handlers.SecurityGroupReachabilityWriter != nil {
		edges := group.ReachabilityMaterializationDomainDefinition()
		edges.Handler = group.SecurityGroupReachabilityMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			Writer:               handlers.SecurityGroupReachabilityWriter,
			LateralWriter:        handlers.VPCLateralReachabilityWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			// reducercontract.ProjectedSourceLedger (issue #4858, #4881) is shared with the AWS,
			// Azure, GCP relationship, and observability-coverage handlers; this
			// handler keys its own ledger rows by its distinct evidence_source
			// string, so sharing the one store instance is safe.
			Ledger:      handlers.ProjectedSourceLedger,
			Tracer:      handlers.Tracer,
			Instruments: handlers.Instruments,
		}
		definitions = append(definitions, edges)
	}
	return definitions
}
