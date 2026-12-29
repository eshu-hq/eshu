// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/function/summary"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/refresh"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem"
)

// appendIncidentAndCodeEvidenceAdditiveDomains registers the incident-routing,
// code-evidence, and deployable-unit correlation domains: incident routing,
// code taint evidence, code interprocedural evidence, code function summaries,
// incident-repository correlation, the work item read model (#12262), and
// deployable-unit correlation. Each
// registration is gated on its explicit evidence loader / writer (or handler)
// so the runtime never registers a domain without a durable publication path.
// Append order matches the original monolithic appendAdditiveDomainDefinitions;
// registration is keyed by Domain so order is not runtime-observable.
func appendIncidentAndCodeEvidenceAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.IncidentRoutingEvidenceLoader != nil && handlers.IncidentRoutingEvidenceWriter != nil {
		incidentRouting := incidentRoutingMaterializationDomainDefinition()
		handler := incident.IncidentRoutingMaterializationHandler{
			Loader:               handlers.IncidentRoutingEvidenceLoader,
			Writer:               handlers.IncidentRoutingEvidenceWriter,
			ReadModelProjector:   handlers.IncidentReadModelProjector,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Instruments:          handlers.Instruments,
		}
		if handlers.WorkItemGraphProjector != nil {
			handler.WorkItemTracking = handlers.WorkItemGraphProjector
		}
		if handlers.IncidentFindingProjector != nil {
			handler.FindingCorrelation = handlers.IncidentFindingProjector
		}
		incidentRouting.Handler = handler
		definitions = append(definitions, incidentRouting)
	}
	if handlers.CodeTaintEvidenceLoader != nil && handlers.CodeTaintEvidenceWriter != nil {
		codeTaint := taint.EvidenceDomainDefinition()
		codeTaint.Handler = taint.EvidenceHandler{
			Loader:               handlers.CodeTaintEvidenceLoader,
			Writer:               handlers.CodeTaintEvidenceWriter,
			Ledger:               handlers.CodeTaintEvidenceProjectedNodeLedger,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, codeTaint)
	}
	if handlers.CodeInterprocEvidenceLoader != nil && handlers.CodeInterprocEvidenceWriter != nil {
		codeInterproc := taint.InterprocEvidenceDomainDefinition()
		codeInterproc.Handler = taint.InterprocEvidenceHandler{
			Loader:               handlers.CodeInterprocEvidenceLoader,
			Writer:               handlers.CodeInterprocEvidenceWriter,
			Ledger:               handlers.CodeInterprocProjectedEdgeLedger,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, codeInterproc)
	}
	if handlers.CodeFunctionSummaryLoader != nil && handlers.CodeFunctionSummaryWriter != nil {
		codeFunctionSummary := summary.Definition()
		codeFunctionSummary.Handler = summary.Handler{
			Loader:        handlers.CodeFunctionSummaryLoader,
			Writer:        handlers.CodeFunctionSummaryWriter,
			SourceLoader:  handlers.CodeFunctionSourceLoader,
			SourceWriter:  handlers.CodeFunctionSourceWriter,
			GraphIDLoader: handlers.CodeFunctionGraphIDLoader,
			GraphIDWriter: handlers.CodeFunctionGraphIDWriter,
			Instruments:   handlers.Instruments,
		}
		definitions = append(definitions, codeFunctionSummary)
	}
	if handlers.AppliedPagerDutyServiceRoutingLoader != nil && handlers.IncidentRepositoryCorrelationWriter != nil {
		incidentRepoCorrelation := incidentRepositoryCorrelationDomainDefinition()
		incidentRepoCorrelation.Handler = incident.IncidentRepositoryCorrelationHandler{
			Loader:      handlers.AppliedPagerDutyServiceRoutingLoader,
			Resolver:    handlers.BackendRepositoryResolver,
			Writer:      handlers.IncidentRepositoryCorrelationWriter,
			Instruments: handlers.Instruments,
		}
		definitions = append(definitions, incidentRepoCorrelation)
	}
	// reducercontract.DomainCodeValueFlowRefresh re-runs the global value-flow fixpoint when
	// late producers land (issue #6785). It needs only the fixpoint
	// projector: summaries, sources, and graph ids are unchanged by the
	// producers whose completion enqueues the refresh.
	if handlers.ValueFlowFixpointProjector != nil {
		codeValueFlowRefresh := refresh.Definition()
		codeValueFlowRefresh.Handler = refresh.Handler{
			Fixpoint:       handlers.ValueFlowFixpointProjector,
			InputsLiveness: handlers.ValueFlowInputsLiveness,
			Tracer:         handlers.Tracer,
			Instruments:    handlers.Instruments,
		}
		definitions = append(definitions, codeValueFlowRefresh)
	}
	if handlers.FactLoader != nil && handlers.WorkItemReadModelWriter != nil {
		workItems := workitem.DomainDefinition()
		handler := workitem.Handler{
			FactLoader:  handlers.FactLoader,
			Writer:      handlers.WorkItemReadModelWriter,
			Instruments: handlers.Instruments,
		}
		if handlers.WorkItemGraphProjector != nil {
			handler.GraphProjector = handlers.WorkItemGraphProjector
		}
		workItems.Handler = handler
		definitions = append(definitions, workItems)
	}
	if handlers.DeployableUnitCorrelationHandler != nil {
		definitions = append(definitions, DomainDefinition{
			Domain:  reducercontract.DomainDeployableUnitCorrelation,
			Summary: "correlate deployable-unit candidates across sources before workload admission",
			Ownership: OwnershipShape{
				CrossSource:    true,
				CrossScope:     true,
				CanonicalWrite: true,
			},
			TruthContract: truth.Contract{
				CanonicalKind: "deployable_unit_correlation",
				SourceLayers: []truth.Layer{
					truth.LayerSourceDeclaration,
				},
			},
			Handler: handlers.DeployableUnitCorrelationHandler,
		})
	}
	return definitions
}
