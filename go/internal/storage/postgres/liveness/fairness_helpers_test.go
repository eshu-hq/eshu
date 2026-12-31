// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"os"
	"strings"
	"testing"
)

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

func reducerFairnessProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}
