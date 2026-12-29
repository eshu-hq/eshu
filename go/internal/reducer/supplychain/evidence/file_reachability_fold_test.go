// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
)

// foldCorpus builds a deterministic mix of parser file facts that exercises
// every key the JS/TS and Python readers consume: import aliases, calls that
// match and miss them, SCIP edges, language-less rows, decorators, other
// languages, tombstones, repository ID fallbacks, and shared packages across
// files so the first-wins tie-break matters.
func foldCorpus(seed int64, n int) []facts.Envelope {
	rng := rand.New(rand.NewSource(seed))
	packages := []string{"react", "@scope/api", "lodash", "api", "@scope/other", "node:fs", "./local"}
	languages := []string{"typescript", "javascript", "tsx", "jsx", "python", "go", ""}
	out := make([]facts.Envelope, 0, n)
	for i := 0; i < n; i++ {
		var imports, calls, scip, functions, classes []any
		for k := 0; k < rng.Intn(4); k++ {
			pkg := packages[rng.Intn(len(packages))]
			row := map[string]any{"source": pkg, "name": fmt.Sprintf("n%d", k), "alias": fmt.Sprintf("a%d", k), "import_type": "import"}
			if rng.Intn(5) == 0 {
				row["import_type"] = "reexport"
			}
			if rng.Intn(3) == 0 {
				row["lang"] = "python"
			}
			imports = append(imports, row)
		}
		for k := 0; k < rng.Intn(6); k++ {
			row := map[string]any{"full_name": fmt.Sprintf("a%d.run", rng.Intn(4)), "name": "run"}
			if rng.Intn(4) == 0 {
				row["full_name"] = "importlib.import_module"
			}
			if rng.Intn(4) == 0 {
				row["lang"] = "typescript"
			}
			calls = append(calls, row)
		}
		for k := 0; k < rng.Intn(3); k++ {
			scip = append(scip, map[string]any{
				"package":       "npm " + packages[rng.Intn(len(packages))] + " 1.0.0",
				"callee_symbol": "scip-typescript npm " + packages[rng.Intn(len(packages))] + " 1.0.0 x/y().",
			})
		}
		for k := 0; k < rng.Intn(3); k++ {
			functions = append(functions, map[string]any{"name": "f", "decorators": []any{"a0.route", "plain"}, "source": "const x = 1"})
		}
		classes = append(classes, map[string]any{"name": "C", "decorators": []any{"a1.component"}})
		fileData := map[string]any{
			"language": languages[rng.Intn(len(languages))],
			"imports":  imports, "function_calls": calls, "function_calls_scip": scip,
			"functions": functions, "classes": classes,
			"variables": []any{map[string]any{"name": "ignored"}},
		}
		payload := map[string]any{
			"repo_id": fmt.Sprintf("repo-%d", rng.Intn(3)), "relative_path": fmt.Sprintf("src/f%d.ts", i),
			"parsed_file_data": fileData,
		}
		switch rng.Intn(8) {
		case 0:
			payload["repository_id"] = payload["repo_id"]
			delete(payload, "repo_id")
		case 1:
			delete(payload, "repo_id")
		case 2:
			delete(payload, "parsed_file_data")
		}
		out = append(out, facts.Envelope{
			FactID: fmt.Sprintf("file-%04d", i), FactKind: factload.FactKindFile,
			ScopeID: fmt.Sprintf("repo-%d", rng.Intn(3)), IsTombstone: rng.Intn(15) == 0, Payload: payload,
		})
	}
	return out
}

func foldReachabilityIndexes(envelopes []facts.Envelope) (reach.JsTSPackageReachabilityIndex, map[string]reach.PythonReachabilityRepositoryEvidence) {
	return reach.BuildJSTSPackageReachabilityIndex(envelopes), reach.ExtractPythonReachabilityEvidence(envelopes)
}

// TestFileReachabilityFoldMatchesEnvelopeBuilders is the #9781 parity
// property: file facts read before, through, and after a fold produce the same
// JS/TS and Python reachability indexes as the same facts kept as envelopes in
// the same order. The layout mirrors the pass: base files, then the folded
// active-evidence files, then Python-loaded files.
func TestFileReachabilityFoldMatchesEnvelopeBuilders(t *testing.T) {
	t.Parallel()

	for seed := int64(1); seed <= 60; seed++ {
		all := foldCorpus(seed, 90)
		base, folded, post := all[:20], all[20:70], all[70:]

		wantJSTS, wantPython := foldReachabilityIndexes(all)

		fold := reach.NewFileReachabilityFold(base)
		for _, envelope := range folded {
			fold.Add(envelope)
		}
		digest, ok := fold.DigestEnvelope()
		if !ok {
			t.Fatalf("seed %d: DigestEnvelope() ok = false, want a digest for %d folded files", seed, len(folded))
		}
		layout := append(append(append([]facts.Envelope{}, base...), digest), post...)
		gotJSTS, gotPython := foldReachabilityIndexes(layout)

		if !reflect.DeepEqual(gotJSTS, wantJSTS) {
			t.Fatalf("seed %d: JS/TS index differs:\n got %#v\nwant %#v", seed, gotJSTS, wantJSTS)
		}
		if !reflect.DeepEqual(gotPython, wantPython) {
			t.Fatalf("seed %d: Python evidence differs:\n got %#v\nwant %#v", seed, gotPython, wantPython)
		}
	}
}

// TestFileReachabilityFoldDedupesLikeAppendUnique pins that a file already in
// the pass (base load) or folded earlier (an earlier round) is not folded
// again, and that the later Python load cannot re-add a folded file.
func TestFileReachabilityFoldDedupesLikeAppendUnique(t *testing.T) {
	t.Parallel()

	all := foldCorpus(7, 30)
	base := all[:5]
	fold := reach.NewFileReachabilityFold(base)
	if fold.Add(base[0]) {
		t.Fatal("Add(base file) = true, want false: the pass already holds it")
	}
	if !fold.Add(all[10]) && !all[10].IsTombstone {
		t.Fatal("Add(new file) = false, want true")
	}
	if fold.Add(all[10]) {
		t.Fatal("Add(same file twice) = true, want false")
	}
	digest, ok := fold.DigestEnvelope()
	if !ok {
		t.Fatal("DigestEnvelope() ok = false, want a digest")
	}
	withDigest := AppendUniqueSupplyChainImpactFacts(append([]facts.Envelope{}, base...), digest)
	merged := AppendUniqueSupplyChainImpactFacts(withDigest, all[10])
	for _, envelope := range merged {
		if envelope.FactID == all[10].FactID {
			t.Fatalf("appendUnique re-added folded file %q, want it dropped", envelope.FactID)
		}
	}
}

// TestFileReachabilityFoldIgnoresNonFileAndTombstoneEnvelopes pins the filters
// the builders apply before reading a payload.
func TestFileReachabilityFoldIgnoresNonFileAndTombstoneEnvelopes(t *testing.T) {
	t.Parallel()

	fold := reach.NewFileReachabilityFold(nil)
	if fold.Add(facts.Envelope{FactID: "x", FactKind: "vulnerability.cve"}) {
		t.Fatal("Add(non-file) = true, want false")
	}
	if fold.Add(facts.Envelope{FactID: "t", FactKind: factload.FactKindFile, IsTombstone: true}) {
		t.Fatal("Add(tombstone) = true, want false")
	}
	if _, ok := fold.DigestEnvelope(); ok {
		t.Fatal("DigestEnvelope() ok = true for an empty fold, want false")
	}
}

// TestAppendEvidenceFactIDsExpandsADigestInByteOrder pins the helper both
// authorized-loader loops use (#9855): a plain envelope contributes its own ID,
// and a digest contributes the folded file IDs, including tombstoned ones the
// fold saw, in byte order and without its synthetic ID.
func TestAppendEvidenceFactIDsExpandsADigestInByteOrder(t *testing.T) {
	t.Parallel()

	fold := reach.NewFileReachabilityFold([]facts.Envelope{{FactID: "file-existing", FactKind: factload.FactKindFile}})
	for _, id := range []string{"file-b", "file-Z", "file-a"} {
		fold.Add(facts.Envelope{FactID: id, FactKind: factload.FactKindFile, Payload: map[string]any{"repo_id": "r"}})
	}
	fold.Add(facts.Envelope{FactID: "file-tomb", FactKind: factload.FactKindFile, IsTombstone: true})
	digest, ok := fold.DigestEnvelope()
	if !ok {
		t.Fatal("DigestEnvelope() ok = false, want a digest")
	}

	got := reach.AppendEvidenceFactIDs([]string{"before"}, digest)
	want := []string{"before", "file-Z", "file-a", "file-b", "file-existing", "file-tomb"}
	if !slices.Equal(got, want) {
		t.Fatalf("AppendEvidenceFactIDs(digest) = %v, want %v (byte order, no digest ID)", got, want)
	}
	plain := reach.AppendEvidenceFactIDs(nil, facts.Envelope{FactID: "scope-fact", FactKind: "package_registry.package"})
	if !slices.Equal(plain, []string{"scope-fact"}) {
		t.Fatalf("AppendEvidenceFactIDs(plain) = %v, want [scope-fact]", plain)
	}
}

// TestNilFileReachabilityFoldAddFoldsNothing keeps Add as tolerant of a nil
// receiver as Files and DigestEnvelope: a caller that treats a missing fold as
// empty must not panic on the write side.
func TestNilFileReachabilityFoldAddFoldsNothing(t *testing.T) {
	var fold *reach.FileReachabilityFold
	if fold.Add(facts.Envelope{FactID: "f", FactKind: factload.FactKindFile}) {
		t.Fatal("nil fold Add reported a fold, want false")
	}
	if got := fold.Files(); got != 0 {
		t.Fatalf("nil fold Files() = %d, want 0", got)
	}
}

// TestFileReachabilityFoldCloneAndReplaceFromIsolatesFailedAttempt proves that
// mutations on a cloned attempt fold (such as a standby read aborted mid-fold
// by SQLSTATE 40001) neither leak into the caller's fold nor suppress files on
// the retry attempt (#11938).
func TestFileReachabilityFoldCloneAndReplaceFromIsolatesFailedAttempt(t *testing.T) {
	t.Parallel()

	all := foldCorpus(11938, 25)
	base := all[:4]
	pre := all[4:8]
	failedOnly := all[8:13]
	shared := all[13:19]
	retryOnly := all[19:25]

	fold := reach.NewFileReachabilityFold(base)
	for _, env := range pre {
		fold.Add(env)
	}
	controlBefore := reach.NewFileReachabilityFold(base)
	for _, env := range pre {
		controlBefore.Add(env)
	}

	// Failed attempt mutates its clone with both failedOnly and shared rows,
	// then aborts without calling ReplaceFrom.
	failedAttempt := fold.Clone()
	failedAdder, ok := failedAttempt.(interface{ Add(facts.Envelope) bool })
	if !ok {
		t.Fatal("failedAttempt does not implement Add")
	}
	for _, env := range failedOnly {
		failedAdder.Add(env)
	}
	for _, env := range shared {
		failedAdder.Add(env)
	}

	// Original fold must be byte-for-byte unaffected by failedAttempt mutations.
	if fold.Files() != controlBefore.Files() {
		t.Fatalf("fold.Files() after discarded clone = %d, want %d", fold.Files(), controlBefore.Files())
	}
	origDigest, origOK := fold.DigestEnvelope()
	ctrlBeforeDigest, ctrlBeforeOK := controlBefore.DigestEnvelope()
	if origOK != ctrlBeforeOK {
		t.Fatalf("DigestEnvelope ok = %t, want %t", origOK, ctrlBeforeOK)
	}
	if origOK {
		if !slices.Equal(reach.AppendEvidenceFactIDs(nil, origDigest), reach.AppendEvidenceFactIDs(nil, ctrlBeforeDigest)) {
			t.Fatalf("discarded clone leaked seen fact IDs into original fold")
		}
		gotJS, gotPy := foldReachabilityIndexes([]facts.Envelope{origDigest})
		wantJS, wantPy := foldReachabilityIndexes([]facts.Envelope{ctrlBeforeDigest})
		if !reflect.DeepEqual(gotJS, wantJS) || !reflect.DeepEqual(gotPy, wantPy) {
			t.Fatalf("discarded clone mutated original fold reachability indexes")
		}
	}

	// Retry attempt clones the clean fold: every non-tombstone shared row must
	// still fold (not suppressed by failedAttempt.seen) and ReplaceFrom commits
	// only the retry attempt's state.
	retryAttempt := fold.Clone()
	retryAdder, ok := retryAttempt.(interface{ Add(facts.Envelope) bool })
	if !ok {
		t.Fatal("retryAttempt does not implement Add")
	}
	for _, env := range shared {
		got := retryAdder.Add(env)
		want := !env.IsTombstone
		if got != want {
			t.Fatalf("retryAttempt.Add(%s) = %t, want %t (failed attempt must not suppress retry)", env.FactID, got, want)
		}
	}
	for _, env := range retryOnly {
		retryAdder.Add(env)
	}
	fold.ReplaceFrom(retryAttempt)

	controlAfter := reach.NewFileReachabilityFold(base)
	for _, env := range append(append(slices.Clone(pre), shared...), retryOnly...) {
		controlAfter.Add(env)
	}
	if fold.Files() != controlAfter.Files() {
		t.Fatalf("after ReplaceFrom Files() = %d, want %d", fold.Files(), controlAfter.Files())
	}
	afterDigest, afterOK := fold.DigestEnvelope()
	ctrlAfterDigest, ctrlAfterOK := controlAfter.DigestEnvelope()
	if !afterOK || !ctrlAfterOK {
		t.Fatalf("expected non-empty digests after retry: got=%t want=%t", afterOK, ctrlAfterOK)
	}
	if !slices.Equal(reach.AppendEvidenceFactIDs(nil, afterDigest), reach.AppendEvidenceFactIDs(nil, ctrlAfterDigest)) {
		t.Fatalf("after ReplaceFrom fact IDs differ from control")
	}
	gotJS, gotPy := foldReachabilityIndexes([]facts.Envelope{afterDigest})
	wantJS, wantPy := foldReachabilityIndexes([]facts.Envelope{ctrlAfterDigest})
	if !reflect.DeepEqual(gotJS, wantJS) {
		t.Fatalf("after ReplaceFrom JS/TS index differs:\n got %#v\nwant %#v", gotJS, wantJS)
	}
	if !reflect.DeepEqual(gotPy, wantPy) {
		t.Fatalf("after ReplaceFrom Python index differs:\n got %#v\nwant %#v", gotPy, wantPy)
	}

	// Nil safety on Clone / ReplaceFrom.
	var nilFold *reach.FileReachabilityFold
	if nilFold.Clone() != nil {
		t.Fatal("nil.Clone() != nil")
	}
	nilFold.ReplaceFrom(fold)
	beforeFiles := fold.Files()
	fold.ReplaceFrom(nil)
	if fold.Files() != beforeFiles {
		t.Fatalf("ReplaceFrom(nil) mutated fold.Files() to %d, want %d", fold.Files(), beforeFiles)
	}
}
