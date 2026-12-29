// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

// CloudResourceNodeRetracter aliases [reducercontract.CloudResourceNodeRetracter]
// for root-package cloud materialization handlers.
type CloudResourceNodeRetracter = reducercontract.CloudResourceNodeRetracter

func retractDeadCloudResourceNodes(
	ctx context.Context,
	loader factload.FactLoader,
	priorGeneration reducercontract.PriorGenerationID,
	retracter CloudResourceNodeRetracter,
	scopeID string,
	generationID string,
	factKinds []string,
	extractUIDs func([]facts.Envelope) (map[string]struct{}, error),
	currentUIDs map[string]struct{},
	evidenceSource string,
) (int, error) {
	return factload.RetractDeadCloudResourceNodes(
		ctx,
		loader,
		priorGeneration,
		retracter,
		scopeID,
		generationID,
		factKinds,
		extractUIDs,
		currentUIDs,
		evidenceSource,
	)
}

// cloudRowUIDSet collects the non-blank row["uid"] values of extracted node rows.
func cloudRowUIDSet(rows []map[string]any) map[string]struct{} {
	return factload.CloudResourceRowUIDSet(rows)
}

// CloudAdmissionNotReadyFailureClass forwards [reducercontract.CloudAdmissionNotReadyFailureClass].
const CloudAdmissionNotReadyFailureClass = reducercontract.CloudAdmissionNotReadyFailureClass

// ClassifyCloudRetractError forwards [reducercontract.ClassifyCloudRetractError]
// so storage and queue budget tests retain their root-package import path.
func ClassifyCloudRetractError(err error) error {
	return reducercontract.ClassifyCloudRetractError(err)
}
