// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

var supplyChainImpactCanonicalKeyArgs = pgshared.SupplyChainImpactCanonicalKeyArgs

// factRecordSchemaSQL concatenates the kernel fact_records DDL so index-name
// assertions still observe the shipped schema after the FactStore move.
var factRecordSchemaSQL = func() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..")
	var b strings.Builder
	for _, name := range []string{"schema_fact_records.go", "schema_fact_records_indexes.go"} {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			panic(err)
		}
		b.Write(body)
		b.WriteByte('\n')
	}
	return b.String()
}()

func factIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	return ids
}
