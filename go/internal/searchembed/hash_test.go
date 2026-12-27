// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package searchembed

import (
	"context"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestHashEmbedderDeterministicAndNormalized(t *testing.T) {
	t.Parallel()

	embedder, err := NewHashEmbedder(32)
	if err != nil {
		t.Fatalf("NewHashEmbedder error = %v", err)
	}
	first, err := embedder.Embed(context.Background(), "Payment, REFUND!")
	if err != nil {
		t.Fatalf("Embed first error = %v", err)
	}
	second, err := embedder.Embed(context.Background(), "payment refund")
	if err != nil {
		t.Fatalf("Embed second error = %v", err)
	}
	if len(first) != 32 {
		t.Fatalf("embedding dimensions = %d, want 32", len(first))
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("embedding not normalized/deterministic:\nfirst=%v\nsecond=%v", first, second)
	}
	for i, value := range first {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			t.Fatalf("embedding[%d] = %v, want finite", i, value)
		}
	}
}

func TestHashEmbedderEmptyInput(t *testing.T) {
	t.Parallel()

	embedder, err := NewHashEmbedder(DefaultDimensions)
	if err != nil {
		t.Fatalf("NewHashEmbedder error = %v", err)
	}
	vector, err := embedder.Embed(context.Background(), " , \n\t ")
	if err != nil {
		t.Fatalf("Embed error = %v", err)
	}
	if len(vector) != DefaultDimensions {
		t.Fatalf("embedding dimensions = %d, want %d", len(vector), DefaultDimensions)
	}
	for i, value := range vector {
		if value != 0 {
			t.Fatalf("embedding[%d] = %v, want zero for empty input", i, value)
		}
	}
}

func TestHashEmbedderRejectsInvalidDimensions(t *testing.T) {
	t.Parallel()

	if _, err := NewHashEmbedder(0); err == nil {
		t.Fatal("NewHashEmbedder accepted zero dimensions")
	}
	if _, err := NewHashEmbedder(-1); err == nil {
		t.Fatal("NewHashEmbedder accepted negative dimensions")
	}
}

func TestHashEmbedderBoundsUniqueTerms(t *testing.T) {
	t.Parallel()

	embedder, err := NewHashEmbedder(16)
	if err != nil {
		t.Fatalf("NewHashEmbedder error = %v", err)
	}
	var builder strings.Builder
	for i := 0; i < MaxUniqueTerms+100; i++ {
		if i > 0 {
			builder.WriteByte(' ')
		}
		builder.WriteString("term")
		builder.WriteString(strconv.Itoa(i))
	}
	vector, err := embedder.Embed(context.Background(), builder.String())
	if err != nil {
		t.Fatalf("Embed error = %v", err)
	}
	if len(vector) != 16 {
		t.Fatalf("embedding dimensions = %d, want 16", len(vector))
	}
}

func TestHashEmbedderRanksMatchingTermsHigherByCosine(t *testing.T) {
	t.Parallel()

	embedder, err := NewHashEmbedder(64)
	if err != nil {
		t.Fatalf("NewHashEmbedder error = %v", err)
	}
	ctx := context.Background()
	queryVec, err := embedder.Embed(ctx, "process payment refund charge")
	if err != nil {
		t.Fatalf("Embed(query) error = %v", err)
	}
	docs := []struct {
		id   string
		text string
	}{
		{id: "payment", text: "Payment processor charge card and process payment refund"},
		{id: "auth", text: "Auth handler validate session token and login user"},
		{id: "invoice", text: "Invoice builder build invoice line items and totals"},
	}
	scores := make(map[string]float64, len(docs))
	for _, d := range docs {
		vec, err := embedder.Embed(ctx, d.text)
		if err != nil {
			t.Fatalf("Embed(%s) error = %v", d.id, err)
		}
		if len(vec) != embedder.Dimensions() {
			t.Fatalf("Embed(%s) len = %d, want %d", d.id, len(vec), embedder.Dimensions())
		}
		scores[d.id] = cosineSimilarity(queryVec, vec)
	}
	if scores["payment"] <= scores["auth"] || scores["payment"] <= scores["invoice"] {
		t.Fatalf("cosine scores = %v, want payment highest", scores)
	}
}

func TestHashEmbedderRespectsCanceledContext(t *testing.T) {
	t.Parallel()

	embedder, err := NewHashEmbedder(16)
	if err != nil {
		t.Fatalf("NewHashEmbedder error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := embedder.Embed(ctx, "payment refund"); err == nil {
		t.Fatal("Embed(canceled ctx) error = nil, want context.Canceled")
	}
}

func cosineSimilarity(a, b []float64) float64 {
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}
