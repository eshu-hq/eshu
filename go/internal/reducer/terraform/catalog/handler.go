// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const stateSnapshotScopePrefix = "state_snapshot:"

// Store persists one (scope_id, generation_id) slice of Terraform provider and
// module catalog rows atomically.
type Store interface {
	ReplaceScopeGeneration(
		ctx context.Context,
		scopeID string,
		generationID string,
		providers []terraformcatalog.ProviderDeclarationRow,
		modules []terraformcatalog.ModuleDeclarationRow,
	) error
}

// Handler executes DomainTerraformCatalogProjection reducer intents (#12225).
type Handler struct {
	Facts           factload.FactLoader
	Store           Store
	BackendResolver *tfstatebackend.Resolver
	Instruments     *telemetry.Instruments
	Logger          *slog.Logger
}

// Definition returns the reducer domain registration for
// DomainTerraformCatalogProjection.
func (h Handler) Definition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainTerraformCatalogProjection,
		Summary: "Project Terraform provider and module declarations into PostgreSQL catalog tables",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "terraform_catalog_declaration",
			SourceLayers:  []truth.Layer{truth.LayerSourceDeclaration, truth.LayerAppliedDeclaration},
		},
		Handler: h,
	}
}

// Handle executes one DomainTerraformCatalogProjection intent.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainTerraformCatalogProjection {
		return reducercontract.Result{}, fmt.Errorf(
			"terraform catalog handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.Facts == nil {
		return reducercontract.Result{}, fmt.Errorf("terraform catalog fact loader is required")
	}
	if h.Store == nil {
		return reducercontract.Result{}, fmt.Errorf("terraform catalog store is required")
	}

	envelopes, err := h.Facts.ListFacts(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for terraform catalog projection: %w", err)
	}

	resolvedStateRepoID, err := h.resolveStateOwningRepoID(ctx, intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("resolve terraform state owning repo for catalog projection: %w", err)
	}

	providers, modules, err := ExtractFromEnvelopes(intent.ScopeID, intent.GenerationID, resolvedStateRepoID, envelopes)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("extract terraform catalog declarations: %w", err)
	}

	if err := h.Store.ReplaceScopeGeneration(ctx, intent.ScopeID, intent.GenerationID, providers, modules); err != nil {
		return reducercontract.Result{}, fmt.Errorf("replace terraform catalog scope generation: %w", err)
	}

	h.recordMetricsAndLog(ctx, intent, resolvedStateRepoID, providers, modules)

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainTerraformCatalogProjection,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("projected %d provider and %d module declarations", len(providers), len(modules)),
		CanonicalWrites: len(providers) + len(modules),
	}, nil
}

func (h Handler) resolveStateOwningRepoID(
	ctx context.Context,
	scopeID string,
	envelopes []facts.Envelope,
) (string, error) {
	if h.BackendResolver == nil || !hasActiveStateProviderBinding(envelopes) {
		return "", nil
	}
	backendKind, locatorHash, ok := parseStateBackendIdentity(scopeID, envelopes)
	if !ok {
		return "", nil
	}
	anchor, err := h.BackendResolver.ResolveConfigCommitForBackend(ctx, backendKind, locatorHash)
	if err != nil {
		if errors.Is(err, tfstatebackend.ErrNoConfigRepoOwnsBackend) ||
			errors.Is(err, tfstatebackend.ErrAmbiguousBackendOwner) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(anchor.RepoID), nil
}

func hasActiveStateProviderBinding(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		if !env.IsTombstone && env.FactKind == cloud.TerraformStateProviderBindingFactKind {
			return true
		}
	}
	return false
}

func parseStateBackendIdentity(scopeID string, envelopes []facts.Envelope) (backendKind, locatorHash string, ok bool) {
	if rest, cut := strings.CutPrefix(strings.TrimSpace(scopeID), stateSnapshotScopePrefix); cut {
		bk, lh, split := strings.Cut(rest, ":")
		bk = strings.TrimSpace(bk)
		lh = strings.TrimSpace(lh)
		if split && bk != "" && lh != "" && !strings.Contains(lh, ":") {
			return bk, lh, true
		}
	}
	for _, env := range envelopes {
		if env.IsTombstone || env.FactKind != cloud.TerraformStateSnapshotFactKind {
			continue
		}
		bk := stringField(env.Payload, "backend_kind")
		lh := stringField(env.Payload, "locator_hash")
		if bk != "" && lh != "" {
			return bk, lh, true
		}
	}
	return "", "", false
}

func (h Handler) recordMetricsAndLog(
	ctx context.Context,
	intent reducercontract.Intent,
	resolvedStateRepoID string,
	providers []terraformcatalog.ProviderDeclarationRow,
	modules []terraformcatalog.ModuleDeclarationRow,
) {
	providerCounts := make(map[string]int64)
	for _, row := range providers {
		providerCounts[row.SourceKind]++
	}
	moduleCounts := make(map[string]int64)
	for _, row := range modules {
		moduleCounts[row.SourceKind]++
	}
	if h.Instruments != nil && h.Instruments.TerraformCatalogDeclarationsProjected != nil {
		for sk, n := range providerCounts {
			h.Instruments.TerraformCatalogDeclarationsProjected.Add(ctx, n, metric.WithAttributes(
				attribute.String("kind", "provider"),
				attribute.String("source_kind", sk),
			))
		}
		for sk, n := range moduleCounts {
			h.Instruments.TerraformCatalogDeclarationsProjected.Add(ctx, n, metric.WithAttributes(
				attribute.String("kind", "module"),
				attribute.String("source_kind", sk),
			))
		}
	}
	if h.Logger != nil {
		h.Logger.InfoContext(ctx, "terraform catalog projection completed",
			slog.String("scope_id", intent.ScopeID),
			slog.String("generation_id", intent.GenerationID),
			slog.Int("provider_count", len(providers)),
			slog.Int("module_count", len(modules)),
			slog.Int64("applied_state_count", providerCounts[terraformcatalog.ProviderSourceKindAppliedState]),
			slog.String("resolved_state_repo_id", resolvedStateRepoID),
		)
	}
}
