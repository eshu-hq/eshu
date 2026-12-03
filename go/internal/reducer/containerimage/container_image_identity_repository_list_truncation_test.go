// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"strings"
	"testing"

	ociregistryv1 "github.com/eshu-hq/eshu-sdk/factschema/ociregistry/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestPlanContainerImageIdentityRetirementRepositoryListTruncated(t *testing.T) {
	t.Parallel()

	warningEnvelope := func(scopePrefix string) facts.Envelope {
		return facts.Envelope{
			FactID:   "warning-repo-list-truncated",
			FactKind: chain.OCIRegistryWarningFactKind,
			Payload: map[string]any{
				"repository_id": scopePrefix,
				"warning_code":  ociregistryv1.WarningCodeRepositoryListTruncated,
			},
		}
	}

	tests := []struct {
		name           string
		imageRef       string
		scopePrefix    string
		wantLegacyIDs  int
		wantTombstones int
		wantHeld       map[string]int
	}{
		{
			name:        "registry prefix holds matching tag retirement",
			imageRef:    "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/app:v1",
			scopePrefix: "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com",
			wantHeld:    map[string]int{containerImageIdentityRetireHoldRepositoryListTruncated: 1},
		},
		{
			name:        "org prefix holds matching tag retirement",
			imageRef:    "ghcr.io/example-org/svc:latest",
			scopePrefix: "oci-registry://ghcr.io/example-org",
			wantHeld:    map[string]int{containerImageIdentityRetireHoldRepositoryListTruncated: 1},
		},
		{
			name:        "exact repository match holds tag retirement",
			imageRef:    "ghcr.io/example-org/svc:latest",
			scopePrefix: "oci-registry://ghcr.io/example-org/svc",
			wantHeld:    map[string]int{containerImageIdentityRetireHoldRepositoryListTruncated: 1},
		},
		{
			name:           "unrelated registry is not held",
			imageRef:       "999999999999.dkr.ecr.us-east-1.amazonaws.com/team/app:v1",
			scopePrefix:    "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com",
			wantLegacyIDs:  1,
			wantTombstones: 1,
		},
		{
			name:           "sibling org sharing string prefix without slash boundary is not held",
			imageRef:       "ghcr.io/example-org-two/svc:latest",
			scopePrefix:    "oci-registry://ghcr.io/example-org",
			wantLegacyIDs:  1,
			wantTombstones: 1,
		},
		{
			name:           "exact digest decision under truncated registry is not held",
			imageRef:       "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/app@" + retirementTestDigest,
			scopePrefix:    "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com",
			wantLegacyIDs:  1,
			wantTombstones: 1,
		},
		{
			name:           "exact digest decision under truncated org is not held",
			imageRef:       "ghcr.io/example-org/svc@" + retirementTestDigest,
			scopePrefix:    "oci-registry://ghcr.io/example-org",
			wantLegacyIDs:  1,
			wantTombstones: 1,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			decision := ContainerImageIdentityDecision{
				ImageRef: tt.imageRef,
				Outcome:  reducercontract.ContainerImageIdentityUnresolved,
			}
			write := retirementTestWrite(decision)
			plan, err := planContainerImageIdentityRetirement(
				write,
				nil,
				[]facts.Envelope{warningEnvelope(tt.scopePrefix)},
			)
			if err != nil {
				t.Fatalf("planContainerImageIdentityRetirement() error = %v", err)
			}
			if got := len(plan.LegacyFactIDs); got != tt.wantLegacyIDs {
				t.Fatalf("legacy fact IDs = %v (len %d), want len %d", plan.LegacyFactIDs, got, tt.wantLegacyIDs)
			}
			if got := len(plan.Tombstones); got != tt.wantTombstones {
				t.Fatalf("tombstones = %v (len %d), want len %d", plan.Tombstones, got, tt.wantTombstones)
			}
			if !equalStringIntMaps(plan.HeldByReason, tt.wantHeld) {
				t.Fatalf("held by reason = %v, want %v", plan.HeldByReason, tt.wantHeld)
			}
		})
	}
}

func TestContainerImageIdentityHandlerFailsClosedOnMalformedRepositoryListTruncatedTargets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		repositoryID *string
	}{
		{name: "missing repository_id", repositoryID: nil},
		{name: "empty repository_id", repositoryID: stringPointer("")},
		{name: "blank repository_id", repositoryID: stringPointer("   ")},
		{name: "placeholder warnings", repositoryID: stringPointer("oci-registry://warnings")},
		{name: "placeholder warnings subpath", repositoryID: stringPointer("oci-registry://warnings/org")},
		{name: "missing scheme", repositoryID: stringPointer("ghcr.io/org")},
		{name: "scheme only", repositoryID: stringPointer("oci-registry://")},
		{name: "trailing slash registry", repositoryID: stringPointer("oci-registry://ghcr.io/")},
		{name: "trailing slash org", repositoryID: stringPointer("oci-registry://ghcr.io/example-org/")},
		{name: "leading slash", repositoryID: stringPointer("oci-registry:///example-org")},
		{name: "empty path segment", repositoryID: stringPointer("oci-registry://ghcr.io//example-org")},
		{name: "embedded whitespace", repositoryID: stringPointer("oci-registry://ghcr.io/example org")},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			payload := map[string]any{
				"warning_code": ociregistryv1.WarningCodeRepositoryListTruncated,
			}
			if tt.repositoryID != nil {
				payload["repository_id"] = *tt.repositoryID
			}
			writer := &recordingContainerImageIdentityWriter{}
			handler := ContainerImageIdentityHandler{
				FactLoader: &stubContainerImageIdentityFactLoader{
					scopeFacts: []facts.Envelope{
						gitImageRefFact("git-tag", "ghcr.io/example-org/svc:latest"),
					},
					warnings: []facts.Envelope{{
						FactID:   "warning-malformed-repo-list",
						FactKind: chain.OCIRegistryWarningFactKind,
						Payload:  payload,
					}},
				},
				Writer: writer,
			}

			_, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "intent-12025-malformed-repo-list",
				Domain:       reducercontract.DomainContainerImageIdentity,
				ScopeID:      "repository:synthetic",
				GenerationID: "generation-12025",
				SourceSystem: "git",
				Cause:        "test",
			})
			if err == nil {
				t.Fatalf("Handle() error = nil, want fail-closed error for %s", tt.name)
			}
			if !strings.Contains(err.Error(), "repository_id") {
				t.Fatalf("Handle() error = %q, want repository_id validation error", err)
			}
			if writer.calls != 0 {
				t.Fatalf("writer calls = %d, want 0 after malformed repository_list_truncated warning", writer.calls)
			}
		})
	}
}
