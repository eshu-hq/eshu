// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remote

import (
	"errors"
	"strings"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// TerraformRemoteStateResolutionStats tallies the outcome of every
// terraform_remote_state read one ResolveTerraformRemoteStateEvidence call
// considered (issue #12701). Each read lands in exactly one counter.
type TerraformRemoteStateResolutionStats struct {
	// Linked counts reads tied to exactly one non-self owning repository.
	Linked int
	// Ambiguous counts reads whose key two or more non-self repositories
	// own. No evidence is emitted.
	Ambiguous int
	// Unresolved counts reads no other repository owns, including
	// self-owned keys and literal-bucket mismatches.
	Unresolved int
}

// TerraformRemoteStateRead is one `data "terraform_remote_state"` read with a
// literal S3 state key, ready to resolve against the canonical owner set.
//
// ReaderScopeID and ReaderGenerationID are the (scope_id, generation_id)
// partition the reader's file fact was observed in. They are empty for a read
// built without an observed partition (a synthetic read); a consumer that
// writes evidence under a partition must refuse a read whose non-empty
// observed partition disagrees, because evidence belongs to the generation
// that declared the read, never to a later one that may have dropped it.
type TerraformRemoteStateRead struct {
	ReaderRepoID       string
	ReaderScopeID      string
	ReaderGenerationID string
	FilePath           string
	DataName           string
	Request            tfstatebackend.StateKeyRequest
}

// TerraformRemoteStateIndex is the input of one resolution: the reads in play
// and every canonical owner of the state keys they name. Owners must come
// from the canonical active-only backend adapter (which evaluates variable
// defaults and locals) and must hold every owner of each key, so ambiguity is
// judged against the full owner set.
type TerraformRemoteStateIndex struct {
	Reads  []TerraformRemoteStateRead
	Owners map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner
}

// TerraformRemoteStateResolution is the result of
// ResolveTerraformRemoteStateEvidence. Forward tallies reads whose reader is
// in scope; Reverse tallies reads pulled in only because a scoped repository
// owns the state key they name.
type TerraformRemoteStateResolution struct {
	Evidence []relcontract.EvidenceFact
	Forward  TerraformRemoteStateResolutionStats
	Reverse  TerraformRemoteStateResolutionStats
}

// ExtractTerraformRemoteStateReads returns the S3 terraform_remote_state
// reads with a literal key from one file's parsed terraform_data_sources
// rows. Reads with an interpolated key, another backend kind, or a blank
// reader repository are skipped: they cannot name one state object. The
// reader's observed scope and generation are recorded on every read.
func ExtractTerraformRemoteStateReads(
	readerRepoID, readerScopeID, readerGenerationID, filePath string,
	dataSources any,
) []TerraformRemoteStateRead {
	readerRepoID = strings.TrimSpace(readerRepoID)
	if readerRepoID == "" {
		return nil
	}
	var reads []TerraformRemoteStateRead
	for _, row := range payloadAnyMapSlice(dataSources) {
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
		var cfgVars map[string]string
		if cfg, ok := row["remote_state_config"].(map[string]any); ok && len(cfg) > 0 {
			cfgVars = make(map[string]string, len(cfg))
			for _, keyName := range []string{"aws_account_id", "account_id", "role_arn", "environment", "env", "workspace", "profile", "aws_profile"} {
				if val := strings.TrimSpace(remoteStateField(cfg, keyName)); val != "" {
					cfgVars[keyName] = val
				}
			}
		}
		readerAcct, readerEnv := coretfstate.ExtractScopeContext(bucket, "", filePath, cfgVars)
		reads = append(reads, TerraformRemoteStateRead{
			ReaderRepoID:       readerRepoID,
			ReaderScopeID:      strings.TrimSpace(readerScopeID),
			ReaderGenerationID: strings.TrimSpace(readerGenerationID),
			FilePath:           filePath,
			DataName:           remoteStateField(row, "data_name"),
			Request: tfstatebackend.StateKeyRequest{
				Key:               tfstatebackend.BackendStateKey{BackendKind: kind, StateKey: key},
				Bucket:            bucket,
				BucketExact:       bucketOK,
				ConsumerRepoID:    readerRepoID,
				ReaderAccount:     readerAcct,
				ReaderEnvironment: readerEnv,
			},
		})
	}
	return reads
}

// ResolveTerraformRemoteStateEvidence applies
// tfstatebackend.MatchStateKeyOwners to the reads in index and returns one
// READS_CONFIG_FROM evidence fact per linked read, sourced at the reader.
//
// A nil scopeRepoIDs resolves every read as forward. Otherwise a read is in
// play when its reader is scoped (forward) or when a scoped repository owns
// the key it names (reverse); every other read is ignored. The match decision
// always uses the full owner set of the key, never only the scoped owners.
func ResolveTerraformRemoteStateEvidence(
	index TerraformRemoteStateIndex,
	scopeRepoIDs map[string]struct{},
) TerraformRemoteStateResolution {
	var out TerraformRemoteStateResolution
	seen := make(map[remoteEvidenceKey]struct{})
	for _, read := range index.Reads {
		owners := index.Owners[read.Request.Key]
		stats := &out.Forward
		if scopeRepoIDs != nil {
			if _, forward := scopeRepoIDs[read.ReaderRepoID]; !forward {
				if !anyOwnerScoped(owners, scopeRepoIDs) {
					continue
				}
				stats = &out.Reverse
			}
		}
		anchor, mode, err := tfstatebackend.MatchStateKeyOwners(read.Request, owners)
		switch {
		case errors.Is(err, tfstatebackend.ErrAmbiguousBackendOwner):
			stats.Ambiguous++
			continue
		case err != nil:
			stats.Unresolved++
			continue
		}
		stats.Linked++
		key := read.Request.Key.StateKey
		dedupe := remoteEvidenceKey{
			EvidenceKind: relcontract.EvidenceKindTerraformRemoteState,
			SourceRepoID: read.ReaderRepoID,
			TargetRepoID: anchor.RepoID,
			Path:         read.FilePath,
			MatchedValue: read.DataName + "\x00" + key,
		}
		if _, dup := seen[dedupe]; dup {
			continue
		}
		seen[dedupe] = struct{}{}
		out.Evidence = append(out.Evidence, terraformRemoteStateEvidence(read, anchor.RepoID, mode))
	}
	return out
}

// terraformRemoteStateEvidence builds the evidence fact for one linked read.
// Its Details shape feeds the content-addressed evidence id; keep it stable.
func terraformRemoteStateEvidence(
	read TerraformRemoteStateRead,
	targetRepoID string,
	mode tfstatebackend.StateKeyResolutionMode,
) relcontract.EvidenceFact {
	key := read.Request.Key.StateKey
	return relcontract.EvidenceFact{
		EvidenceKind:     relcontract.EvidenceKindTerraformRemoteState,
		RelationshipType: relcontract.RelReadsConfigFrom,
		SourceRepoID:     read.ReaderRepoID,
		TargetRepoID:     targetRepoID,
		Confidence:       terraformRemoteStateConfidence,
		Rationale:        "Terraform remote state read resolves to the repository whose backend owns that state key",
		Details: map[string]any{
			"path":             read.FilePath,
			"matched_value":    key,
			"backend_kind":     read.Request.Key.BackendKind,
			"state_key":        key,
			"data_source_name": read.DataName,
			"resolution_mode":  string(mode),
			"extractor":        "terraform",
		},
	}
}

// anyOwnerScoped reports whether a scoped repository owns one of owners.
func anyOwnerScoped(owners []tfstatebackend.StateKeyOwner, scopeRepoIDs map[string]struct{}) bool {
	for _, owner := range owners {
		if _, ok := scopeRepoIDs[strings.TrimSpace(owner.Row.RepoID)]; ok {
			return true
		}
	}
	return false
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

const terraformRemoteStateConfidence = 0.93

type remoteEvidenceKey struct {
	EvidenceKind relcontract.EvidenceKind
	SourceRepoID string
	TargetRepoID string
	Path         string
	MatchedValue string
}

func payloadAnyMapSlice(value any) []map[string]any {
	switch typed := value.(type) {
	case []map[string]any:
		return typed
	case []any:
		result := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			entry, ok := item.(map[string]any)
			if ok {
				result = append(result, entry)
			}
		}
		return result
	default:
		return nil
	}
}
