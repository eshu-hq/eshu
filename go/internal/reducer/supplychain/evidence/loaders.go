// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/source"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// EvidenceLoader defines a supply-chain domain type in the evidence package.
type EvidenceLoader struct {
	FactLoader                factload.FactLoader
	Instruments               *telemetry.Instruments
	Logger                    *slog.Logger
	AssetDirtyTriggers        SupplyChainImpactAssetDirtyTriggerEnqueuer
	EvidenceBudget            int
	EvidencePayloadBytesLimit int64
}

// LoadPythonReachabilityEvidenceFacts handles this operation in the evidence package.
func (h EvidenceLoader) LoadPythonReachabilityEvidenceFacts(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
) (reach.PythonReachabilityLoad, error) {
	if !reach.SupplyChainImpactHasPyPIEvidence(envelopes) {
		return reach.PythonReachabilityLoad{}, nil
	}
	repositoryIDs := SupplyChainImpactFilter(envelopes).RepositoryIDs
	if IsSecurityAlertScopeID(intent.ScopeID) {
		repositoryIDs = supplyChainImpactPyPIRepositoryIDs(envelopes)
	}
	if len(repositoryIDs) == 0 {
		return reach.PythonReachabilityLoad{}, nil
	}
	repositoriesByScope := reach.PythonReachabilityRepositoryIDsByScope(envelopes, repositoryIDs)
	if IsGitRepositoryScopeID(intent.ScopeID) {
		if repoID := source.RepositoryIDFromScope(intent.ScopeID); repoID != "" && slices.Contains(repositoryIDs, repoID) {
			if genID := strings.TrimSpace(intent.GenerationID); genID != "" {
				ownScope := reach.PythonReachabilityRepositoryScope{
					ScopeID:      strings.TrimSpace(intent.ScopeID),
					GenerationID: genID,
				}
				repositoriesByScope[ownScope] = payloadcore.UniqueSortedStrings(append(repositoriesByScope[ownScope], repoID))
			}
		}
	}
	if len(repositoriesByScope) == 0 {
		return reach.PythonReachabilityLoad{}, nil
	}

	// The fold starts from the pass's envelopes, so a file the pass already
	// holds or folded is not folded again; the digest goes where the loaded
	// files would have gone, at the end of the evidence set (#9860).
	fold := reach.NewFileReachabilityFold(envelopes)
	var out reach.PythonReachabilityLoad
	for _, repoScope := range reach.SortedPythonReachabilityRepositoryScopes(repositoriesByScope) {
		files, payloadBytes, err := h.FoldPythonReachabilityRepoFiles(
			ctx,
			repoScope,
			repositoriesByScope[repoScope],
			fold,
		)
		if err != nil {
			return reach.PythonReachabilityLoad{}, err
		}
		out.FoldedFiles += files
		out.FoldedBytes += payloadBytes
	}
	if digest, ok := fold.PythonReachabilityDigestEnvelope(); ok {
		out.Envelopes = append(out.Envelopes, digest)
	}
	return out, nil
}

// FoldPythonReachabilityRepoFiles folds one repository scope's file facts.
// The paging loader folds page by page without ever holding the full set;
// other loaders fall back to a whole load folded in memory.
func (h EvidenceLoader) FoldPythonReachabilityRepoFiles(
	ctx context.Context,
	repoScope reach.PythonReachabilityRepositoryScope,
	repositoryIDs []string,
	fold *reach.FileReachabilityFold,
) (int, int64, error) {
	if pager, ok := h.FactLoader.(reach.PythonReachabilityFileFolder); ok {
		files, payloadBytes, err := pager.FoldPythonReachabilityFiles(
			ctx,
			repoScope.ScopeID,
			repoScope.GenerationID,
			"repo_id",
			repositoryIDs,
			fold,
		)
		if err != nil {
			return 0, 0, factload.ClassifyFactLoadError(err)
		}
		return files, payloadBytes, nil
	}
	fileFacts, err := factload.LoadFactsForKindAndPayloadValue(
		ctx,
		h.FactLoader,
		repoScope.ScopeID,
		repoScope.GenerationID,
		factload.FactKindFile,
		"repo_id",
		repositoryIDs,
	)
	if err != nil {
		return 0, 0, err
	}
	var files int
	var payloadBytes int64
	for _, envelope := range fileFacts {
		raw, marshalErr := json.Marshal(envelope.Payload)
		if marshalErr != nil {
			return 0, 0, marshalErr
		}
		payloadBytes += int64(len(raw))
		if fold.Add(envelope) {
			files++
		}
	}
	return files, payloadBytes, nil
}

// LoadSupplyChainImpactOSPackageAdvisoryFacts loads vulnerability.os_package
// evidence for one supply-chain-impact intent through the cross-scope
// advisory-target reader, narrowed to the installed packages the intent's
// already-loaded vulnerability.affected_package facts could match
// (supplyChainImpactOSPackageAdvisoryTargets). Before this stage existed,
// loadSupplyChainImpactEvidence never loaded vulnerability.os_package facts
// at all — supplyChainImpactFactKinds intentionally omits that kind (it lives
// cross-scope, not in the intent's own vulnerability-intelligence scope), and
// no other load stage populated it either — so every os_package
// supply-chain-impact finding was inert end-to-end (issue #5463/#5705). This
// stage MUST run before loadSupplyChainImpactScannerAnalysisScopeFacts, which
// keys its own sibling scanner_worker.analysis load off the os_package
// envelopes this stage adds (supplyChainImpactOSPackageScopeGenerationPairs).
//
// An intent with no OS affected package, or none with a usable lookup key,
// reads nothing and is not partial: the finding set depends only on installed
// rows matching one of those keys. The reader drains to completion inside one
// snapshot unless the per-intent evidence budget is spent first; the caller
// reads that through budget.exhausted(). The returned int counts rows the
// reader skipped for missing fields.
func (h EvidenceLoader) LoadSupplyChainImpactOSPackageAdvisoryFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, int, error) {
	loader, ok := h.FactLoader.(evaluate.OsPackageAdvisoryFactLoader)
	if !ok {
		return nil, 0, nil
	}
	ecosystems, packageIDs := evaluate.SupplyChainImpactOSPackageAdvisoryTargets(envelopes)
	if len(ecosystems) == 0 || len(packageIDs) == 0 {
		return nil, 0, nil
	}
	loaded, skipped, _, err := loader.ListOSPackageAdvisoryFactEnvelopes(
		ctx, ecosystems, packageIDs, budget.remaining(),
	)
	if err != nil {
		return nil, 0, factload.ClassifyFactLoadError(err)
	}
	budget.Charge(len(loaded))
	// A truncated drain always spent the budget: the limit above was
	// budget.remaining(), and the reader reports truncated only when it loaded
	// more than that limit, so the charge has already overflowed.
	return loaded, skipped, nil
}

// LoadActiveJVMReachabilityFacts handles this operation in the evidence package.
func (h EvidenceLoader) LoadActiveJVMReachabilityFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	loader, ok := h.FactLoader.(reach.ActiveJVMReachabilityFactLoader)
	if !ok {
		return nil, nil
	}
	filter := reach.JvmReachabilityFactFilter(envelopes)
	if len(filter.RepositoryIDs) == 0 || len(filter.APIPackages) == 0 {
		return nil, nil
	}
	reachabilityFacts, err := loader.ListActiveJVMReachabilityFacts(ctx, filter)
	if err != nil {
		return nil, factload.ClassifyFactLoadError(err)
	}
	return reachabilityFacts, nil
}
