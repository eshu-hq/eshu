// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"

	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
)

// Stage names one of the three gates a reducer plugin passes.
type Stage string

const (
	// StageInstall checks the manifest's declared surface before the component
	// is recorded.
	StageInstall Stage = "install"
	// StageActivation checks that the host may ever run the component: the
	// declared surface still classifies and every core surface has a live grant.
	StageActivation Stage = "activation"
	// StageEmission checks the surfaces a claim's output actually uses against
	// a fresh grant read, after the stream is read and before any write.
	StageEmission Stage = "emission"
)

const (
	// ReasonNamespaced marks an allow for a surface under the producer prefix.
	ReasonNamespaced reducercontract.GrantReason = "namespaced"
	// ReasonNotNamespaced marks a deny for a name that is neither core nor
	// under the producer prefix.
	ReasonNotNamespaced reducercontract.GrantReason = "not_namespaced"
)

// GrantSource reads the durable reducer grants. component.Registry satisfies
// it. A read error denies the whole run, namespaced surfaces included.
type GrantSource interface {
	ReducerGrants() ([]reducercontract.ReducerGrant, error)
}

// Decision is one gate outcome for one surface, offered to a DecisionObserver
// so operators can count grants and denials. Name is for logs and spans only;
// metrics must never label by it.
type Decision struct {
	Stage   Stage
	Surface reducercontract.ReducerSurface
	Class   SurfaceClass
	Name    string
	Allowed bool
	Reason  reducercontract.GrantReason
}

// DecisionObserver receives every gate decision.
type DecisionObserver func(Decision)

type surfaceRef struct {
	Surface reducercontract.ReducerSurface
	Name    string
}

type producerIdent struct {
	ID      string
	Version string
}

// claimBinding is the claim-time domain and scope kind. The zero value means
// "any domain and scope", used by the install and activation gates.
type claimBinding struct {
	Domain    string
	ScopeKind string
}

func (c claimBinding) anyDomainScope() bool { return c.Domain == "" && c.ScopeKind == "" }

type grantGate struct {
	source   GrantSource
	observer DecisionObserver
}

// check authorizes every surface at stage. It reads the grant store once,
// reports one Decision per surface, and returns the first denial in surface
// order. An unreadable or absent store denies every surface, so a corrupt
// grant file cannot be routed around with namespaced-only output.
func (g grantGate) check(stage Stage, producer producerIdent, claim claimBinding, refs []surfaceRef, now time.Time) error {
	refs = dedupeRefs(refs)
	grants, readErr := g.readGrants()
	var first error
	for _, ref := range refs {
		class := ClassifySurface(producer.ID, ref.Surface, ref.Name)
		decision := Decision{Stage: stage, Surface: ref.Surface, Class: class, Name: ref.Name}
		switch {
		case readErr != nil:
			decision.Reason = reducercontract.GrantReasonGrantsUnreadable
		case class == SurfaceDenied:
			decision.Reason = ReasonNotNamespaced
		case class == SurfaceNamespaced:
			decision.Reason, decision.Allowed = ReasonNamespaced, true
		default:
			decision.Reason = reducercontract.ClassifyReducerSurface(grants, reducercontract.ReducerSurfaceQuery{
				ProducerID: producer.ID, Version: producer.Version, Surface: ref.Surface, Name: ref.Name,
				Domain: claim.Domain, Scope: claim.ScopeKind, AnyDomainScope: claim.anyDomainScope(),
			}, now)
			decision.Allowed = decision.Reason == reducercontract.GrantReasonGranted
		}
		if g.observer != nil {
			g.observer(decision)
		}
		if !decision.Allowed && first == nil {
			first = &GrantDeniedError{Stage: stage, Surface: ref.Surface, Name: ref.Name, Reason: decision.Reason}
		}
	}
	if len(refs) == 0 && readErr != nil {
		return &GrantDeniedError{Stage: stage, Reason: reducercontract.GrantReasonGrantsUnreadable}
	}
	return first
}

func (g grantGate) readGrants() ([]reducercontract.ReducerGrant, error) {
	if g.source == nil {
		return nil, errors.New("grant source is not configured")
	}
	grants, err := g.source.ReducerGrants()
	if err != nil {
		return nil, fmt.Errorf("read reducer grants: %w", err)
	}
	return grants, nil
}

func dedupeRefs(refs []surfaceRef) []surfaceRef {
	out := slices.Clone(refs)
	slices.SortFunc(out, func(a, b surfaceRef) int {
		return cmp.Or(cmp.Compare(a.Surface, b.Surface), cmp.Compare(a.Name, b.Name))
	})
	return slices.Compact(out)
}

// manifestRefs lists every surface the manifest declares.
func manifestRefs(m conformance.Manifest) []surfaceRef {
	var refs []surfaceRef
	for _, name := range m.Spec.Graph.Labels {
		refs = append(refs, surfaceRef{reducercontract.ReducerSurfaceLabel, name})
	}
	for _, name := range m.Spec.Graph.EdgeTypes {
		refs = append(refs, surfaceRef{reducercontract.ReducerSurfaceEdgeType, name})
	}
	for _, name := range m.Spec.Graph.FindingKinds {
		refs = append(refs, surfaceRef{reducercontract.ReducerSurfaceFindingKind, name})
	}
	return refs
}

// InstallRequest is the input to CheckInstall.
type InstallRequest struct {
	// Manifest is the reducer manifest being installed.
	Manifest conformance.Manifest
	// Installed lists the reducer manifests already installed. A manifest with
	// the same metadata.id is an upgrade and never collides with itself.
	Installed []conformance.Manifest
	// Grants is the durable reducer grant store.
	Grants GrantSource
	// Now is the decision time; zero uses time.Now.
	Now time.Time
	// Observer optionally receives each decision.
	Observer DecisionObserver
}

// CheckInstall is the install gate. It validates the manifest, derives the
// producer namespace prefix, classifies every declared surface, refuses a
// namespaced name another installed reducer already declares, and requires a
// live grant (any domain and scope) for every core surface. A corrupt or
// unreadable grant store denies the install. It is exported so the install
// path can call it; Registry.Install does not yet accept reducer components.
func CheckInstall(req InstallRequest) error {
	if err := req.Manifest.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	if _, err := ProducerPrefix(req.Manifest.Metadata.ID); err != nil {
		return err
	}
	refs := dedupeRefs(manifestRefs(req.Manifest))
	if err := checkNamespaceCollisions(req.Manifest, req.Installed, refs); err != nil {
		return err
	}
	now := req.Now
	if now.IsZero() {
		now = clock.System().Now()
	}
	gate := grantGate{source: req.Grants, observer: req.Observer}
	return gate.check(StageInstall, producerIdent{ID: req.Manifest.Metadata.ID, Version: req.Manifest.Metadata.Version},
		claimBinding{}, refs, now)
}

func checkNamespaceCollisions(manifest conformance.Manifest, installed []conformance.Manifest, refs []surfaceRef) error {
	mine := make(map[surfaceRef]struct{})
	for _, ref := range refs {
		if ClassifySurface(manifest.Metadata.ID, ref.Surface, ref.Name) == SurfaceNamespaced {
			mine[ref] = struct{}{}
		}
	}
	for _, other := range installed {
		if other.Metadata.ID == manifest.Metadata.ID {
			continue
		}
		for _, ref := range manifestRefs(other) {
			if _, clash := mine[ref]; clash {
				return fmt.Errorf("%w: %s %q is already declared by installed reducer %q",
					ErrConfig, ref.Surface, ref.Name, other.Metadata.ID)
			}
		}
	}
	return nil
}
