// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package corpus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// SDKFactschemaVersion pins the expected github.com/eshu-hq/eshu-sdk/factschema
// module version supplying fixturepack payloads.
const SDKFactschemaVersion = "v0.3.0"

// defaultObservedAt is the fixed observation timestamp stamped on synthetic
// fixturepack generations so repeated runs are deterministic.
var defaultObservedAt = time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)

// fixturePackGroup defines one producer-verified collector scope built directly
// from fixturepack valid payloads.
type fixturePackGroup struct {
	Name          string
	ScopeID       string
	SourceSystem  string
	ScopeKind     scope.ScopeKind
	CollectorKind scope.CollectorKind
	GenerationID  string
	FactKinds     []string
}

// defaultFixturePackGroups lists the curated multi-domain producer-contract
// scopes derived directly from eshu-sdk/factschema/fixturepack without copied
// cassette JSON blobs.
var defaultFixturePackGroups = []fixturePackGroup{
	{
		Name:          "aws",
		ScopeID:       "aws:123456789012:us-east-1:ec2",
		SourceSystem:  "aws",
		ScopeKind:     scope.KindRegion,
		CollectorKind: scope.CollectorAWS,
		GenerationID:  "gen-e2e-fixturepack-aws-v1",
		FactKinds:     []string{"aws_resource"},
	},
	{
		Name:          "azure",
		ScopeID:       "azure:00000000-0000-0000-0000-000000000000:subscription:rg-demo",
		SourceSystem:  "azure",
		ScopeKind:     scope.KindAccount,
		CollectorKind: scope.CollectorAzure,
		GenerationID:  "gen-e2e-fixturepack-azure-v1",
		FactKinds:     []string{"azure_cloud_resource"},
	},
	{
		Name:          "kubernetes",
		ScopeID:       "kubernetes_live:cluster:demo-cluster",
		SourceSystem:  "kubernetes_live",
		ScopeKind:     scope.KindCluster,
		CollectorKind: scope.CollectorKubernetesLive,
		GenerationID:  "gen-e2e-fixturepack-k8s-v1",
		FactKinds:     []string{"kubernetes_live.namespace", "kubernetes_live.pod_template"},
	},
	{
		Name:          "oci_registry",
		ScopeID:       "oci_registry:registry.example.com:team:api",
		SourceSystem:  "oci_registry",
		ScopeKind:     scope.KindContainerRegistryRepository,
		CollectorKind: scope.CollectorOCIRegistry,
		GenerationID:  "gen-e2e-fixturepack-oci-v1",
		FactKinds:     []string{"oci_registry.repository", "oci_registry.image_manifest"},
	},
	{
		Name:          "terraform_state",
		ScopeID:       "state_snapshot:s3:fp:locator:abc123",
		SourceSystem:  "terraform_state",
		ScopeKind:     scope.KindStateSnapshot,
		CollectorKind: scope.CollectorTerraformState,
		GenerationID:  "gen-e2e-fixturepack-tfstate-v1",
		FactKinds:     []string{"terraform_state_snapshot", "terraform_state_resource"},
	},
	{
		Name:          "package_registry",
		ScopeID:       "package_registry:npm:scope-pkg",
		SourceSystem:  "package_registry",
		ScopeKind:     scope.KindPackageRegistry,
		CollectorKind: scope.CollectorPackageRegistry,
		GenerationID:  "gen-e2e-fixturepack-pkg-v1",
		FactKinds:     []string{"package_registry.package", "package_registry.package_version"},
	},
	{
		Name:          "vulnerability",
		ScopeID:       "vulnerability_intelligence:e2e-demo:npm",
		SourceSystem:  "vulnerability_intelligence",
		ScopeKind:     scope.KindVulnerabilityIntelligence,
		CollectorKind: scope.CollectorVulnerabilityIntelligence,
		GenerationID:  "gen-e2e-fixturepack-vuln-v1",
		FactKinds:     []string{"vulnerability.source_snapshot", "vulnerability.cve"},
	},
}

// buildFixturePackGenerations constructs producer-verified generations and
// their canonical SHA-256 digest pins directly from fixturepack.ValidPayload.
func buildFixturePackGenerations(groups []fixturePackGroup) ([]collector.CollectedGeneration, []FixturePackGroupPin, error) {
	generations := make([]collector.CollectedGeneration, 0, len(groups))
	pins := make([]FixturePackGroupPin, 0, len(groups))

	for _, group := range groups {
		sortedKinds := append([]string(nil), group.FactKinds...)
		sort.Strings(sortedKinds)

		envelopes := make([]facts.Envelope, 0, len(sortedKinds))
		digestInput := make(map[string]any, len(sortedKinds))

		for _, kind := range sortedKinds {
			payload, ok := fixturepack.ValidPayload(kind)
			if !ok {
				return nil, nil, fmt.Errorf("corpus: fixturepack missing valid payload for fact kind %q", kind)
			}
			digestInput[kind] = payload

			stableKey := fmt.Sprintf("fixturepack:%s:%s", group.Name, kind)
			factID := cassette.DeriveFactID(group.ScopeID, group.GenerationID, stableKey)
			envelopes = append(envelopes, facts.Envelope{
				FactID:           factID,
				ScopeID:          group.ScopeID,
				GenerationID:     group.GenerationID,
				FactKind:         kind,
				StableFactKey:    stableKey,
				SchemaVersion:    "1.0.0",
				CollectorKind:    string(group.CollectorKind),
				FencingToken:     1,
				SourceConfidence: facts.SourceConfidenceObserved,
				ObservedAt:       defaultObservedAt,
				Payload:          payload,
				SourceRef: facts.Ref{
					SourceSystem:   group.SourceSystem,
					ScopeID:        group.ScopeID,
					GenerationID:   group.GenerationID,
					FactKey:        stableKey,
					SourceURI:      fmt.Sprintf("fixturepack://%s/%s", SDKFactschemaVersion, kind),
					SourceRecordID: stableKey,
				},
			})
		}

		canonical, err := canonicalJSON(digestInput)
		if err != nil {
			return nil, nil, fmt.Errorf("corpus: canonicalize fixturepack group %q: %w", group.Name, err)
		}

		sc := scope.IngestionScope{
			ScopeID:       group.ScopeID,
			SourceSystem:  group.SourceSystem,
			ScopeKind:     group.ScopeKind,
			CollectorKind: group.CollectorKind,
			PartitionKey:  group.ScopeID,
			Metadata: map[string]string{
				"source":                 "sdk_fixturepack",
				"sdk_factschema_version": SDKFactschemaVersion,
			},
		}
		gen := scope.ScopeGeneration{
			GenerationID: group.GenerationID,
			ScopeID:      group.ScopeID,
			ObservedAt:   defaultObservedAt,
			IngestedAt:   defaultObservedAt,
			Status:       scope.GenerationStatusPending,
			TriggerKind:  scope.TriggerKindSnapshot,
		}
		generations = append(generations, collector.FactsFromSlice(sc, gen, envelopes))
		pins = append(pins, FixturePackGroupPin{
			Name:      group.Name,
			ScopeID:   group.ScopeID,
			FactKinds: sortedKinds,
			FactCount: len(envelopes),
			SHA256:    sha256Hex(canonical),
		})
	}

	sort.Slice(pins, func(i, j int) bool { return pins[i].Name < pins[j].Name })
	return generations, pins, nil
}

// canonicalJSON encodes value deterministically with sorted keys and no
// trailing whitespace differences.
func canonicalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, fmt.Errorf("corpus: encode canonical JSON: %w", err)
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// SliceSource implements collector.Source as a single-shot stream over a fixed
// slice of pre-built CollectedGeneration values. Wrap it with
// concurrentreplay.NewSource before passing it to multiple workers.
type SliceSource struct {
	generations []collector.CollectedGeneration
	index       int
}

// NewSliceSource returns a single-shot collector.Source over generations.
func NewSliceSource(generations []collector.CollectedGeneration) *SliceSource {
	copied := make([]collector.CollectedGeneration, len(generations))
	copy(copied, generations)
	return &SliceSource{generations: copied}
}

// Next returns the next generation until exhausted, then reports ok=false on
// all subsequent calls.
func (s *SliceSource) Next(ctx context.Context) (collector.CollectedGeneration, bool, error) {
	if err := ctx.Err(); err != nil {
		return collector.CollectedGeneration{}, false, fmt.Errorf("corpus: slice source cancelled: %w", err)
	}
	if s.index >= len(s.generations) {
		return collector.CollectedGeneration{}, false, nil
	}
	gen := s.generations[s.index]
	s.index++
	return gen, true, nil
}
