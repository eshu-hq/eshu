// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"sort"
	"strings"

	sbomv1 "github.com/eshu-hq/eshu-sdk/factschema/sbom/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// DocumentContext is the attachment context the SBOM attachment domain
// decided for one document.
type DocumentContext struct {
	SubjectDigest string
	RepositoryIDs []string
	WorkloadIDs   []string
}

// SBOMRequest is one scope generation's SBOM facts to project.
type SBOMRequest struct {
	ScopeID      string
	GenerationID string
	// Envelopes are the handler's loaded facts. Only sbom.document and
	// sbom.component facts of this scope generation are projected; the
	// handler's cross-scope evidence is ignored.
	Envelopes []facts.Envelope
	// Documents maps document_id to its attachment decision context.
	Documents map[string]DocumentContext
}

// SBOMFactKinds are the kinds ProjectSBOMComponents reads.
func SBOMFactKinds() []string {
	return []string{chain.SBOMDocumentFactKind, chain.SBOMComponentFactKind}
}

// licenseKeys are the license entry keys whose values are stored, in
// order: an SPDX id, an SPDX expression, or a free-form name.
var licenseKeys = []string{"id", "expression", "name"}

// ProjectSBOMComponents writes the generation's components into
// sbom_components_current. A document whose sbom.document fact belongs to
// this generation and whose component facts all decoded is fully replaced:
// stored components it no longer lists are pruned. A tombstoned
// sbom.document retracts the document: every stored component its fence
// outranks is pruned. Duplicate document facts keep the highest fence. Any
// document a quarantined component may belong to is never pruned.
func (p *Projector) ProjectSBOMComponents(ctx context.Context, req SBOMRequest) (Result, error) {
	if err := p.requireWriter("sbom component"); err != nil {
		return Result{}, err
	}
	start := p.now()
	var result Result
	write := pgsupply.SBOMComponentWrite{ScopeID: req.ScopeID, GenerationID: req.GenerationID}
	documentFences := map[string]pgsupply.Fence{}
	blocked := map[string]bool{}
	blockAll := false
	for _, env := range ownEnvelopes(req.Envelopes, req.ScopeID, req.GenerationID, SBOMFactKinds()...) {
		if env.FactKind == chain.SBOMDocumentFactKind {
			// A live document is fully replaced by this generation's
			// components. A tombstoned document is retracted: it is listed
			// the same way with no live components, so the store prunes
			// every stored component of it the tombstone's fence outranks.
			doc, err := schemadecode.DecodeSBOMDocument(env)
			if err != nil {
				// The attachment domain records this quarantine; without a
				// decoded document nothing is replaced for it.
				continue
			}
			if id := strings.TrimSpace(doc.DocumentID); id != "" {
				// Duplicate document facts keep the highest fence, in any
				// order.
				if existing, ok := documentFences[id]; !ok || fenceAfter(fenceOf(env), existing) {
					documentFences[id] = fenceOf(env)
				}
			}
			continue
		}
		component, err := schemadecode.DecodeSBOMComponent(env)
		if err != nil {
			if err := result.quarantine(pgsupply.TableSBOMComponents, env, err); err != nil {
				return Result{}, err
			}
			if doc := strings.TrimSpace(payloadcore.PayloadStr(env.Payload, "document_id")); doc != "" {
				blocked[doc] = true
			} else {
				blockAll = true
			}
			continue
		}
		documentID := strings.TrimSpace(component.DocumentID)
		if documentID == "" {
			// The store rejects a blank key for the whole batch; quarantine
			// only this fact.
			if err := result.quarantine(pgsupply.TableSBOMComponents, env, factdecode.BlankIdentityError(env.FactKind, "document_id")); err != nil {
				return Result{}, err
			}
			blockAll = true
			continue
		}
		key := firstNonBlank(deref(component.ComponentID), deref(component.BOMRef), deref(component.SPDXID), env.StableFactKey, env.FactID)
		if env.IsTombstone {
			write.Deletions = append(write.Deletions, pgsupply.SBOMComponentDeletion{Fence: fenceOf(env), DocumentID: documentID, ComponentKey: key})
			continue
		}
		write.Components = append(write.Components, componentRow(env, component, documentID, key, req.Documents[documentID]))
	}
	if !blockAll {
		for id, fence := range documentFences {
			if !blocked[id] {
				write.Documents = append(write.Documents, pgsupply.SBOMDocumentReplace{Fence: maxFence(fence, write.Components, id), DocumentID: id})
			}
		}
	}
	result.Built = len(write.Components) + len(write.Deletions)
	tables := []string{pgsupply.TableSBOMComponents}
	if result.Built == 0 && len(write.Documents) == 0 {
		p.record(ctx, "sbom_components", req.ScopeID, req.GenerationID, tables, result, p.now().Sub(start))
		return result, nil
	}
	written, err := p.Writer.ReplaceSBOMComponents(ctx, write)
	if err != nil {
		return Result{}, err
	}
	result.WriteResult = written
	p.record(ctx, "sbom_components", req.ScopeID, req.GenerationID, tables, result, p.now().Sub(start))
	return result, nil
}

// maxFence raises the document fence to its highest component fence, so the
// prune bound is never lower than a row the same write upserts.
func maxFence(fence pgsupply.Fence, components []pgsupply.SBOMComponent, documentID string) pgsupply.Fence {
	for _, c := range components {
		if c.DocumentID != documentID {
			continue
		}
		if fenceAfter(c.Fence, fence) {
			fence = c.Fence
		}
	}
	return fence
}

// fenceAfter reports whether a is strictly newer than b under the
// (fencing_token, observed_at) rule.
func fenceAfter(a, b pgsupply.Fence) bool {
	return a.Token > b.Token || (a.Token == b.Token && a.ObservedAt.After(b.ObservedAt))
}

func componentRow(env facts.Envelope, c sbomv1.Component, documentID, key string, doc DocumentContext) pgsupply.SBOMComponent {
	return pgsupply.SBOMComponent{
		Fence: fenceOf(env), DocumentID: documentID, ComponentKey: key, FactID: env.FactID,
		ComponentID: deref(c.ComponentID), PURL: deref(c.PURL), PackageName: deref(c.Name),
		Ecosystem: deref(c.Ecosystem), Version: deref(c.Version), Licenses: licenses(c.Licenses),
		PackageID: deref(c.PackageID), CPE: deref(c.CPE), ComponentType: deref(c.Type),
		DependencyScope: deref(c.DependencyScope), SupplierName: deref(c.SupplierName),
		SubjectDigest: doc.SubjectDigest, RepositoryIDs: sortedUnique(doc.RepositoryIDs), WorkloadIDs: sortedUnique(doc.WorkloadIDs),
	}
}

// licenses returns the sorted, deduplicated id, expression, and name values
// of the component's license entries.
func licenses(entries []map[string]string) []string {
	var out []string
	for _, entry := range entries {
		for _, k := range licenseKeys {
			if v := strings.TrimSpace(entry[k]); v != "" {
				out = append(out, v)
			}
		}
	}
	return sortedUnique(out)
}

func sortedUnique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if _, dup := seen[v]; dup || v == "" {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
