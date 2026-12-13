// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"errors"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// TerraformRemoteStateResolutionStats tallies discoverTerraformRemoteStateEvidence
// outcomes for one discovery pass (issue #12701). Each terraform_remote_state
// row with a literal S3 key lands in exactly one counter.
type TerraformRemoteStateResolutionStats struct {
	// Linked counts reads tied to exactly one non-self owning repository.
	Linked int
	// Ambiguous counts reads whose key two or more non-self repositories
	// own. No edge is emitted.
	Ambiguous int
	// Unresolved counts reads no other repository in the pass owns,
	// including self-owned keys and literal-bucket mismatches.
	Unresolved int
}

// terraformBackendKeyIndex maps one (backend_kind, state key) pair to every
// backend block in the discovery pass that declares it.
type terraformBackendKeyIndex map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner

// buildTerraformBackendKeyIndex collects parsed S3 backend blocks with a
// literal key from every non-tombstone envelope in the pass. Bucket
// literalness comes from the parser's bucket_is_literal flag: this static
// path does not evaluate variable defaults, so an interpolated bucket is
// treated as unresolved and only the unique-key rule can match it.
//
// The index sees only the envelopes handed to this pass. Callers that pass a
// single repository (streaming ingestion) see no other repository's
// backends, so they emit no remote-state edge.
func buildTerraformBackendKeyIndex(envelopes []facts.Envelope) terraformBackendKeyIndex {
	index := terraformBackendKeyIndex{}
	for i := range envelopes {
		if envelopes[i].IsTombstone {
			continue
		}
		parsed := envelopeParsedFileData(envelopes[i])
		backends := payloadAnyMapSlice(parsed["terraform_backends"])
		if len(backends) == 0 {
			continue
		}
		repoID := sourceRepositoryIDFromEnvelope(envelopes[i])
		if repoID == "" {
			continue
		}
		for _, backend := range backends {
			kind := strings.ToLower(strings.TrimSpace(remoteStateField(backend, "backend_kind")))
			if kind != "s3" {
				continue
			}
			key, keyOK := literalLocatorValue(backend, "key")
			if !keyOK || strings.TrimSpace(remoteStateField(backend, "workspace_key_prefix")) != "" {
				continue
			}
			bucket, bucketOK := literalLocatorValue(backend, "bucket")
			stateKey := tfstatebackend.BackendStateKey{BackendKind: kind, StateKey: key}
			index[stateKey] = append(index[stateKey], tfstatebackend.StateKeyOwner{
				Row:         tfstatebackend.TerraformBackendRow{RepoID: repoID, BackendKind: kind},
				StateKey:    key,
				Bucket:      bucket,
				BucketExact: bucketOK,
			})
		}
	}
	return index
}

// discoverRemoteStateAcrossEnvelopes indexes the pass's backend blocks once
// and resolves every envelope's terraform_remote_state reads against it.
func discoverRemoteStateAcrossEnvelopes(
	envelopes []facts.Envelope,
	seen map[evidenceKey]struct{},
	stats *TerraformRemoteStateResolutionStats,
) []EvidenceFact {
	index := buildTerraformBackendKeyIndex(envelopes)
	if len(index) == 0 {
		return nil
	}
	var evidence []EvidenceFact
	for i := range envelopes {
		if envelopes[i].IsTombstone {
			continue
		}
		parsed := envelopeParsedFileData(envelopes[i])
		if len(parsed) == 0 {
			continue
		}
		sourceRepoID, filePath, _ := envelopeContentIdentity(envelopes[i])
		if filePath == "" {
			continue
		}
		evidence = append(evidence, discoverTerraformRemoteStateEvidence(
			sourceRepoID, filePath, parsed, index, seen, stats,
		)...)
	}
	return evidence
}

// discoverTerraformRemoteStateEvidence emits READS_CONFIG_FROM evidence from
// a repository's `data "terraform_remote_state"` reads to the repository whose
// backend owns the read state, by tfstatebackend.MatchStateKeyOwners: exact
// literal (bucket, key) first, then the unique non-self (backend_kind, key)
// owner when either bucket is not a literal. Ambiguous and unowned reads emit
// nothing and are tallied in stats.
func discoverTerraformRemoteStateEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	index terraformBackendKeyIndex,
	seen map[evidenceKey]struct{},
	stats *TerraformRemoteStateResolutionStats,
) []EvidenceFact {
	if len(index) == 0 || sourceRepoID == "" {
		return nil
	}
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["terraform_data_sources"]) {
		if remoteStateField(row, "data_type") != "terraform_remote_state" {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(remoteStateField(row, "backend")))
		locator, _ := row["remote_state_locator"].(map[string]any)
		key, keyOK := literalLocatorValue(locator, "key")
		if kind != "s3" || !keyOK {
			continue
		}
		bucket, bucketOK := literalLocatorValue(locator, "bucket")
		anchor, mode, err := tfstatebackend.MatchStateKeyOwners(tfstatebackend.StateKeyRequest{
			Key:            tfstatebackend.BackendStateKey{BackendKind: kind, StateKey: key},
			Bucket:         bucket,
			BucketExact:    bucketOK,
			ConsumerRepoID: sourceRepoID,
		}, index[tfstatebackend.BackendStateKey{BackendKind: kind, StateKey: key}])
		switch {
		case errors.Is(err, tfstatebackend.ErrAmbiguousBackendOwner):
			stats.Ambiguous++
			continue
		case err != nil:
			stats.Unresolved++
			continue
		}
		stats.Linked++
		dataName := remoteStateField(row, "data_name")
		dedupe := evidenceKey{
			EvidenceKind: EvidenceKindTerraformRemoteState,
			SourceRepoID: sourceRepoID,
			TargetRepoID: anchor.RepoID,
			Path:         filePath,
			MatchedValue: dataName + "\x00" + key,
		}
		if _, dup := seen[dedupe]; dup {
			continue
		}
		seen[dedupe] = struct{}{}
		evidence = append(evidence, EvidenceFact{
			EvidenceKind:     EvidenceKindTerraformRemoteState,
			RelationshipType: RelReadsConfigFrom,
			SourceRepoID:     sourceRepoID,
			TargetRepoID:     anchor.RepoID,
			Confidence:       DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindTerraformRemoteState),
			Rationale:        "Terraform remote state read resolves to the repository whose backend owns that state key",
			Details: map[string]any{
				"path":             filePath,
				"matched_value":    key,
				"backend_kind":     kind,
				"state_key":        key,
				"data_source_name": dataName,
				"resolution_mode":  string(mode),
				"extractor":        "terraform",
			},
		})
	}
	return evidence
}

// literalLocatorValue returns values[name] when values marks it literal with
// values[name+"_is_literal"] and it is non-empty.
func literalLocatorValue(values map[string]any, name string) (string, bool) {
	if literal, _ := values[name+"_is_literal"].(bool); !literal {
		return "", false
	}
	value := strings.TrimSpace(remoteStateField(values, name))
	return value, value != ""
}

// remoteStateField returns values[name] when it is a string, else "".
func remoteStateField(values map[string]any, name string) string {
	value, _ := values[name].(string)
	return value
}
