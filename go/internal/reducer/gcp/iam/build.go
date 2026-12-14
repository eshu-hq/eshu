// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	pgiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
)

// factKinds are the kinds the projection loads: the IAM policy observation
// plus the collection warning that marks a generation partial.
var factKinds = []string{cloud.GCPIAMPolicyObservationFactKind, cloud.GCPCollectionWarningFactKind}

// built is one scope generation's write plus what the build set aside.
type built struct {
	write       pgiam.Write
	quarantined []factdecode.QuarantinedFact
	// skipped counts decodable observations with a blank identity field or
	// no usable member; they write no row and make the snapshot partial.
	skipped int
	// principalsFiltered counts personal ("user:"/"group:") member
	// principals dropped before the write.
	principalsFiltered int
	// warnings counts live gcp_collection_warning facts.
	warnings int
}

// buildWrite decodes the generation's own gcp_iam_policy_observation facts
// into one gcp_iam_bindings_current write. Facts of other scopes or
// generations are ignored. The GCP collector emits the full IAM policy set of
// its shard per generation, so the write is a complete snapshot (prunes
// absent rows) unless the generation carries a gcp_collection_warning, a
// quarantined fact, or a skipped fact: a binding that failed to decode is
// never pruned as if it had disappeared. Duplicate keys keep the observation
// with the winning fence, then the greater fact id, so the write does not
// depend on fact order.
func buildWrite(envelopes []facts.Envelope, scopeID, generationID string) (built, error) {
	out := built{write: pgiam.Write{ScopeID: scopeID, GenerationID: generationID}}
	snapshot := fenced.Fence{GenerationID: generationID}
	partial := false
	live := map[string]pgiam.Binding{}
	gone := map[string]pgiam.Deletion{}
	for _, env := range envelopes {
		if env.ScopeID != scopeID || env.GenerationID != generationID {
			continue
		}
		switch env.FactKind {
		case cloud.GCPCollectionWarningFactKind:
			if !env.IsTombstone {
				out.warnings++
				partial = true
			}
			continue
		case cloud.GCPIAMPolicyObservationFactKind:
		default:
			continue
		}
		b, filtered, ok, err := decodeBinding(env)
		if err != nil {
			q, quarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return built{}, fatal
			}
			if quarantined {
				out.quarantined = append(out.quarantined, q)
				partial = true
			}
			continue
		}
		if !ok {
			out.skipped++
			partial = true
			continue
		}
		out.principalsFiltered += filtered
		snapshot = maxFence(snapshot, b.Fence)
		if env.IsTombstone {
			d := pgiam.Deletion{Fence: b.Fence, BindingKey: b.BindingKey}
			if prior, seen := gone[d.BindingKey]; !seen || d.After(prior.Fence) {
				gone[d.BindingKey] = d
			}
			continue
		}
		if prior, seen := live[b.BindingKey]; !seen || wins(b, prior) {
			live[b.BindingKey] = b
		}
	}
	for _, b := range live {
		out.write.Bindings = append(out.write.Bindings, b)
	}
	for _, d := range gone {
		out.write.Deletions = append(out.write.Deletions, d)
	}
	sort.Slice(out.write.Bindings, func(i, j int) bool {
		return out.write.Bindings[i].BindingKey < out.write.Bindings[j].BindingKey
	})
	sort.Slice(out.write.Deletions, func(i, j int) bool {
		return out.write.Deletions[i].BindingKey < out.write.Deletions[j].BindingKey
	})
	if !partial && !snapshot.ObservedAt.IsZero() {
		out.write.Snapshot = &snapshot
	}
	return out, nil
}

// wins reports whether b replaces prior for the same key: the greater fence,
// then the greater fact id.
func wins(b, prior pgiam.Binding) bool {
	if b.After(prior.Fence) {
		return true
	}
	if prior.After(b.Fence) {
		return false
	}
	return b.FactID > prior.FactID
}

// maxFence keeps the generation's highest token and latest observed_at, so
// the snapshot fence outranks every row the generation itself wrote.
func maxFence(acc, f fenced.Fence) fenced.Fence {
	if f.Token > acc.Token {
		acc.Token = f.Token
	}
	if f.ObservedAt.After(acc.ObservedAt) {
		acc.ObservedAt = f.ObservedAt
	}
	return acc
}

// decodeBinding maps one observation to its row. ok is false for a
// decodable observation whose identity is blank or, for a live fact, that
// carries no member with a fingerprint. filtered counts the personal
// principals dropped.
func decodeBinding(env facts.Envelope) (pgiam.Binding, int, bool, error) {
	obs, err := schemadecode.DecodeGCPIAMPolicyObservation(env)
	if err != nil {
		return pgiam.Binding{}, 0, false, err
	}
	full := strings.TrimSpace(obs.FullResourceName)
	asset := strings.TrimSpace(obs.AssetType)
	role := strings.TrimSpace(obs.Role)
	condition := strings.TrimSpace(deref(obs.ConditionFingerprint))
	if full == "" || asset == "" || role == "" {
		return pgiam.Binding{}, 0, false, nil
	}
	members := make([]pgiam.Member, 0, len(obs.Members))
	for _, m := range obs.Members {
		fp := strings.TrimSpace(m["member_fingerprint"])
		if fp == "" {
			continue
		}
		members = append(members, pgiam.Member{MemberClass: strings.TrimSpace(m["member_class"]), MemberFingerprint: fp})
	}
	if len(members) == 0 && !env.IsTombstone {
		return pgiam.Binding{}, 0, false, nil
	}
	principals := make([]string, 0, len(obs.MemberPrincipals))
	filtered := 0
	for _, p := range obs.MemberPrincipals {
		if pgiam.PersonalPrincipal(p) {
			filtered++
			continue
		}
		if p = strings.TrimSpace(p); p != "" {
			principals = append(principals, p)
		}
	}
	sort.Strings(principals)
	sort.Slice(members, func(i, j int) bool { return members[i].MemberFingerprint < members[j].MemberFingerprint })
	return pgiam.Binding{
		Fence:                fenced.Fence{GenerationID: env.GenerationID, Token: env.FencingToken, ObservedAt: env.ObservedAt},
		BindingKey:           pgiam.KeyFor(full, asset, role, condition),
		FactID:               env.FactID,
		FullResourceName:     full,
		AssetType:            asset,
		ProjectID:            strings.TrimSpace(deref(obs.ProjectID)),
		Role:                 role,
		ConditionPresent:     obs.ConditionPresent,
		ConditionFingerprint: condition,
		EtagFingerprint:      strings.TrimSpace(deref(obs.EtagFingerprint)),
		Members:              members,
		MemberPrincipals:     principals,
	}, filtered, true, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
