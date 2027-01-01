// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

func keyMapMatches(m map[string]pack.Expr, keys []string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func validateDeltaRetraction(packName string, dr DeltaRetraction) (DeltaRetraction, error) {
	mode := strings.TrimSpace(dr.Mode)
	out := DeltaRetraction{
		Mode:         mode,
		RepoProperty: strings.TrimSpace(dr.RepoProperty),
		PathProperty: strings.TrimSpace(dr.PathProperty),
	}
	switch mode {
	case DeltaRetractionRepoPathFenced:
		if err := generic.ValidatePropertyName(out.RepoProperty); err != nil {
			return DeltaRetraction{}, fmt.Errorf("%w: pack %q delta_retraction.repo_property: %w", ErrManifest, packName, err)
		}
		if err := generic.ValidatePropertyName(out.PathProperty); err != nil {
			return DeltaRetraction{}, fmt.Errorf("%w: pack %q delta_retraction.path_property: %w", ErrManifest, packName, err)
		}
		if len(dr.CandidatePaths) > 0 {
			return DeltaRetraction{}, fmt.Errorf("%w: pack %q delta_retraction.candidate_paths is forbidden in %s mode", ErrManifest, packName, mode)
		}
	case DeltaRetractionCandidatePathsWholeRepo:
		if out.RepoProperty != "" || out.PathProperty != "" {
			return DeltaRetraction{}, fmt.Errorf("%w: pack %q delta_retraction repo_property/path_property are forbidden in %s mode", ErrManifest, packName, mode)
		}
		if len(dr.CandidatePaths) == 0 {
			return DeltaRetraction{}, fmt.Errorf("%w: pack %q delta_retraction.candidate_paths requires at least one path", ErrManifest, packName)
		}
		for _, raw := range dr.CandidatePaths {
			cleaned := strings.TrimSpace(raw)
			if cleaned == "" {
				return DeltaRetraction{}, fmt.Errorf("%w: pack %q delta_retraction.candidate_paths must not contain blank entries", ErrManifest, packName)
			}
			if !slices.Contains(out.CandidatePaths, cleaned) {
				out.CandidatePaths = append(out.CandidatePaths, cleaned)
			}
		}
	default:
		return DeltaRetraction{}, fmt.Errorf("%w: pack %q delta_retraction has unsupported mode %q", ErrManifest, packName, dr.Mode)
	}
	return out, nil
}

// repoDeltaScope classifies repositories observed in a generation's repository
// facts into full-snapshot repos (whole-repo retract) vs delta-generation repos
// (path-fenced or candidate-path-gated retract).
type repoDeltaScope struct {
	wholeRepos map[string]struct{}
	deltaRepos map[string]struct{}
	deltaPaths map[string][]string
}

func buildRepoDeltaScope(envs []facts.Envelope) repoDeltaScope {
	scope := repoDeltaScope{
		wholeRepos: map[string]struct{}{},
		deltaRepos: map[string]struct{}{},
		deltaPaths: map[string][]string{},
	}
	for _, env := range envs {
		if env.FactKind != load.FactKindRepository || env.IsTombstone {
			continue
		}
		repoID := payload.SemanticPayloadString(env.Payload, "repo_id")
		if repoID == "" {
			repoID = payload.SemanticPayloadString(env.Payload, "graph_id")
		}
		if repoID == "" {
			continue
		}
		if !payload.DeltaPayloadBool(env.Payload, "delta_generation") {
			scope.wholeRepos[repoID] = struct{}{}
			continue
		}
		scope.deltaRepos[repoID] = struct{}{}
		seen := map[string]struct{}{}
		for _, existing := range scope.deltaPaths[repoID] {
			seen[existing] = struct{}{}
		}
		for _, key := range []string{"delta_relative_paths", "delta_deleted_relative_paths"} {
			for _, rel := range payload.SemanticPayloadStringSlice(env.Payload, key) {
				rel = strings.TrimSpace(rel)
				if rel == "" {
					continue
				}
				if _, dup := seen[rel]; dup {
					continue
				}
				seen[rel] = struct{}{}
				scope.deltaPaths[repoID] = append(scope.deltaPaths[repoID], rel)
			}
		}
	}
	// Full snapshot supersedes delta for the same repository.
	for repoID := range scope.wholeRepos {
		delete(scope.deltaRepos, repoID)
		delete(scope.deltaPaths, repoID)
	}
	return scope
}

// addOutputRepos registers any repository ID targeted by admitted outputs that
// no repository fact named (e.g., tests or generations without a repository
// envelope), treating it as a full snapshot.
func (s *repoDeltaScope) addOutputRepos(cp CompiledPack, res evaluator.Result) {
	if s.wholeRepos == nil {
		s.wholeRepos = map[string]struct{}{}
	}
	add := func(repoID string) {
		repoID = strings.TrimSpace(repoID)
		if repoID == "" {
			return
		}
		if _, delta := s.deltaRepos[repoID]; delta {
			return
		}
		s.wholeRepos[repoID] = struct{}{}
	}
	for _, in := range res.Intents {
		if in.State != model.CandidateStateAdmitted {
			continue
		}
		if in.Kind == evaluator.IntentEdge {
			if b, ok := cp.Edges[in.Label]; ok && b.SourceLabel == "Repository" && b.SourceKey == "id" {
				add(in.From)
			}
		}
		if cp.DeltaRetraction != nil && cp.DeltaRetraction.RepoProperty != "" {
			if v, ok := in.Properties[cp.DeltaRetraction.RepoProperty]; ok {
				add(v)
			}
		}
	}
}

func (s repoDeltaScope) wholeRepoIDs() []string {
	out := make([]string, 0, len(s.wholeRepos))
	for id := range s.wholeRepos {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (s repoDeltaScope) candidateTouchedRepoIDs(candidates []string) []string {
	out := s.wholeRepoIDs()
	seen := make(map[string]struct{}, len(out))
	for _, id := range out {
		seen[id] = struct{}{}
	}
	for repoID, paths := range s.deltaPaths {
		if _, already := seen[repoID]; already {
			continue
		}
		if pathsIntersect(paths, candidates) {
			out = append(out, repoID)
			seen[repoID] = struct{}{}
		}
	}
	sort.Strings(out)
	return out
}

func pathsIntersect(paths, candidates []string) bool {
	for _, p := range paths {
		if slices.Contains(candidates, p) {
			return true
		}
	}
	return false
}
