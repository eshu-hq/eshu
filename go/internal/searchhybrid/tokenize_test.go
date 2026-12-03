// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package searchhybrid

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/searchbench"
	"github.com/eshu-hq/eshu/go/internal/searchdocs"
	"github.com/eshu-hq/eshu/go/internal/searchretrieval"
)

// rawTokenCounts reproduces the pre-#11944 untrimmed tokenization over
// DocumentText(doc) so reduction tests compare against the exact prior baseline.
func rawTokenCounts(text string) map[string]int {
	counts := make(map[string]int)
	tokens := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	for _, token := range tokens {
		counts[token]++
	}
	return counts
}

func TestStopwordFilterIsSymmetricAndPreservesDomainTokens(t *testing.T) {
	t.Parallel()

	stopwords := []string{
		"const", "var", "let", "function", "return", "type", "export", "import",
		"class", "interface", "public", "private", "static", "void", "null",
		"undefined", "true", "false", "string", "number", "boolean", "object",
		"array", "async", "await", "from", "this", "self", "def", "elif", "else",
		"none", "pass", "with", "for", "while", "switch", "case", "break",
		"continue", "default", "try", "catch", "finally", "throw", "new",
		"struct", "func", "package", "nil", "err", "fmt", "the", "and", "that",
		"are", "was", "not", "but", "language", "ts", "js", "tsx", "jsx", "py",
		"go", "json", "yaml", "yml", "src", "apps", "entity", "variable",
		"a", "i", "x", "0", "1",
	}
	for _, word := range stopwords {
		if got := QueryTerms(word); len(got) != 0 {
			t.Errorf("QueryTerms(%q) = %v, want empty (stopword must be dropped)", word, got)
		}
		d := doc("d-sw", "repo-1", word, word)
		if got := DocumentTerms(d); len(got) != 0 {
			t.Errorf("DocumentTerms(%q) = %v, want empty (stopword must be dropped symmetrically)", word, got)
		}
	}

	preserved := []string{
		"auth", "token", "id", "sql", "aws", "gcp", "s3", "k8s", "pod", "cve",
		"api", "config", "shared", "iam", "tls", "jwt", "rds", "eks", "vpc",
		"lambda", "2024", "3094", "5432",
	}
	for _, word := range preserved {
		qTerms := QueryTerms(word)
		if qTerms[word] != 1 {
			t.Errorf("QueryTerms(%q) = %v, want preserved count 1", word, qTerms)
		}
		d := doc("d-keep", "repo-1", word, "")
		dTerms := DocumentTerms(d)
		if dTerms[word] != 1 {
			t.Errorf("DocumentTerms(title=%q) = %v, want preserved count 1", word, dTerms)
		}
	}
}

func TestDocumentTermsProtectsIdentityTierAndDeterministicallyCapsBody(t *testing.T) {
	t.Parallel()

	// Build a body with MaxBodyTerms+80 distinct non-stopword terms:
	// - 20 high-frequency terms ("hot00".."hot19", freq 5 each)
	// - MaxBodyTerms+60 tied-frequency terms ("tie000".., freq 1 each)
	// Also include one occurrence of the protected symbol "RareInvoiceReconciler"
	// inside the body so we verify its body frequency merges without losing it.
	var bodyParts []string
	for i := 0; i < 20; i++ {
		term := fmt.Sprintf("hot%02d", i)
		for n := 0; n < 5; n++ {
			bodyParts = append(bodyParts, term)
		}
	}
	for i := 0; i < MaxBodyTerms+60; i++ {
		bodyParts = append(bodyParts, fmt.Sprintf("tie%03d", i))
	}
	bodyParts = append(bodyParts, "RareInvoiceReconciler")

	d := searchdocs.Document{
		ID:          "doc-cap",
		RepoID:      "repo-1",
		SourceKind:  searchdocs.SourceKindCodeEntity,
		Title:       "Function RareInvoiceReconciler",
		Path:        "billing/reconcile/stripe_webhook_verifier.go",
		ContextText: strings.Join(bodyParts, " "),
		Labels:      []string{"language:go", "domain:treasury_settlement"},
	}

	first := DocumentTerms(d)
	for run := 0; run < 25; run++ {
		got := DocumentTerms(d)
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d: DocumentTerms is non-deterministic", run)
		}
	}

	// Protected identity/symbol terms must NEVER be truncated.
	for _, mustKeep := range []string{
		"rareinvoicereconciler",
		"billing",
		"reconcile",
		"stripe",
		"webhook",
		"verifier",
		"domain",
		"treasury",
		"settlement",
	} {
		if first[mustKeep] == 0 {
			t.Errorf("protected identity term %q was truncated", mustKeep)
		}
	}
	// Protected term appearing in both title and body keeps combined frequency.
	if got := first["rareinvoicereconciler"]; got != 2 {
		t.Errorf("rareinvoicereconciler freq = %d, want 2 (1 title + 1 body)", got)
	}

	// All 20 high-frequency body terms must be retained.
	for i := 0; i < 20; i++ {
		term := fmt.Sprintf("hot%02d", i)
		if first[term] != 5 {
			t.Errorf("high-frequency body term %q freq = %d, want 5", term, first[term])
		}
	}

	// Tie-break must deterministically keep tie000..tie(MaxBodyTerms-21) and drop later ones.
	keptTies := MaxBodyTerms - 20
	for i := 0; i < MaxBodyTerms+60; i++ {
		term := fmt.Sprintf("tie%03d", i)
		_, ok := first[term]
		if i < keptTies && !ok {
			t.Errorf("expected deterministic lexicographic winner %q to be kept", term)
		}
		if i >= keptTies && ok {
			t.Errorf("expected body term %q past MaxBodyTerms=%d to be capped", term, MaxBodyTerms)
		}
	}
}

func TestAllStopwordQueryReturnsZeroHitsCleanly(t *testing.T) {
	t.Parallel()

	index := mustIndex(t, corpus(), Options{})
	backend := Backend{Index: index}

	for _, mode := range []searchbench.Mode{searchbench.ModeKeyword, searchbench.ModeHybrid} {
		candidates, err := backend.Search(context.Background(), request("const return from the and with", "repo-1", mode, 10))
		if err != nil {
			t.Fatalf("Search(%s) all-stopword error = %v, want nil", mode, err)
		}
		if len(candidates) != 0 {
			t.Fatalf("Search(%s) all-stopword returned %d candidates, want 0", mode, len(candidates))
		}
	}

	ranked, err := backend.RankAll(context.Background(), "const return from the", searchretrieval.Scope{RepoID: "repo-1"})
	if err != nil {
		t.Fatalf("RankAll all-stopword error = %v, want nil", err)
	}
	if len(ranked) != 0 {
		t.Fatalf("RankAll all-stopword returned %d candidates, want 0", len(ranked))
	}
}

func TestIndexDocumentLengthMatchesExactTermFrequencySum(t *testing.T) {
	t.Parallel()

	docs := monorepoCorpusFixture()
	index := mustIndex(t, docs, Options{})

	totalLen := 0
	for _, entry := range index.documents {
		sum := 0
		for _, count := range entry.termFrequency {
			sum += count
		}
		if entry.length != sum {
			t.Errorf("doc %q: entry.length = %d, want exact sum of term frequencies %d", entry.doc.ID, entry.length, sum)
		}
		wantTerms := DocumentTerms(entry.doc)
		if !reflect.DeepEqual(entry.termFrequency, wantTerms) {
			t.Errorf("doc %q: index termFrequency diverged from DocumentTerms", entry.doc.ID)
		}
		totalLen += sum
	}
	wantAvg := float64(totalLen) / float64(len(docs))
	if index.averageLen != wantAvg {
		t.Errorf("index.averageLen = %v, want %v", index.averageLen, wantAvg)
	}
}

func TestMonorepoCorpusTermReductionAndExactSymbolRecall(t *testing.T) {
	t.Parallel()

	docs := monorepoCorpusFixture()

	rawDistinct := 0
	filteredDistinct := 0
	rawOccurrences := 0
	filteredOccurrences := 0

	for _, d := range docs {
		raw := rawTokenCounts(DocumentText(d))
		filtered := DocumentTerms(d)
		rawDistinct += len(raw)
		filteredDistinct += len(filtered)
		for _, c := range raw {
			rawOccurrences += c
		}
		for _, c := range filtered {
			filteredOccurrences += c
		}
	}

	distinctDropPct := 100.0 * float64(rawDistinct-filteredDistinct) / float64(rawDistinct)
	occurrenceDropPct := 100.0 * float64(rawOccurrences-filteredOccurrences) / float64(rawOccurrences)
	t.Logf("monorepo corpus (%d docs): distinct terms %d -> %d (%.1f%% drop); token occurrences %d -> %d (%.1f%% drop)",
		len(docs), rawDistinct, filteredDistinct, distinctDropPct, rawOccurrences, filteredOccurrences, occurrenceDropPct)

	if distinctDropPct < 70.0 {
		t.Errorf("distinct term count reduction = %.1f%% (%d -> %d), want >= 70.0%%",
			distinctDropPct, rawDistinct, filteredDistinct)
	}
	if occurrenceDropPct < 70.0 {
		t.Errorf("token occurrence reduction = %.1f%% (%d -> %d), want >= 70.0%%",
			occurrenceDropPct, rawOccurrences, filteredOccurrences)
	}

	// Verify 100% recall on exact symbol/identifier, path, and domain/security/cloud queries.
	backend := Backend{Index: mustIndex(t, docs, Options{})}
	recallCases := []struct {
		query  string
		wantID string
	}{
		{query: "ReconcileStripeDisputeLedger", wantID: "go-billing"},
		{query: "billing/disputes/reconciler", wantID: "go-billing"},
		{query: "CheckoutIdempotencyBanner", wantID: "tsx-checkout"},
		{query: "KmsEnvelopeRotator", wantID: "py-kms"},
		{query: "CVE-2024-3094", wantID: "py-kms"},
		{query: "aws s3 bucket_policy_audit", wantID: "tf-s3"},
		{query: "eks_pod_security_baseline", wantID: "tf-s3"},
		{query: "auth token sql", wantID: "md-runbook"},
		{query: "PostgreSQL failover runbook", wantID: "md-runbook"},
	}

	for _, tc := range recallCases {
		candidates, err := backend.Search(context.Background(), request(tc.query, "repo-mono", searchbench.ModeKeyword, 10))
		if err != nil {
			t.Fatalf("Search(%q) error = %v", tc.query, err)
		}
		if len(candidates) == 0 || candidates[0].Document.ID != tc.wantID {
			t.Errorf("Search(%q) top = %v, want %q first", tc.query, candidateIDs(candidates), tc.wantID)
		}
	}
}

func monorepoCorpusFixture() []searchdocs.Document {
	makeDoc := func(id, title, path, body string, labels []string) searchdocs.Document {
		d := doc(id, "repo-mono", title, body)
		d.Path = path
		d.Labels = labels
		return d
	}

	goBody := `package disputes

import (
	"context"
	"fmt"
)

// ReconcileStripeDisputeLedger reconciles each ledger item for the given id.
// If the input is nil or empty, it returns nil and an error with no changes.
func ReconcileStripeDisputeLedger(ctx context.Context, id string, items []string) (bool, error) {
	if id == "" || len(items) == 0 {
		return false, fmt.Errorf("id is required and items must not be empty")
	}
	var out []string
	for i, item := range items {
		if item == "" || i < 0 {
			continue
		}
		val, ok := checkDisputeItem(ctx, item)
		if !ok {
			return false, fmt.Errorf("item %d is not valid: %v", i, val)
		}
		out = append(out, val)
	}
	if len(out) == 0 {
		return false, nil
	}
	return true, nil
}`

	tsBody := `import { useState, useEffect } from "react";
import type { PropsWithChildren } from "react";

export interface CheckoutBannerProps {
  id: string;
  value: string | null;
  items: Array<string>;
  options?: Record<string, unknown>;
}

export const CheckoutIdempotencyBanner = (props: PropsWithChildren<CheckoutBannerProps>) => {
  const { id, value, items, options } = props;
  const [ready, setReady] = useState<boolean>(false);
  useEffect(() => {
    if (!value || items.length === 0) {
      setReady(false);
      return;
    }
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (item === null || item === undefined || item === "") {
        continue;
      }
      if (options && typeof options === "object") {
        setReady(true);
      }
    }
  }, [id, value, items, options]);

  if (!ready) {
    return null;
  }
  return (
    <div className="banner">
      <span>{value}</span>
    </div>
  );
};`

	tsUtilBody := `export async function normalizeBillingParams(
  params: Record<string, string | number | boolean | null | undefined>,
  options?: { defaultValue?: string; strict?: boolean }
): Promise<Record<string, string>> {
  const result: Record<string, string> = {};
  if (!params || typeof params !== "object") {
    return result;
  }
  for (const [k, v] of Object.entries(params)) {
    if (v === null || v === undefined || v === false) {
      continue;
    }
    if (typeof v === "string" || typeof v === "number" || typeof v === "boolean") {
      result[k] = String(v);
    } else if (options && options.defaultValue) {
      result[k] = options.defaultValue;
    }
  }
  return result;
}`

	pyBody := `from typing import Optional, Dict, List, Any

class KmsEnvelopeRotator:
    """Rotates AWS KMS keys and tracks CVE-2024-3094 advisory mitigation."""

    def __init__(self, params: Optional[Dict[str, Any]] = None) -> None:
        self.params = params or {}
        self.items: List[str] = []

    def rotate_envelope(self, val: Optional[str], options: Optional[Dict[str, Any]] = None) -> bool:
        if val is None or not isinstance(val, str):
            return False
        if options is None:
            options = {}
        for i, item in enumerate(self.items):
            if item is None or item == "":
                continue
            if item == val:
                return True
        if len(self.items) == 0:
            self.items.append(val)
            return True
        return False`

	tfBody := `variable "bucket_name" {
  type        = string
  default     = ""
  description = "The name of the bucket for this module and its outputs."
}

variable "enable_audit" {
  type        = bool
  default     = true
  description = "Whether to enable this option when locals are present."
}

locals {
  default_tags = {
    managed_by = "iac"
  }
}

resource "aws_s3_bucket_policy" "bucket_policy_audit" {
  bucket = aws_s3_bucket.eks_pod_security_baseline.id
}`

	proseBody := `# PostgreSQL failover runbook

Before you promote a standby, verify auth token rotation and sql replica lag.
If the primary is not healthy and all of the checks are complete, you can run
the failover procedure. Do not continue when there are still open items or if
any of these values are null or undefined. After the switchover is done, make
sure that your applications can reconnect with no errors and that each replica
is back in sync with the new primary.`

	// Dense generated bundle representing a large 4KB monorepo file whose raw
	// body contains hundreds of distinct symbols plus heavy code/JSON boilerplate.
	var generatedLines []string
	for i := 0; i < 400; i++ {
		generatedLines = append(generatedLines, fmt.Sprintf(
			`export const field_%03d: string | null = (props && props.value !== undefined) ? String(props.value) : null; // item %d default option`,
			i, i,
		))
	}
	denseBundle := strings.Join(generatedLines, "\n")

	return []searchdocs.Document{
		makeDoc("go-billing", "Function ReconcileStripeDisputeLedger", "apps/billing/disputes/reconciler.go", goBody, []string{"language:go", "entity_type:function", "artifact_type:source"}),
		makeDoc("tsx-checkout", "Variable CheckoutIdempotencyBanner", "apps/web/src/components/CheckoutIdempotencyBanner.tsx", tsBody, []string{"language:tsx", "entity_type:variable", "artifact_type:source"}),
		makeDoc("ts-billing-util", "Function normalizeBillingParams", "apps/web/src/utils/index.ts", tsUtilBody, []string{"language:ts", "entity_type:function", "artifact_type:source"}),
		makeDoc("py-kms", "Class KmsEnvelopeRotator", "services/crypto/src/kms_envelope_rotator.py", pyBody, []string{"language:py", "entity_type:class", "artifact_type:source"}),
		makeDoc("tf-s3", "Resource bucket_policy_audit", "infra/aws/s3/eks_pod_security_baseline.tf", tfBody, []string{"language:tf", "entity_type:resource", "artifact_type:iac"}),
		makeDoc("md-runbook", "PostgreSQL failover runbook", "docs/runbooks/postgres_failover.md", proseBody, []string{"language:md", "entity_type:document", "artifact_type:doc"}),
		makeDoc("ts-generated-schema", "File apps/web/src/generated/schema_bundle.ts", "apps/web/src/generated/schema_bundle.ts", denseBundle, []string{"language:ts", "artifact_type:source"}),
	}
}

func TestDocumentTermsPrefersNonNumericTokensAtEqualFrequency(t *testing.T) {
	t.Parallel()

	// Fill body with more than MaxBodyTerms unique 2-3 digit numbers plus three
	// single-occurrence domain tokens ("auth", "token", "sql") that sort after
	// digits in ASCII. Domain words must win equal-frequency body slots ahead
	// of bare numeric literals.
	parts := make([]string, 0, MaxBodyTerms+40)
	for i := 10; i < MaxBodyTerms+40; i++ {
		parts = append(parts, fmt.Sprintf("%d", i))
	}
	parts = append(parts, "auth", "token", "sql")

	d := doc("d-num-tie", "repo-1", "Runbook", strings.Join(parts, " "))
	terms := DocumentTerms(d)
	for _, want := range []string{"auth", "token", "sql"} {
		if terms[want] != 1 {
			t.Errorf("domain token %q was evicted by bare numbers: freq=%d", want, terms[want])
		}
	}
}

func BenchmarkDocumentTermsMonorepoCorpus(b *testing.B) {
	docs := monorepoCorpusFixture()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, d := range docs {
			_ = DocumentTerms(d)
		}
	}
}
