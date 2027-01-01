// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	factstreaming "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/streaming"
)

func TestDocumentationWriteProofUsesCompleteProductionBatch(t *testing.T) {
	t.Parallel()

	batch := documentationWriteProofBatchForTest("shape-proof:")
	query, args, err := buildDocumentationStreamingWriteProofQuery(batch)
	if err != nil {
		t.Fatalf("build production write proof batch: %v", err)
	}
	if got := len(batch); got != pgshared.FactBatchSize {
		t.Fatalf("write proof batch rows = %d, want production batch size %d", got, pgshared.FactBatchSize)
	}
	if got, want := len(args), pgshared.FactBatchSize*pgshared.ColumnsPerFactRow; got != want {
		t.Fatalf("write proof arguments = %d, want %d", got, want)
	}
	// Each VALUES row carries exactly one ::jsonb payload cast followed by the
	// trailing domain_family bind (#11944), so the cast count equals the row
	// count.
	if got := strings.Count(query, "::jsonb, $"); got != pgshared.FactBatchSize {
		t.Fatalf("write proof VALUES rows = %d, want %d", got, pgshared.FactBatchSize)
	}
	if !strings.Contains(query, ") VALUES ") {
		t.Fatal("write proof does not use the production multi-value VALUES encoder")
	}
	if !strings.HasPrefix(query, factstreaming.UpsertFactBatchPrefix) || !strings.HasSuffix(query, factstreaming.UpsertFactBatchSuffixReturningFactID) {
		t.Fatal("write proof does not use the complete returning-aware streaming statement")
	}
}
