// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
)

func checkPositiveAdmission(run *correlationDSLRun) (string, error) {
	if len(run.corpus.Positive) == 0 {
		return "", fmt.Errorf("positive-admission has zero cases")
	}
	seenKinds := map[evaluator.IntentKind]int{}
	clamped := 0
	admitted := 0
	for _, tc := range run.corpus.Positive {
		p, _, err := run.loadPack(tc.Pack)
		if err != nil {
			return "", fmt.Errorf("%s: %w", tc.ID, err)
		}
		res, err := evaluator.Evaluate(p, factsFromFixture(tc.Facts))
		if err != nil {
			return "", fmt.Errorf("%s: Evaluate() = %w", tc.ID, err)
		}
		caseAdmitted := 0
		for _, d := range res.Decisions {
			if d.State == model.CandidateStateAdmitted {
				caseAdmitted++
			}
		}
		if caseAdmitted == 0 {
			return "", fmt.Errorf("%s: zero admitted decisions", tc.ID)
		}
		admitted += caseAdmitted
		if countGraphWrites(res) == 0 {
			return "", fmt.Errorf("%s: admitted decisions emitted zero graph writes", tc.ID)
		}
		for _, in := range res.Intents {
			seenKinds[in.Kind]++
			if in.TruthLevel.Rank() > pack.CoreTruthCeiling.Rank() {
				return "", fmt.Errorf("%s: intent %s truth %q exceeds core ceiling", tc.ID, in.Kind, in.TruthLevel)
			}
		}
		for _, want := range tc.ExpectIntentKinds {
			if !hasIntentKind(res, evaluator.IntentKind(want)) {
				return "", fmt.Errorf("%s: missing expected intent kind %s", tc.ID, want)
			}
		}
		if tc.ExpectTruthLevel != "" {
			if err := assertTruthLevel(tc, res); err != nil {
				return "", err
			}
		}
		if tc.ExpectClamped {
			found := false
			for _, d := range res.Decisions {
				if d.TruthClamped {
					found = true
					clamped++
					break
				}
			}
			if !found {
				return "", fmt.Errorf("%s: expected truth-ceiling clamping", tc.ID)
			}
		}
	}
	required := []evaluator.IntentKind{
		evaluator.IntentNode,
		evaluator.IntentEdge,
		evaluator.IntentNodeProperties,
		evaluator.IntentFinding,
		evaluator.IntentAdmissionDecision,
	}
	if run.bundled {
		for _, kind := range required {
			if seenKinds[kind] == 0 {
				return "", fmt.Errorf("positive-admission never emitted intent kind %s", kind)
			}
		}
		if clamped == 0 {
			return "", fmt.Errorf("positive-admission never observed truth-ceiling clamping")
		}
	}
	return fmt.Sprintf("admitted %d decision(s) across %d case(s)", admitted, len(run.corpus.Positive)), nil
}

func checkNegativeSuppression(run *correlationDSLRun) (string, error) {
	if len(run.corpus.Negative) == 0 {
		return "", fmt.Errorf("negative-suppression has zero cases")
	}
	for _, tc := range run.corpus.Negative {
		p, _, err := run.loadPack(tc.Pack)
		if err != nil {
			return "", fmt.Errorf("%s: %w", tc.ID, err)
		}
		res, err := evaluator.Evaluate(p, factsFromFixture(tc.Facts))
		if err != nil {
			return "", fmt.Errorf("%s: Evaluate() = %w", tc.ID, err)
		}
		if n := countGraphWrites(res); n != 0 {
			return "", fmt.Errorf("%s: suppressed case emitted %d graph write(s)", tc.ID, n)
		}
		decisions := 0
		for _, in := range res.Intents {
			if in.Kind == evaluator.IntentAdmissionDecision {
				decisions++
				if in.State == model.CandidateStateAdmitted {
					return "", fmt.Errorf("%s: negative case emitted an admitted admission_decision", tc.ID)
				}
			}
		}
		if decisions == 0 {
			return "", fmt.Errorf("%s: negative case emitted zero admission_decision intents", tc.ID)
		}
		if tc.ExpectState != "" {
			matched := false
			for _, d := range res.Decisions {
				if string(d.State) == tc.ExpectState {
					matched = true
					break
				}
			}
			if !matched {
				return "", fmt.Errorf("%s: no decision in state %s", tc.ID, tc.ExpectState)
			}
		}
	}
	return fmt.Sprintf("suppressed graph writes in %d near-miss/missing/stale case(s)", len(run.corpus.Negative)), nil
}

func checkAmbiguousAbstention(run *correlationDSLRun) (string, error) {
	if len(run.corpus.Ambiguous) == 0 {
		return "", fmt.Errorf("ambiguous-abstention has zero cases")
	}
	for _, tc := range run.corpus.Ambiguous {
		p, _, err := run.loadPack(tc.Pack)
		if err != nil {
			return "", fmt.Errorf("%s: %w", tc.ID, err)
		}
		res, err := evaluator.Evaluate(p, factsFromFixture(tc.Facts))
		if err != nil {
			return "", fmt.Errorf("%s: Evaluate() = %w", tc.ID, err)
		}
		if n := countGraphWrites(res); n != 0 {
			return "", fmt.Errorf("%s: ambiguous case emitted %d graph write(s)", tc.ID, n)
		}
		found := false
		for _, d := range res.Decisions {
			if d.State != model.CandidateStateAmbiguous {
				continue
			}
			found = true
			if tc.ExpectReason != "" && d.Reason != tc.ExpectReason {
				return "", fmt.Errorf("%s: ambiguous reason %q, want %q", tc.ID, d.Reason, tc.ExpectReason)
			}
			if len(d.CompetingWith) == 0 {
				return "", fmt.Errorf("%s: ambiguous decision has empty CompetingWith", tc.ID)
			}
			if len(d.CompetingWith) > p.Limits.MaxMatches {
				return "", fmt.Errorf("%s: CompetingWith length %d exceeds max_matches %d", tc.ID, len(d.CompetingWith), p.Limits.MaxMatches)
			}
		}
		if !found {
			return "", fmt.Errorf("%s: no ambiguous decision", tc.ID)
		}
	}
	return fmt.Sprintf("abstained with bounded CompetingWith in %d case(s)", len(run.corpus.Ambiguous)), nil
}

func checkDeterminism(run *correlationDSLRun, mutant string) (string, error) {
	cases := append([]correlationDSLCase(nil), run.corpus.Positive...)
	cases = append(cases, run.corpus.Negative...)
	cases = append(cases, run.corpus.Ambiguous...)
	if len(cases) == 0 {
		return "", fmt.Errorf("determinism has zero evaluation cases")
	}
	perms := 0
	for _, tc := range cases {
		p, _, err := run.loadPack(tc.Pack)
		if err != nil {
			return "", fmt.Errorf("%s: %w", tc.ID, err)
		}
		facts := factsFromFixture(tc.Facts)
		want, err := evaluationDigest(p, facts, mutant)
		if err != nil {
			return "", fmt.Errorf("%s: %w", tc.ID, err)
		}
		reversed := slices.Clone(facts)
		slices.Reverse(reversed)
		if err := assertDigest(tc.ID, "reverse", p, reversed, want, mutant); err != nil {
			return "", err
		}
		perms++
		// #nosec G404 -- deterministic fixed seed for reproducible conformance input permutation tests
		rng := rand.New(rand.NewSource(int64(correlationDSLDeterminismSeed)))
		for i := 0; i < correlationDSLShuffleCount; i++ {
			shuffled := slices.Clone(facts)
			rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
			if err := assertDigest(tc.ID, fmt.Sprintf("shuffle-%d", i), p, shuffled, want, mutant); err != nil {
				return "", err
			}
			perms++
		}
	}
	return fmt.Sprintf("byte-identical intent digests across %d permutation(s) of %d case(s)", perms, len(cases)), nil
}

func assertDigest(caseID, label string, p pack.Pack, facts []evaluator.Fact, want, mutant string) error {
	got, err := evaluationDigest(p, facts, mutant)
	if err != nil {
		return fmt.Errorf("%s %s: %w", caseID, label, err)
	}
	if got != want {
		return fmt.Errorf("%s %s digest %s != canonical %s", caseID, label, got, want)
	}
	return nil
}

func evaluationDigest(p pack.Pack, facts []evaluator.Fact, mutant string) (string, error) {
	res, err := evaluator.Evaluate(p, facts)
	if err != nil {
		return "", fmt.Errorf("evaluate pack %s: %w", p.Metadata.Name, err)
	}
	payload := struct {
		Decisions []evaluator.Decision `json:"decisions"`
		Intents   []evaluator.Intent   `json:"intents"`
		Order     []string             `json:"order,omitempty"`
	}{
		Decisions: res.Decisions,
		Intents:   res.Intents,
	}
	if mutant == mutantOrderSensitiveDigest {
		for _, f := range facts {
			payload.Order = append(payload.Order, f.ID)
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal evaluation digest: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func hasIntentKind(res evaluator.Result, kind evaluator.IntentKind) bool {
	for _, in := range res.Intents {
		if in.Kind == kind {
			return true
		}
	}
	return false
}

func assertTruthLevel(tc correlationDSLCase, res evaluator.Result) error {
	want := pack.TruthLevel(tc.ExpectTruthLevel)
	for _, d := range res.Decisions {
		if d.State == model.CandidateStateAdmitted && d.TruthLevel != want {
			return fmt.Errorf("%s: admitted truth %q, want %q", tc.ID, d.TruthLevel, want)
		}
	}
	for _, in := range res.Intents {
		if isGraphIntent(in.Kind) && in.TruthLevel != want {
			return fmt.Errorf("%s: %s intent truth %q, want %q", tc.ID, in.Kind, in.TruthLevel, want)
		}
	}
	return nil
}
